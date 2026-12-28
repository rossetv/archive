//go:build amd64 || arm64

package sandbox

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// denied is what a decoder never needs, whatever its arguments. It is a list of
// what is refused, not of what is allowed, so that a new Go or pdfium cannot
// stop documents from being read by making a call nobody listed. recvmsg is
// left out: the process is handed its files with it.
var denied = append([]uint32{
	unix.SYS_SOCKET, unix.SYS_SOCKETPAIR, unix.SYS_CONNECT, unix.SYS_BIND, unix.SYS_LISTEN,
	unix.SYS_ACCEPT, unix.SYS_ACCEPT4, unix.SYS_SENDTO, unix.SYS_RECVFROM, unix.SYS_SENDMSG,
	unix.SYS_SENDMMSG, unix.SYS_RECVMMSG, unix.SYS_SHUTDOWN, unix.SYS_GETSOCKNAME,
	unix.SYS_GETPEERNAME, unix.SYS_GETSOCKOPT, unix.SYS_SETSOCKOPT,

	unix.SYS_FCHMOD, unix.SYS_FCHMODAT, unix.SYS_FCHMODAT2, unix.SYS_FCHOWN, unix.SYS_FCHOWNAT,
	unix.SYS_SETXATTR, unix.SYS_LSETXATTR, unix.SYS_FSETXATTR, unix.SYS_SETXATTRAT,
	unix.SYS_REMOVEXATTR, unix.SYS_LREMOVEXATTR, unix.SYS_FREMOVEXATTR, unix.SYS_REMOVEXATTRAT,
	unix.SYS_FILE_SETATTR, unix.SYS_UTIMENSAT, unix.SYS_TRUNCATE, unix.SYS_FTRUNCATE,

	unix.SYS_EXECVE, unix.SYS_EXECVEAT,

	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_PROCESS_MADVISE,
	unix.SYS_PROCESS_MRELEASE, unix.SYS_KCMP, unix.SYS_PIDFD_OPEN, unix.SYS_PIDFD_GETFD,
	unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_TKILL,

	unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN,

	unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_CHROOT, unix.SYS_OPEN_TREE,
	unix.SYS_OPEN_TREE_ATTR, unix.SYS_MOVE_MOUNT, unix.SYS_FSOPEN, unix.SYS_FSCONFIG,
	unix.SYS_FSMOUNT, unix.SYS_FSPICK, unix.SYS_MOUNT_SETATTR,
	unix.SYS_UNSHARE, unix.SYS_SETNS,

	unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY, unix.SYS_KEYCTL,

	// A file's or a terminal's commands, which can have the kernel signal
	// another process.
	unix.SYS_IOCTL,
	unix.SYS_SETPRIORITY, unix.SYS_IOPRIO_SET, unix.SYS_SCHED_SETAFFINITY, unix.SYS_SCHED_SETPARAM,
	unix.SYS_SCHED_SETSCHEDULER, unix.SYS_SCHED_SETATTR, unix.SYS_MIGRATE_PAGES, unix.SYS_MOVE_PAGES,

	unix.SYS_MSGGET, unix.SYS_MSGSND, unix.SYS_MSGRCV, unix.SYS_MSGCTL, unix.SYS_SEMGET,
	unix.SYS_SEMOP, unix.SYS_SEMTIMEDOP, unix.SYS_SEMCTL, unix.SYS_SHMGET, unix.SYS_SHMAT,
	unix.SYS_SHMCTL, unix.SYS_SHMDT, unix.SYS_MQ_OPEN, unix.SYS_MQ_UNLINK, unix.SYS_MQ_NOTIFY,
}, deniedHere...)

