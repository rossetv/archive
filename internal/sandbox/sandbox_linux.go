// Package sandbox closes a process in, so that it is left with what it already
// has open.
package sandbox

import (
	"log/slog"
	"syscall"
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
var rulesets = []unix.LandlockRulesetAttr{
	{Handled_access_fs: files5, Handled_access_net: tcp},
	{Handled_access_fs: files3, Handled_access_net: tcp}, // 6.7
	{Handled_access_fs: files3},
	{Handled_access_fs: files2},
	{Handled_access_fs: files},
}

// Available reports why Enter would do nothing here, nil if it closes in.
func Available() error {
	// On all threads, as Enter's calls are: a program with cgo cannot do that.
	_, _, e := syscall.AllThreadsSyscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return failure(e)
}

// Status says in a sentence each which protections do not work here, nil when
// all do. It asks the kernel and closes nothing in.
func Status() []string {
	if err := Available(); err != nil {
		return []string{"Landlock is not available, so the process that opens PDFs and photos can reach files and the network."}
	}
	return nil
}

// Enter refuses this process, for good, every file it does not have open yet
// and, where the kernel can, every new TCP connection. Where that fails the
// process goes on as it was, and the log says so unless Available does.
func Enter() {
	if err := enter(); err != nil && Available() == nil {
		slog.Warn("PDFs and photos are opened without a sandbox: closing the process in failed", "err", err)
	}
}

func enter() error {
	var fd uintptr
	var e syscall.Errno
	for _, r := range rulesets {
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
