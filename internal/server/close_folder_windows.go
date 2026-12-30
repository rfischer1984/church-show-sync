package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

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
	h, what, err := openItself(data, changeRights)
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
	folder, err1 := windows.SecurityDescriptorFromString("O:BA" + closedList("ARAI", "OICIID", service))
	file, err2 := windows.SecurityDescriptorFromString("O:BA" + closedList("ARAI", "ID", service))
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	return closeInside(data, folder, file)
}

// closedList is the only list the data folder and what's in it may have, as Windows writes it.
func closedList(list, each string, service *windows.SID) string {
	return "D:" + list + "(A;" + each + ";FA;;;SY)(A;" + each + ";FA;;;BA)(A;" + each + ";FA;;;" + service.String() + ")"
}

// closeInside needs dir to be open already, so that nobody can put another folder in its place. It
// goes on after an error, so one damaged file doesn't leave the rest open.
func closeInside(dir string, folder, file *windows.SECURITY_DESCRIPTOR) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("can't look into %s: %w", dir, err)
	}
	var failed []error
	for _, e := range entries {
		if err := closeEntry(filepath.Join(dir, e.Name()), folder, file); err != nil {
			failed = append(failed, err)
		}
	}
	if n := len(failed); n > 5 {
		failed = append(failed[:5], fmt.Errorf("and %d more in %s", n-5, dir))
	}
	return errors.Join(failed...)
}

func closeEntry(path string, folder, file *windows.SECURITY_DESCRIPTOR) error {
	h, what, err := openItself(path, changeRights)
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
	if !hasRights(h, want) {
		if err := setRights(h, want); err != nil {
			return fmt.Errorf("can't set who may open %s: %w", path, err)
		}
	}
	if what == aFolder {
		return closeInside(path, folder, file)
	}
	return nil
}

// hasRights: h has this list already, and an owner that is on it. Most of a large library does.
func hasRights(h windows.Handle, want *windows.SECURITY_DESCRIPTOR) bool {
	has, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := has.Owner()
	if err != nil || owner == nil {
		return false
	}
	entries := func(sd *windows.SECURITY_DESCRIPTOR) string {
		_, list, _ := strings.Cut(sd.String(), "D:")
		_, list, _ = strings.Cut(list, "(")
		return list
	}
	short := map[string]string{sidSystem: ";SY)", sidAdministrators: ";BA)"}[owner.String()]
	if short == "" {
		short = ";" + owner.String() + ")"
	}
	return entries(has) == entries(want) && strings.Contains(entries(want), short)
}

type kind int

const (
	aFile kind = iota
	aFolder
	aLink
)

const (
	readRights   = windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES
	changeRights = readRights | windows.WRITE_DAC | windows.WRITE_OWNER
)

// openItself opens a file or folder, and a link itself and not what it leads to. While a folder is
// open, it can't be renamed or removed.
func openItself(path string, access uint32) (h windows.Handle, what kind, err error) {
	err = patiently(func() error { h, what, err = openItselfNow(path, access); return err })
	return h, what, err
}

func openItselfNow(path string, access uint32) (windows.Handle, kind, error) {
	name, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return 0, 0, err
	}
	open := func(more uint32) (windows.Handle, error) {
		return windows.CreateFile(name, access|more,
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
	case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && leadsElsewhere(h):
		return h, aLink, nil
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 && busy:
		windows.CloseHandle(h)
		return 0, 0, windows.ERROR_SHARING_VIOLATION
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		return h, aFolder, nil
	}
	return h, aFile, nil
}

// leadsElsewhere: Windows also marks other files this way, such as ones it stores compressed.
func leadsElsewhere(h windows.Handle) bool {
	var info struct{ attributes, tag uint32 } // FILE_ATTRIBUTE_TAG_INFO
	if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return true
	}
	const nameSurrogate = 0x20000000
	return info.tag&nameSurrogate != 0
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

// closeAgain gives one file or folder in the data folder the rights it should have. The service does
// that at a start. It can't when somebody else owns the file and never let the service in: only the
// installer's Repair can. The owner stays, because the service may not be allowed to change it.
func closeAgain(path string, service *windows.SID) error {
	h, what, err := openItself(path, readRights|windows.WRITE_DAC)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	each := map[kind]string{aFile: "ID", aFolder: "OICIID"}[what]
	if each == "" {
		return errors.New("it's a link to another place")
	}
	want, err := windows.SecurityDescriptorFromString(closedList("ARAI", each, service))
	if err != nil {
		return err
	}
	return windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, want)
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
