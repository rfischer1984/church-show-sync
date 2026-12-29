package conformance

// A backup is listed only when it's complete, and the admin page says when backups fail.

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func (s *setSetup) backups() any {
	s.t.Helper()
	r := s.call("GET", backupsURL, s.adminPage, nil)
	expect(s.t, r, 200, "backups")
	return r.V
}

// firstBackup waits for the backup the server makes when it starts, and gives the list then.
func (s *setSetup) firstBackup() any {
	s.t.Helper()
	return s.backupsWhen("the first backup", func(v any) bool { return get(v, "status", "main", "last_good") != nil })
}

func (s *setSetup) backupsWhen(what string, done func(v any) bool) any {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		v := s.backups()
		if get(v, "running") == false && done(v) {
			return v
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("%s didn't happen: %v", what, v)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// blockFolder makes a folder nobody can write to, and gives what undoes it.
func blockFolder(t *testing.T, dir string) (unblock func()) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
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

func (s *setSetup) backupFile(hash string) string {
	return filepath.Join(s.dir, "backups", "blobs", hash[:2], hash)
}

// The December 2026 failure: one folder inside the backup's file folder couldn't be written to.
func TestFailedBackupIsNotListedAndClearsAfterASuccess(t *testing.T) {
	s := setNew(t)
	before := s.firstBackup()
	eq(t, get(before, "status", "main", "failure"), nil)
	code, hash := s.upload(s.pat, []byte("a picture"))
	eq(t, code, 201)
	unblock := blockFolder(t, filepath.Dir(s.backupFile(hash)))

	var since any
	for try := 1; try <= 4; try++ { // more tries than backups are kept
		r := s.call("POST", backupsURL, s.adminPage, nil)
		expect(t, r, 500, "Back Up Now")
		v := s.backups()
		eq(t, get(v, "files"), get(before, "files"), "only the earlier backup is listed")
		eq(t, get(v, "status", "main", "last_good"), get(before, "status", "main", "last_good"))
		eq(t, get(v, "status", "main", "failure", "tries"), try)
		reason := get(v, "status", "main", "failure", "reason").(string)
		if !strings.Contains(reason, hash) || !strings.Contains(reason, "permission denied") {
			t.Fatalf("the reason doesn't say what went wrong: %q", reason)
		}
		eq(t, get(r.V, "error"), "The backup failed: "+reason)
		if try == 1 {
			since = get(v, "status", "main", "failure", "since")
		}
		eq(t, get(v, "status", "main", "failure", "since"), since)
	}
	left, _ := filepath.Glob(filepath.Join(s.dir, "backups", "*.partial"))
	eq(t, len(left), 0, "unfinished database copies are removed")
	eq(t, len(s.kindTexts("backup")), 1, "one line for the whole failure")

	// The failure is saved, and the next check tries again although last night's backup is new.
	s.restart()
	v := s.backupsWhen("another try", func(v any) bool { return get(v, "status", "main", "failure", "tries") == 5.0 })
	eq(t, get(v, "status", "main", "failure", "since"), since)
	eq(t, get(v, "files"), get(before, "files"))

	unblock()
	r := s.call("POST", backupsURL, s.adminPage, nil)
	expect(t, r, 200, "Back Up Now")
	eq(t, get(r.V, "backups", "status", "main", "failure"), nil)
	eq(t, get(r.V, "backups", "status", "main", "last_good"), get(r.V, "backup", "created"))
	eq(t, len(arr(get(s.backups(), "files"))), 2)
	if b, err := os.ReadFile(s.backupFile(hash)); err != nil || string(b) != "a picture" {
		t.Fatalf("the backup's file: %q, %v", b, err)
	}
	acts := s.kindTexts("backup")
	eq(t, len(acts), 3)
	working := "Backups are working again: " + get(r.V, "backup", "name").(string)
	if !slices.Contains(acts, working) || !strings.HasPrefix(acts[2], "Backups started failing: ") {
		t.Fatalf("Sync Activity: %v", acts)
	}
}

func TestBackupCopiesAWrongSizeFileAgain(t *testing.T) {
	s := setNew(t)
	s.firstBackup()
	_, hash := s.upload(s.pat, []byte("a picture"))
	expect(t, s.call("POST", backupsURL, s.adminPage, nil), 200, "Back Up Now")
	if err := os.WriteFile(s.backupFile(hash), []byte("a pic"), 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, s.call("POST", backupsURL, s.adminPage, nil), 200, "Back Up Now")
	if b, err := os.ReadFile(s.backupFile(hash)); err != nil || string(b) != "a picture" {
		t.Fatalf("the backup's file: %q, %v", b, err)
	}
}

// A backup that would lack a file, or hold a cut-off one, isn't listed.
func TestBackupFailsWhenTheLiveFileIsNoGood(t *testing.T) {
	s := setNew(t)
	before := s.firstBackup()
	_, hash := s.upload(s.pat, []byte("a picture"))
	live := filepath.Join(s.dir, "data", "blobs", hash[:2], hash)
	for _, c := range []struct {
		spoil func() error
		words string
	}{
		{func() error { return os.WriteFile(live, []byte("a pic"), 0o644) }, "wrong size"},
		{func() error { return os.Remove(live) }, "missing"},
	} {
		if err := c.spoil(); err != nil {
			t.Fatal(err)
		}
		r := s.call("POST", backupsURL, s.adminPage, nil)
		expect(t, r, 500, c.words)
		if msg := get(r.V, "error").(string); !strings.Contains(msg, c.words) || !strings.Contains(msg, hash) {
			t.Fatalf("want %q and the file's name: %q", c.words, msg)
		}
		eq(t, get(s.backups(), "files"), get(before, "files"))
	}
}
