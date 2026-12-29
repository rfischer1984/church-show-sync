package server

import (
	"regexp"
	"syscall"
)

const exampleFolder = "/Volumes/Backup/Church Show Sync"

var macDisk = regexp.MustCompile(`^/dev/disk\d+`)

// folderDisk names the disk a folder is on. On a Mac the volumes of one disk are parts of it
// (/dev/disk3s1 and /dev/disk3s5). A network drive's name is its address.
func folderDisk(path string) (string, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return "", err
	}
	var from []byte
	for _, c := range s.Mntfromname {
		if c == 0 {
			break
		}
		from = append(from, byte(c))
	}
	if disk := macDisk.Find(from); disk != nil {
		return string(disk), nil
	}
	return string(from), nil
}