// filter is the program the kernel runs on each system call of the process pid.
func filter(pid uint32) []unix.SockFilter {
	// Where the call's number, its architecture and the low halves of its first
	// arguments are found.
	const nr, arch, arg, arg1, arg2 = 0, 4, 16, 24, 32
	load := func(at uint32) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: at}
	}
	// when runs the next yes instructions if the test holds, and skips no of them.
	when := func(test uint16, k uint32, yes, no uint8) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_JMP | test | unix.BPF_K, Jt: yes, Jf: no, K: k}
	}
	ret := func(v uint32) unix.SockFilter { return unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: v} }
	allow := ret(unix.SECCOMP_RET_ALLOW)
	refuse := ret(unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM))

	p := []unix.SockFilter{load(arch), when(unix.BPF_JEQ, auditArch, 1, 0), refuse, load(nr)}
	if otherABI != 0 {
		p = append(p, when(unix.BPF_JGE, otherABI, 0, 1), refuse)
	}
	// clone3 keeps its flags in memory, out of a filter's sight; "no such call"
	// sends a C library back to clone.
	p = append(p, when(unix.BPF_JEQ, unix.SYS_CLONE3, 0, 1), ret(unix.SECCOMP_RET_ERRNO|uint32(unix.ENOSYS)))
	for _, n := range denied {
		p = append(p, when(unix.BPF_JEQ, n, 0, 1), refuse)
	}
	// A thread may be started, a process not.
	p = append(p, when(unix.BPF_JEQ, unix.SYS_CLONE, 0, 4),
		load(arg), when(unix.BPF_JSET, unix.CLONE_THREAD, 0, 1), allow, refuse)
	// Go signals its own threads to interrupt them.
	for _, n := range []uint32{unix.SYS_KILL, unix.SYS_TGKILL, unix.SYS_RT_SIGQUEUEINFO, unix.SYS_RT_TGSIGQUEUEINFO} {
		p = append(p, when(unix.BPF_JEQ, n, 0, 4), load(arg), when(unix.BPF_JEQ, pid, 0, 1), allow, refuse)
	}
	p = append(p, when(unix.BPF_JEQ, unix.SYS_PRLIMIT64, 0, 5),
		load(arg), when(unix.BPF_JEQ, 0, 1, 0), when(unix.BPF_JEQ, pid, 0, 1), allow, refuse)
	p = append(p, when(unix.BPF_JEQ, unix.SYS_PRCTL, 0, 4),
		load(arg), when(unix.BPF_JEQ, unix.PR_SCHED_CORE, 0, 1), refuse, allow)
	// Who is signalled when a file is ready, with what, and whether it is.
	p = append(p, when(unix.BPF_JEQ, unix.SYS_FCNTL, 0, 9),
		load(arg1),
		when(unix.BPF_JEQ, unix.F_SETOWN, 6, 0), when(unix.BPF_JEQ, unix.F_SETSIG, 5, 0),
		when(unix.BPF_JEQ, unix.F_SETOWN_EX, 4, 0), when(unix.BPF_JEQ, unix.F_SETFL, 0, 2),
		load(arg2), when(unix.BPF_JSET, unix.O_ASYNC, 1, 0),
		allow, refuse)
	return append(p, allow)
}

// setFilter hands prog to the kernel for every thread of the process at once.
func setFilter(prog *unix.SockFprog) (uintptr, syscall.Errno) {
	r, _, e := syscall.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(prog))) // #nosec G103 -- the call takes a pointer
	return r, e
}

// filterAvailable reports why the filter cannot be set here, nil if it can.
func filterAvailable() error {
	// With no program to read, a kernel that would take one says only that.
	if _, e := setFilter(nil); e != unix.EFAULT {
		return e
	}
	return nil
}

func enterFilter() error {
	// The kernel wants no_new_privs on the thread that sets the filter, and
	// carries both to the others.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	p := filter(uint32(os.Getpid()))                           // #nosec G115 -- a process id is positive
	prog := unix.SockFprog{Len: uint16(len(p)), Filter: &p[0]} // #nosec G115 -- a few hundred
	r, e := setFilter(&prog)
	switch {
	case e != 0:
		return e
	case r != 0:
		return fmt.Errorf("thread %d could not take the filter", r)
	}
	return nil
}
