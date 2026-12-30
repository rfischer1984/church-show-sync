package conformance

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// noAccess is how the system says that a folder can't be written to.
var noAccess = strings.TrimSuffix(windows.ERROR_ACCESS_DENIED.Error(), ".")

// blockFolder makes a folder nobody can write to, and gives what undoes it.
func blockFolder(t *testing.T, dir string) (unblock func()) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	was, _, err := before.DACL()
	if err != nil {
		t.Fatal(err)
	}
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	// FILE_ADD_FILE and FILE_ADD_SUBDIRECTORY
	blocked, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: 0x2 | 0x4,
		AccessMode:        windows.DENY_ACCESS,
		Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(everyone)},
	}}, was)
	if err != nil {
		t.Fatal(err)
	}
	set := func(acl *windows.ACL) error {
		return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	}
	if err := set(blocked); err != nil {
		t.Fatal(err)
	}
	unblock = func() {
		if err := set(was); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(unblock)
	if f, err := os.CreateTemp(dir, "try-*"); err == nil {
		f.Close()
		os.Remove(f.Name())
		t.Skip("needs a folder this user can't write to")
	}
	return unblock
}

// makeHuge makes a file that size without using that much of the disk.
func makeHuge(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var n uint32
	if err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil); err != nil {
		return err
	}
	return f.Truncate(size)
}
