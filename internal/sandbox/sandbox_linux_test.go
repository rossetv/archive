package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A process cannot be opened again once closed in, so each way of closing in is
// tried on a copy of this test binary.
const childEnv = "SANDBOX_TEST_CHILD"

func TestMain(m *testing.M) {
	if how, ok := os.LookupEnv(childEnv); ok {
		child(how, os.Args[1], os.Args[2])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// probes are what a closed-in process is refused. Each returns what the kernel
// said; arguments that would do harm are invalid ones, refused before they are
// looked at.
var probes = map[string]func(f *os.File) error{
	"a UDP socket": func(*os.File) error {
		_, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
		return err
	},
	"a socket pair": func(*os.File) error {
		_, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
		return err
	},
	"chmod of an open file":        func(f *os.File) error { return f.Chmod(0o600) },
	"chown of an open file":        func(f *os.File) error { return f.Chown(-1, -1) },
	"an attribute on an open file": func(f *os.File) error { return unix.Fsetxattr(int(f.Fd()), "user.x", nil, 0) },
	"the times of a file":          func(f *os.File) error { return unix.UtimesNano(f.Name(), make([]unix.Timespec, 2)) },
	"starting a program": func(*os.File) error {
		_, err := syscall.ForkExec("/bin/true", []string{"true"}, &syscall.ProcAttr{})
		return err
	},
	"becoming a program":              func(*os.File) error { return syscall.Exec("/bin/true", []string{"true"}, nil) },
	"a signal to the parent":          func(*os.File) error { return unix.Kill(os.Getppid(), 0) },
	"a signal to the process group":   func(*os.File) error { return unix.Kill(0, 0) },
	"a signal to the parent's thread": func(*os.File) error { return unix.Tgkill(os.Getppid(), os.Getppid(), 0) },
	"tracing the parent":              func(*os.File) error { return unix.PtraceSeize(os.Getppid()) },
	"a handle on the parent": func(*os.File) error {
		_, err := unix.PidfdOpen(os.Getppid(), 0)
		return err
	},
	"an I/O ring": func(*os.File) error {
		_, _, e := unix.Syscall(unix.SYS_IO_URING_SETUP, 0, 0, 0)
		return e
	},
	"a new namespace":                     func(*os.File) error { return unix.Unshare(unix.CLONE_NEWUSER) },
	"naming who a file signals":           func(f *os.File) error { return fcntl(f, unix.F_SETOWN, os.Getppid()) },
	"naming who a file signals, extended": func(f *os.File) error { return fcntl(f, unix.F_SETOWN_EX, 0) },
	"choosing the signal a file sends":    func(f *os.File) error { return fcntl(f, unix.F_SETSIG, int(unix.SIGKILL)) },
	"a file that signals by itself":       func(f *os.File) error { return fcntl(f, unix.F_SETFL, unix.O_ASYNC) },
	"a device command":                    func(f *os.File) error { return unix.IoctlSetPointerInt(int(f.Fd()), 0x5452, 0) }, // FIOASYNC
	"another process's priority":          func(*os.File) error { return unix.Setpriority(99, 0, 0) },
	"another process's I/O priority":      func(*os.File) error { return call(unix.SYS_IOPRIO_SET, 99) },
	"another process's processors":        func(*os.File) error { return call(unix.SYS_SCHED_SETAFFINITY, 0) },
	"another process's scheduling":        func(*os.File) error { return call(unix.SYS_SCHED_SETSCHEDULER, 0) },
	"another process's core group":        func(*os.File) error { return unix.Prctl(unix.PR_SCHED_CORE, 99, 0, 0, 0) },
	"another process's memory pages":      func(*os.File) error { return call(unix.SYS_MIGRATE_PAGES, 0) },
	"shared memory":                       func(*os.File) error { return call(unix.SYS_SHMGET, 0) },
	"a message queue":                     func(*os.File) error { return call(unix.SYS_MQ_OPEN, 0) },
	"a key": func(*os.File) error {
		_, err := unix.AddKey("user", "x", []byte("x"), unix.KEY_SPEC_PROCESS_KEYRING)
		return err
	},
}

func fcntl(f *os.File, cmd, arg int) error {
	_, err := unix.FcntlInt(f.Fd(), cmd, arg)
	return err
}

// call makes the system call nr with first as its argument and zeros after it.
func call(nr, first uintptr) error {
	if _, _, e := unix.Syscall(nr, first, 0, 0); e != 0 {
		return e
	}
	return nil
}

// child closes itself in the way how says, then writes what it can still do.
func child(how, path, socket string) {
	f, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	score, err := os.Open("/proc/self/oom_score_adj")
	if err != nil {
		panic(err)
	}
	before := filters("/proc/thread-self/status")
	switch how {
	case "all":
		Enter()
	case "filter":
		err = enterFilter()
	case "landlock":
		err = enterLandlock()
	}
	if err != nil {
		panic(err)
	}
	say := func(name string, err error) { fmt.Printf("%s: %v\n", name, refusal(err)) }
	busy()
	if how == "all" {
		n, _ := io.ReadAll(score)
		fmt.Printf("oom score: %s", n)
	}
	_, err = io.ReadAll(f)
	say("reading what was open", err)
	say("an ordinary flag change", unix.SetNonblock(int(f.Fd()), true))
	if how == "landlock" {
		say("a signal to the parent", unix.Kill(os.Getppid(), 0))
		_, err = net.Dial("unix", socket)
		say("a local socket of the parent", err)
		_, err = os.Open(path)
		say("opening a file", err)
		return
	}
	for name, probe := range probes {
		say(name, probe(f))
	}
	if how == "filter" {
		// Landlock would not let the other way read this.
		threads, err := filepath.Glob("/proc/self/task/*/status")
		missed := 0
		for _, t := range threads {
			if filters(t) != before+1 {
				missed++
			}
		}
		say("listing the threads", err)
		// One thread could not tell a filter set on all of them from one set on itself.
		fmt.Printf("threads: %t\nthreads missed: %d\n", len(threads) > 4, missed)
	}
	_, _, e := unix.Syscall(unix.SYS_CLONE3, 0, 0, 0)
	say("clone3", e)
}

// filters is how many system call filters the thread of this status file has.
func filters(status string) int {
	all, _ := os.ReadFile(status)
	_, rest, _ := strings.Cut(string(all), "Seccomp_filters:")
	n := 0
	_, _ = fmt.Sscan(rest, &n)
	return n
}

func refusal(err error) string {
	var e syscall.Errno
	switch {
	case err == nil:
		return "done"
	case errors.As(err, &e):
		return unix.ErrnoName(e)
	}
	return err.Error()
}

// busy needs new threads, and a garbage collection that has to interrupt loops
// which never yield by themselves: a process that cannot signal its own threads
// hangs in it.
func busy() {
	var stop atomic.Bool
	var started, done sync.WaitGroup
	for range 4 {
		started.Add(1)
		done.Go(func() {
			runtime.LockOSThread()
			// A thread whose goroutine ends still locked to it ends too.
			defer runtime.UnlockOSThread()
			started.Done()
			for !stop.Load() {
			}
		})
	}
	started.Wait()
	for range 3 {
		runtime.GC()
	}
	stop.Store(true)
	done.Wait()
}

// closedIn runs a child closed in the way how says and returns what it wrote.
func closedIn(t *testing.T, how string) map[string]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	socket := fmt.Sprintf("@sandbox-test-%d-%s", os.Getpid(), how)
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], path, socket)
	cmd.Env = []string{childEnv + "=" + how, "GOMAXPROCS=2"}
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the closed-in process: %v\n%s", err, out)
	}
	said := map[string]string{}
	for line := range strings.Lines(string(out)) {
		name, what, _ := strings.Cut(strings.TrimSuffix(line, "\n"), ": ")
		said[name] = what
	}
	return said
}

