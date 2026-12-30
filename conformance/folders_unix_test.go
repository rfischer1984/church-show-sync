//go:build !windows

package conformance

import (
	"os"
	"testing"
)

// noAccess is how the system says that a folder can't be written to.
const noAccess = "permission denied"

// blockFolder makes a folder nobody can write to, and gives what undoes it.
func blockFolder(t *testing.T, dir string) (unblock func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("needs a folder this user can't write to")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	unblock = func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(unblock)
	return unblock
}

// makeHuge makes a file that size without using that much of the disk.
func makeHuge(path string, size int64) error { return os.Truncate(path, size) }
