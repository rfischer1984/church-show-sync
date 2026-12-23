package server

// Manual and nightly backups, and the nightly housekeeping, which the conformance tests can only
// reach by waiting a day.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func countKinds(files []BackupFile) (nightly, manual int) {
	for _, f := range files {
		if f.Manual {
			manual++
		} else {
			nightly++
		}
	}
	return
}

func TestManualBackupsDontPushOutNightlyOnes(t *testing.T) {
	a := testApp(t) // Backups to keep: 2
	if !nightlyBackupDue(a.Config.BackupDir) {
		t.Fatal("no backups yet: a nightly one is due")
	}
	for range 3 {
		if _, err := RunBackup(a); err != nil {
			t.Fatal(err)
		}
	}
	for range manualKeep + 2 {
		if _, err := runBackup(a, &manualBackups); err != nil {
			t.Fatal(err)
		}
	}
	files := backupFiles(a.Config.BackupDir)
	if nightly, manual := countKinds(files); nightly != 2 || manual != manualKeep {
		t.Fatalf("kept %d nightly and %d manual backups, want 2 and %d: %v", nightly, manual, manualKeep, files)
	}
	if !files[0].Manual || filepath.Ext(files[0].Name) != ".sqlite" || files[0].Name[:len(manualBackups.prefix)] != manualBackups.prefix {
		t.Fatalf("newest first, a manual one: %v", files[0])
	}
	if nightlyBackupDue(a.Config.BackupDir) {
		t.Fatal("a nightly backup was just made")
	}

	// Manual backups alone don't put the nightly one off.
	b := testApp(t)
	if _, err := runBackup(b, &manualBackups); err != nil {
		t.Fatal(err)
	}
	if !nightlyBackupDue(b.Config.BackupDir) {
		t.Fatal("a manual backup counted as the nightly one")
	}
	nightlyOnce(b)
	if nightly, manual := countKinds(backupFiles(b.Config.BackupDir)); nightly != 1 || manual != 1 {
		t.Fatalf("after the nightly check: %d nightly, %d manual", nightly, manual)
	}
}

// A backup whose pruning fails is still made, and answered as made.
func TestBackupMadeWhenPruneFails(t *testing.T) {
	a := testApp(t)
	stuck := filepath.Join(a.Config.BackupDir, "sync-1.sqlite")
	if err := os.MkdirAll(filepath.Join(stuck, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stuck, old, old); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		p, err := RunBackup(a)
		if err != nil {
			t.Fatalf("the prune failed, but the backup was made: %v", err)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHousekeepingRunsWithoutADueBackup(t *testing.T) {
	a := testApp(t)
	if _, err := RunBackup(a); err != nil {
		t.Fatal(err)
	}
	var user ID
	oldDevice := func() ID {
		t.Helper()
		var id ID
		if err := a.DB.Run(func(c *Conn) (err error) {
			if user == "" {
				u, err := accountsCreateUser(c, "pat@x.org", "Pat", "x", false)
				if err != nil {
					return err
				}
				user = u.ID
			}
			if id, err = accountsCreateDevice(c, user, "churchshow", "Old Laptop", string(NewID())); err != nil {
				return err
			}
			_, err = c.Exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", now()-200*day, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	signedIn := func(id ID) bool {
		t.Helper()
		var n int
		if err := a.DB.Run(func(c *Conn) error { return c.QueryRow("SELECT COUNT(*) FROM devices WHERE id = ?1", id).Scan(&n) }); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}

	first := oldDevice()
	nightlyOnce(a)
	if signedIn(first) {
		t.Fatal("the first check after a start does the housekeeping, with no backup due")
	}
	if nightly, _ := countKinds(backupFiles(a.Config.BackupDir)); nightly != 1 {
		t.Fatalf("no backup was due: %d nightly backups", nightly)
	}
	second := oldDevice()
	nightlyOnce(a)
	if !signedIn(second) {
		t.Fatal("housekeeping is once a day, not every hourly check")
	}
	a.housekept = a.housekept.Add(-25 * time.Hour)
	nightlyOnce(a)
	if signedIn(second) {
		t.Fatal("a day later the housekeeping runs again, still with no backup due")
	}
}
