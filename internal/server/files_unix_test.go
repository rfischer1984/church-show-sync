//go:build !windows

package server

import (
	"os"
	"testing"
)

// shutFolder makes a folder nobody can open, and gives what undoes it.
func shutFolder(t *testing.T, dir string) (open func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("needs a folder this user can't open")
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	open = func() { _ = os.Chmod(dir, 0o755) }
	t.Cleanup(open)
	return open
}
