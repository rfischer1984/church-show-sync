package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// ErrNotOurFolder is about a data folder that the installer didn't make. Nothing may be written to
// it, not even a log.
var ErrNotOurFolder = errors.New("the server doesn't use it")

// CloseDataFolder makes the installed server's data folder, or repairs who can open it: the
// service, Windows itself and administrators, and nobody else. The installer runs it, and again
// with every update and repair. CheckDataFolder is what the server checks at each start.
//
// A link, or a folder that somebody else owns, is left as it is, and then the server doesn't start.
// Anybody can make one in ProgramData before the server is installed, with accounts of their own in
// it.
//
// Everything is opened once and not followed when it's a link, and the rights are set on what was
// opened. A name could lead somewhere else a moment later.
func CloseDataFolder(data string, service *windows.SID) error {
	// An administrator needs these to repair what was closed to administrators too.
	enablePrivileges("SeTakeOwnershipPrivilege", "SeRestorePrivilege", "SeBackupPrivilege")
	want, err := windows.SecurityDescriptorFromString("O:BA" + closedList("P", "OICI", service))
	if err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(data)
	if err != nil {
		return err
	}
	// Closed from the first moment.
	err = windows.CreateDirectory(path, &windows.SecurityAttributes{Length: 24, SecurityDescriptor: want})
	if err == nil {
		return nil
	}
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("can't make the data folder %s: %w", data, err)
	}
	h, what, err := openItself(data)
	if err != nil {
		return fmt.Errorf("can't open the data folder %s: %w", data, err)
	}
	defer windows.CloseHandle(h)
	if what != aFolder {
		return fmt.Errorf("%s isn't an ordinary folder: %w", data, ErrNotOurFolder)
	}
	has, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("can't read who owns %s: %w", data, err)
	}
	owner, _, err := has.Owner()
	if err != nil {
		return err
	}
	if o := owner.String(); o != sidSystem && o != sidAdministrators && !owner.Equals(service) {
		return fmt.Errorf("%s belongs to %s: %w", data, accountName(owner), ErrNotOurFolder)
	}
	if err := setRights(h, want); err != nil {
		return fmt.Errorf("can't set who may open %s: %w", data, err)
	}
	// What's inside gets the same. Windows would do that by itself, but it follows names.
	folder, err1 := windows.SecurityDescriptorFromString("O:BA" + closedList("AI", "OICIID", service))
	file, err2 := windows.SecurityDescriptorFromString("O:BA" + closedList("AI", "ID", service))
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	return closeInside(data, folder, file)
}

// closedList is the only list the data folder and what's in it may have, as Windows writes it.
func closedList(list, each string, service *windows.SID) string {
	return "D:" + list + "(A;" + each + ";FA;;;SY)(A;" + each + ";FA;;;BA)(A;" + each + ";FA;;;" + service.String() + ")"
}

// closeInside needs dir to be open already, so that nobody can put another folder in its place.
func closeInside(dir string, folder, file *windows.SECURITY_DESCRIPTOR) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("can't look into %s: %w", dir, err)
	}
	for _, e := range entries {
		if err := closeEntry(filepath.Join(dir, e.Name()), folder, file); err != nil {
			return err
		}
	}
	return nil
}

func closeEntry(path string, folder, file *windows.SECURITY_DESCRIPTOR) error {
	h, what, err := openItself(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("can't open %s: %w", path, err)
	}
	defer windows.CloseHandle(h)
	want := file
	switch what {
	case aLink:
		return nil // what it leads to isn't the server's
	case aFolder:
		want = folder
	}
	if err := setRights(h, want); err != nil {
		return fmt.Errorf("can't set who may open %s: %w", path, err)
	}
	if what == aFolder {
		return closeInside(path, folder, file)
	}
	return nil
}

type kind int

const (
	aFile kind = iota
	aFolder
	aLink
)

// openItself opens a file or folder to change its rights, and a link itself and not what it leads
// to. While a folder is open, it can't be renamed or removed.
func openItself(path string) (windows.Handle, kind, error) {
	name, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return 0, 0, err
	}
	open := func(more uint32) (windows.Handle, error) {
		return windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC|windows.WRITE_OWNER|windows.FILE_READ_ATTRIBUTES|more,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	}
	// Only somebody who reads a folder keeps it in its place.
	h, err := open(windows.FILE_READ_DATA)
	busy := errors.Is(err, windows.ERROR_SHARING_VIOLATION)
	if busy {
		h, err = open(0)
	}
	if err != nil {
		return 0, 0, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return 0, 0, err
	}
	switch {
	case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		return h, aLink, nil
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 && busy:
		windows.CloseHandle(h)
		return 0, 0, windows.ERROR_SHARING_VIOLATION
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		return h, aFolder, nil
	}
	return h, aFile, nil
}

// longPath lets Windows open paths over 260 characters.
func longPath(path string) string {
	if len(path) < 240 || !filepath.IsAbs(path) || path[0] == '\\' {
		return path
	}
	return `\\?\` + filepath.Clean(path)
}

// setRights changes only what was opened. SetSecurityInfo would go on to what's inside.
func setRights(h windows.Handle, want *windows.SECURITY_DESCRIPTOR) error {
	// The owner first: an owner may always change the list.
	if err := windows.SetKernelObjectSecurity(h, windows.OWNER_SECURITY_INFORMATION, want); err != nil {
		return err
	}
	return windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, want)
}

// closeAgain gives one file or folder in the data folder the rights it should have, and what's in
// it too. The service does that at a start, so its own account becomes the owner.
func closeAgain(path string, service *windows.SID) error {
	folder, err1 := windows.SecurityDescriptorFromString("O:" + service.String() + closedList("AI", "OICIID", service))
	file, err2 := windows.SecurityDescriptorFromString("O:" + service.String() + closedList("AI", "ID", service))
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	return closeEntry(path, folder, file)
}

// enablePrivileges turns on what this account has but Windows keeps off until it's asked for. What
// it doesn't have stays off, and then the step that needs it says so.
func enablePrivileges(names ...string) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return
	}
	defer token.Close()
	for _, name := range names {
		p := windows.Tokenprivileges{PrivilegeCount: 1}
		p.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
		n, err := windows.UTF16PtrFromString(name)
		if err != nil || windows.LookupPrivilegeValue(nil, n, &p.Privileges[0].Luid) != nil {
			continue
		}
		_ = windows.AdjustTokenPrivileges(token, false, &p, 0, nil, nil)
	}
}
