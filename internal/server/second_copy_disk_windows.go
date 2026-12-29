package server

import (
	"errors"
	"os"
	"strconv"
	"syscall"
)

const exampleFolder = `E:\Church Show Sync`

// folderDisk names the volume a folder is on by its serial number. Windows gives each partition
// its own, so two partitions of one disk look like two disks.
func folderDisk(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info); err != nil {
		return "", err
	}
	if info.VolumeSerialNumber == 0 {
		return "", errors.New("the drive has no serial number")
	}
	return strconv.FormatUint(uint64(info.VolumeSerialNumber), 16), nil
}
