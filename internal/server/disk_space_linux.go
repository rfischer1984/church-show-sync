package server

import (
	"os"
	"syscall"
)

// folderSpace counts in Frsize. Some network and USB drives give a larger Bsize, which is only
// the best size to read and write in.
func folderSpace(dir *os.File) (free, total int64, err error) {
	var s syscall.Statfs_t
	if err := syscall.Fstatfs(int(dir.Fd()), &s); err != nil {
		return 0, 0, err
	}
	unit := int64(s.Frsize)
	if unit <= 0 {
		unit = int64(s.Bsize)
	}
	return int64(s.Bavail) * unit, int64(s.Blocks) * unit, nil
}
