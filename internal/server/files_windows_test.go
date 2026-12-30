package server

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// shutFolder makes a folder nobody can open, and gives what undoes it.
func shutFolder(t *testing.T, dir string) (open func()) {
	t.Helper()
	const inside = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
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
	shut, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.FILE_GENERIC_READ &^ (windows.READ_CONTROL | windows.SYNCHRONIZE),
		AccessMode:        windows.DENY_ACCESS,
		Inheritance:       inside,
		Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(everyone)},
	}}, was)
	if err != nil {
		t.Fatal(err)
	}
	set := func(acl *windows.ACL) error {
		return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	}
	// Open from before, because a shut folder may not even open for undoing it.
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := set(shut); err != nil {
		t.Fatal(err)
	}
	open = sync.OnceFunc(func() {
		defer windows.CloseHandle(h)
		if err := windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, before); err != nil {
			t.Error(err)
		}
		if err := set(was); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(open)
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("needs a folder this user can't open")
	}
	return open
}

// scanned opens a file as a virus scanner does, for a while.
func scanned(t *testing.T, path string, d time.Duration) {
	t.Helper()
	f, err := os.Open(path) // Go doesn't let others rename or remove it meanwhile
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); time.Sleep(d); f.Close() }()
	t.Cleanup(func() { <-done })
}

func TestFilesThatAreBeingScanned(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "old")
	write(t, from, "new")
	write(t, to, "old")
	scanned(t, from, 300*time.Millisecond)
	scanned(t, to, 600*time.Millisecond)
	if err := renameFile(from, to); err != nil {
		t.Fatal(err)
	}
	holds(t, to, "new")
	scanned(t, to, 300*time.Millisecond)
	if err := removeFile(to); err != nil {
		t.Fatal(err)
	}
	if exists(to) {
		t.Fatal("it's still there")
	}
}

func TestFileThatStaysOpenIsGivenUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	write(t, path, "text")
	scanned(t, path, busyFileTime+2*time.Second)
	start := time.Now()
	if err := removeFile(path); err == nil {
		t.Fatal("Windows removed an open file, so this test tries nothing")
	}
	if d := time.Since(start); d < busyFileTime || d > busyFileTime+time.Second {
		t.Fatalf("it took %v", d)
	}
}
