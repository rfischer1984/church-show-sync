package server

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var addConnection = windows.NewLazySystemDLL("mpr.dll").NewProc("WNetAddConnection2W")

// signInToShare signs the server in to the computer that shares folder, with the name and password
// from server.env. The service isn't a person, so another computer has no reason to let it in
// otherwise. Windows remembers it until the service stops.
func signInToShare(cfg *Config, folder string) (tried bool, err error) {
	share := filepath.VolumeName(folder)
	// Only the share that server.env names gets the password. The admin page can name any computer.
	if cfg.BackupCopyUser == "" || !strings.EqualFold(share, filepath.VolumeName(cfg.BackupCopyDir)) || !strings.HasPrefix(share, `\\`) || strings.HasPrefix(share, `\\?`) || strings.HasPrefix(share, `\\.`) {
		return false, nil
	}
	name, err1 := windows.UTF16PtrFromString(share)
	user, err2 := windows.UTF16PtrFromString(cfg.BackupCopyUser)
	password, err3 := windows.UTF16PtrFromString(cfg.BackupCopyPassword)
	if err := errors.Join(err1, err2, err3); err != nil {
		return true, err
	}
	const disk, temporary = 1, 4 // RESOURCETYPE_DISK, CONNECT_TEMPORARY
	// NETRESOURCEW
	to := struct {
		scope, kind, display, usage      uint32
		local, remote, comment, provider *uint16
	}{kind: disk, remote: name}
	if code, _, _ := addConnection.Call(uintptr(unsafe.Pointer(&to)), uintptr(unsafe.Pointer(password)), uintptr(unsafe.Pointer(user)), temporary); code != 0 {
		return true, fmt.Errorf("the server can't sign in to %s as %s: %w. The name and password are in server.env, in the server's data folder", share, cfg.BackupCopyUser, windows.Errno(code))
	}
	return true, nil
}