func TestAClosedInProcessIsRefusedWhatItNeverNeeds(t *testing.T) {
	t.Parallel()
	// Without Landlock too: the filter has to hold by itself.
	for _, how := range []string{"all", "filter"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			if err := filterAvailable(); err != nil {
				t.Skip("this kernel or container takes no system call filter:", err)
			}
			said := closedIn(t, how)
			want := map[string]string{"reading what was open": "done", "an ordinary flag change": "done", "clone3": "ENOSYS"}
			for name := range probes {
				want[name] = "EPERM"
			}
			if how == "all" {
				want["oom score"] = "1000"
			}
			if how == "filter" {
				want["listing the threads"], want["threads"], want["threads missed"] = "done", "true", "0"
			}
			for name, w := range want {
				if said[name] != w {
					t.Errorf("%s: %s, want %s", name, said[name], w)
				}
			}
		})
	}
}

func TestLandlockAloneFencesAProcessOff(t *testing.T) {
	t.Parallel()
	if err := Available(); err != nil {
		t.Skip("no Landlock here:", err)
	}
	if scopes()&unix.LANDLOCK_SCOPE_SIGNAL == 0 {
		t.Skip("Landlock here cannot fence off signals (Linux 6.12 or later with its fixes)")
	}
	said := closedIn(t, "landlock")
	for name, want := range map[string]string{
		"reading what was open": "done", "opening a file": "EACCES",
		"a signal to the parent": "EPERM", "a local socket of the parent": "EPERM",
	} {
		if said[name] != want {
			t.Errorf("%s: %s, want %s", name, said[name], want)
		}
	}
}

func TestAskingWhatWorksClosesNothingIn(t *testing.T) {
	t.Parallel()
	said := Status()
	if Available() == nil && filterAvailable() == nil && said != nil {
		t.Errorf("every protection works here, yet: %q", said)
	}
	s, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal("a socket after asking:", err)
	}
	_ = unix.Close(s)
}

// Not parallel: it stands in for the program that is asked.
func TestWhatIsSaidToWorkIsWhatTheClosedInProcessReported(t *testing.T) {
	child := filepath.Join(t.TempDir(), "child")
	if err := os.WriteFile(child, []byte("#!/bin/sh\necho 'this did not hold'\n"), 0o700); err != nil { //nolint:gosec // run by the test
		t.Fatal(err)
	}
	was := program
	t.Cleanup(func() { program, said, asked = was, nil, false })
	program, said, asked = func() (string, error) { return child, nil }, nil, false
	if got := Status(); !slices.Equal(got, []string{"this did not hold"}) {
		t.Errorf("Status() = %q", got)
	}
}

func TestSignalsAreWarnedAboutOnlyWhenNothingKeepsThemIn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		landlock, scope, filter bool
		warnings                int
	}{
		{landlock: true, filter: true, warnings: 0},
		{landlock: true, scope: true, warnings: 1},
		{landlock: true, warnings: 2},
	} {
		if got := missing(c.landlock, c.scope, c.filter); len(got) != c.warnings {
			t.Errorf("%+v: %q", c, got)
		}
	}
}
