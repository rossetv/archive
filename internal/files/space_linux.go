package files

import "syscall"

func fragmentSize(st *syscall.Statfs_t) uint64 {
	return uint64(st.Frsize) //nolint:gosec,unconvert // never negative; its type differs by architecture
}
