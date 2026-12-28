// Package sandbox closes a process in, so that it is left with what it already
// has open.
package sandbox

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// What Landlock can refuse, by the kernel version that brought it.
const (
	files = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM // 5.13
	files2 = files | unix.LANDLOCK_ACCESS_FS_REFER      // 5.19
	files3 = files2 | unix.LANDLOCK_ACCESS_FS_TRUNCATE  // 6.2
	files5 = files3 | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV // 6.10
	tcp    = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
)

// rulesets are the strictest one of each kernel version, newest first. None
// has an exception.
func rulesets() []unix.LandlockRulesetAttr {
	return []unix.LandlockRulesetAttr{
		{Handled_access_fs: files5, Handled_access_net: tcp, Scoped: scopes()}, // 6.12
		{Handled_access_fs: files5, Handled_access_net: tcp},
		{Handled_access_fs: files3, Handled_access_net: tcp}, // 6.7
		{Handled_access_fs: files3},
		{Handled_access_fs: files2},
		{Handled_access_fs: files},
	}
}

// scopes is what Landlock can fence off here beside files and TCP.
func scopes() uint64 {
	if ruleset(unix.LANDLOCK_CREATE_RULESET_VERSION) < 6 {
		return 0
	}
	// Each thread gets a domain of its own. Without the kernel's second erratum
	// fixed, scoping signals stops Go's threads from signalling each other.
	if ruleset(unix.LANDLOCK_CREATE_RULESET_ERRATA)&(1<<1) == 0 {
		return unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET
	}
	return unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
}

// ruleset asks Landlock about itself; 0 if it does not answer.
func ruleset(flag uintptr) uintptr {
	v, _, e := syscall.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, flag)
	if e != 0 {
		return 0
	}
	return v
}

// Available reports why Enter would not keep the process from files, nil if it
// would.
func Available() error {
	// On all threads, as Enter's calls are: a program with cgo cannot do that.
	_, _, e := syscall.AllThreadsSyscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return failure(e)
}

// checkEnv, when set, makes the program close itself in, say what did not hold
// and nothing else.
const checkEnv = "ARCHIVE_SANDBOX_CHECK"

// An init, so that every program with this package can be its own child, the
// test binaries among them.
func init() {
	if _, ok := os.LookupEnv(checkEnv); ok {
		for _, s := range Enter() {
			fmt.Println(s)
		}
		os.Exit(0)
	}
}

var (
	program = os.Executable // a test has a stand-in
	saidMu  sync.Mutex
	said    []string // what the child said, once it has
	asked   bool
)

// Status says in a sentence each which protections do not work here, nil when
// all do. It has a copy of this program close itself in, as the ones that open
// files do, and reports what that one said.
func Status() []string {
	saidMu.Lock()
	defer saidMu.Unlock()
	if !asked {
		says, err := ask()
		if err != nil {
			slog.Warn("the sandbox could not be checked", "err", err)
			return []string{"It could not be checked whether PDFs and photos are opened closed off."}
		}
		said, asked = says, true
	}
	return slices.Clone(said)
}

func ask() ([]string, error) {
	exe, err := program()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe) // #nosec G204 -- this program itself
	cmd.Env = []string{checkEnv + "=1"}
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"), nil
}

// missing is what Status says of a kernel with these.
func missing(landlock, signalScope, filter bool) []string {
	var says []string
	if !landlock {
		says = append(says, "Landlock is not available, so the process that opens PDFs and photos is not kept from files.")
	}
	if !filter {
		says = append(says, "A system call filter is not available for the process that opens PDFs and photos.")
		// Either of the two keeps signals in.
		if landlock && !signalScope {
			says = append(says, "Landlock here cannot fence off signals for the process that opens PDFs and photos; a newer Linux kernel can.")
		}
	}
	return says
}

// Enter refuses this process, for good, every file it does not have open yet,
// and, where the kernel can, the network, new programs and processes, and other
// processes. It returns what did not hold, as Status says it. It also has the
// kernel end this process first when memory runs out.
func Enter() []string {
	// Before closing in, which leaves no way to open this. Refused, it goes on.
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
	landlockErr := enterLandlock()
	if landlockErr != nil && Available() == nil {
		slog.Warn("PDFs and photos are opened with less of a sandbox: Landlock failed", "err", landlockErr)
	}
	filterErr := enterFilter()
	if filterErr != nil && filterAvailable() == nil {
		slog.Warn("PDFs and photos are opened with less of a sandbox: the system call filter failed", "err", filterErr)
	}
	return missing(landlockErr == nil, scopes()&unix.LANDLOCK_SCOPE_SIGNAL != 0, filterErr == nil)
}

func enterLandlock() error {
	var fd uintptr
	var e syscall.Errno
	for _, r := range rulesets() {
		fd, _, e = syscall.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r), 0) // #nosec G103 -- the call takes a pointer
		// An older kernel's answers to what it does not know.
		if e != syscall.EINVAL && e != syscall.E2BIG {
			break
		}
	}
	if e != 0 {
		return e
	}
	defer syscall.Close(int(fd)) //nolint:errcheck // nothing was written
	// Both calls bind one thread and those it starts later, so every thread there
	// is makes them.
	if _, _, e := syscall.AllThreadsSyscall6(unix.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0, 0); e != 0 {
		return e
	}
	_, _, e = syscall.AllThreadsSyscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0)
	return failure(e)
}

func failure(e syscall.Errno) error {
	if e != 0 {
		return e
	}
	return nil
}
