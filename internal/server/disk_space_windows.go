package server

import (
	"math"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var getDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func folderSpace(dir *os.File) (free, total int64, err error) {
	// A network folder needs the backslash at the end.
	path, err := syscall.UTF16PtrFromString(filepath.Clean(dir.Name()) + `\`)
	if err != nil {
		return 0, 0, err
	}
	var forUser, size uint64
	if ok, _, err := getDiskFreeSpaceEx.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&forUser)), uintptr(unsafe.Pointer(&size)), 0); ok == 0 {
		return 0, 0, err
	}
	return int64(min(forUser, math.MaxInt64)), int64(min(size, math.MaxInt64)), nil
}
