package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// CloseDataFolder makes the installed server's data folder, or repairs who can open it: the
// service, Windows itself and administrators, and nobody else. The installer runs it, and again
// with every update and repair. CheckDataFolder is what the server checks at each start.
//
// A folder that somebody else owns is left as it is, and then the server refuses to start. Anybody
// can make a folder in ProgramData before the server is installed, with accounts of their own in it.
func CloseDataFolder(data string, service *windows.SID) error {
	// An administrator needs these to repair what was closed to administrators too.
	enablePrivileges("SeTakeOwnershipPrivilege", "SeRestorePrivilege", "SeBackupPrivilege")
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	list := "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + service.String() + ")"
	want, err := windows.SecurityDescriptorFromString("O:BA" + list)
	if err != nil {
		return err
	}
	acl, _, err := want.DACL()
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
	is, err := os.Lstat(data)
	if err != nil {
		return err
	}
	if !is.IsDir() {
		return fmt.Errorf("%s isn't an ordinary folder, so it was left as it is", data)
	}
	has, err := windows.GetNamedSecurityInfo(data, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("can't read who owns %s: %w", data, err)
	}
	owner, _, err := has.Owner()
	if err != nil {
		return err
	}
	if o := owner.String(); o != sidSystem && o != sidAdministrators && !owner.Equals(service) {
		return fmt.Errorf("%s belongs to %s, so it was left as it is", data, accountName(owner))
	}
	if err := setList(data, admins, acl, windows.PROTECTED_DACL_SECURITY_INFORMATION); err != nil {
		return err
	}
	// What's inside gets its rights from the folder. A file that was moved here can have its own.
	none, err := windows.ACLFromEntries(nil, nil)
	if err != nil {
		return err
	}
	return filepath.WalkDir(data, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) || path == data {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil // a link: what it leads to isn't the server's
		}
		own, err := ownRights(path)
		if err != nil || !own {
			return err
		}
		return setList(path, admins, none, windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	})
}

// ownRights: path has rights of its own, beside those from its folder.
func ownRights(path string) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("can't read who may open %s: %w", path, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		return false, err
	}
	if control&windows.SE_DACL_PROTECTED != 0 {
		return true, nil
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return true, nil
	}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return false, err
		}
		if ace.Header.AceFlags&windows.INHERITED_ACE == 0 {
			return true, nil
		}
	}
	return false, nil
}

func setList(path string, owner *windows.SID, acl *windows.ACL, how windows.SECURITY_INFORMATION) error {
	// The owner first: an owner may always change the list.
	err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, owner, nil, nil, nil)
	if err == nil {
		err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|how, nil, nil, acl, nil)
	}
	if err != nil {
		return fmt.Errorf("can't set who may open %s: %w", path, err)
	}
	return nil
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
