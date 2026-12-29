package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const exampleFolder = "/mnt/backup"

// folderDisk names the disk a folder is on. Partitions of one disk count as the same disk, when
// Linux says which disk they're on.
func folderDisk(path string) (string, error) {
	var s syscall.Stat_t
	if err := syscall.Stat(path, &s); err != nil {
		return "", err
	}
	dev := uint64(s.Dev)
	major, minor := (dev>>8)&0xfff|(dev>>32)&^0xfff, dev&0xff|(dev>>12)&^0xff
	number := fmt.Sprintf("%d:%d", major, minor)
	block := "/sys/dev/block/" + number
	if major == 0 { // not a disk's own number: btrfs, a network drive, or a folder in memory
		source := mountSource(path)
		if !strings.HasPrefix(source, "/dev/") {
			return number, nil
		}
		block = "/sys/class/block/" + filepath.Base(source)
	}
	real, err := filepath.EvalSymlinks(block)
	if err != nil {
		return number, nil
	}
	if exists(filepath.Join(real, "partition")) {
		real = filepath.Dir(real)
	}
	return real, nil
}

// mountSource is what's mounted where path is, such as /dev/sda2, or "".
func mountSource(path string) string {
	path, err := followed(path)
	if err != nil {
		return ""
	}
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return ""
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	best, source := "", ""
	for line := range strings.Lines(string(b)) {
		// 36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3 /dev/root rw,errors=continue
		left, right, _ := strings.Cut(line, " - ")
		mount, from := strings.Fields(left), strings.Fields(right)
		if len(mount) < 5 || len(from) < 2 {
			continue
		}
		at := unescape.Replace(mount[4])
		if len(at) >= len(best) && (path == at || strings.HasPrefix(path, strings.TrimSuffix(at, "/")+"/")) {
			best, source = at, from[1]
		}
	}
	return source
}
