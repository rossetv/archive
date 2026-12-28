//go:build !linux

package files

import "syscall"

// fragmentSize is 0 where Statfs_t counts its blocks in Bsize.
func fragmentSize(*syscall.Statfs_t) uint64 { return 0 }
