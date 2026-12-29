//go:build !windows

package server

import "syscall"

// openFiles is how many files, connections included, the system lets this process have open.
func openFiles() uint64 {
	var r syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &r) != nil {
		return 256
	}
	return uint64(r.Cur)
}
