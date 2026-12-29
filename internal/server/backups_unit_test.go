package server

// Manual and nightly backups, and the nightly housekeeping, which the conformance tests can only
// reach by waiting a day.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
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

// failNextBackups makes every backup of a fail until undo is called: a file stands where the
// backup's file folder belongs.
func failNextBackups(t *testing.T, a *App) (undo func()) {
	t.Helper()
	hash := BlobHash("ab" + strings.Repeat("0", 62))
	if err := a.DB.Run(func(c *Conn) error {
		_, err := c.Exec("INSERT INTO blobs(hash, size, created) VALUES(?1, 4, ?2)", hash, now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	live, inTheWay := a.Blobs.Path(hash), filepath.Join(a.Config.BackupDir, "blobs")
	for _, dir := range []string{filepath.Dir(live), a.Config.BackupDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{live, inTheWay} {
		if err := os.WriteFile(p, []byte("file"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		if err := os.Remove(inTheWay); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFailedBackupIsTriedAtEveryHourlyCheck(t *testing.T) {
	a := testApp(t)
	nightlyOnce(a)
	good := a.BackupStatus(mainBackups).LastGood
	if good == nil {
		t.Fatal("the first check makes a backup")
	}
	nightlyOnce(a)
	if n := len(backupFiles(a.Config.BackupDir)); n != 1 {
		t.Fatalf("an hour after a good backup, no other is due: %d backups", n)
	}

	undo := failNextBackups(t, a)
	if _, err := runBackup(a, &manualBackups); err == nil {
		t.Fatal("the backup should fail")
	}
	for tries := int64(2); tries <= 4; tries++ {
		nightlyOnce(a)
		s := a.BackupStatus(mainBackups)
		if s.Failure == nil || s.Failure.Tries != tries || s.LastGood == nil || *s.LastGood != *good {
			t.Fatalf("check %d: %+v", tries, s)
		}
	}
	if n := len(backupFiles(a.Config.BackupDir)); n != 1 {
		t.Fatalf("the good backup stays, alone: %d backups", n)
	}
	undo()
	nightlyOnce(a)
	if s := a.BackupStatus(mainBackups); s.Failure != nil {
		t.Fatalf("one success clears the failure: %+v", s.Failure)
	}
	if n := len(backupFiles(a.Config.BackupDir)); n != 2 {
		t.Fatalf("%d backups, want 2", n)
	}
}

// A database that can't be written to (a full disk) doesn't hide the failure.
func TestBackupFailureShowsWhenItCantBeSaved(t *testing.T) {
	a := testApp(t)
	undo := failNextBackups(t, a)
	pragma := func(q string) {
		t.Helper()
		if err := a.DB.Run(func(c *Conn) error { return c.ExecBatch(q) }); err != nil {
			t.Fatal(err)
		}
	}
	pragma("PRAGMA query_only = 1")
	for tries := int64(1); tries <= 2; tries++ {
		nightlyOnce(a)
		if s := a.BackupStatus(mainBackups); s.Failure == nil || s.Failure.Tries != tries {
			t.Fatalf("try %d: %+v", tries, s)
		}
	}
	pragma("PRAGMA query_only = 0")
	undo()
	nightlyOnce(a)
	if s := a.BackupStatus(mainBackups); s.Failure != nil || s.LastGood == nil {
		t.Fatalf("one success clears the failure: %+v", s)
	}
}

// A database copy left by a server that stopped during a backup is removed once it's old.
func TestUnfinishedBackupIsRemovedNextDay(t *testing.T) {
	a := testApp(t)
	if err := os.MkdirAll(a.Config.BackupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	old, recent := filepath.Join(a.Config.BackupDir, "sync-1.partial"), filepath.Join(a.Config.BackupDir, "sync-2.partial")
	for _, p := range []string{old, recent} {
		if err := os.WriteFile(p, []byte("half"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(old, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	if _, err := RunBackup(a); err != nil {
		t.Fatal(err)
	}
	if exists(old) || !exists(recent) {
		t.Fatalf("old one there: %v, recent one there: %v", exists(old), exists(recent))
	}
}

// `suite-sync user add` runs beside the server, which may be saving something at that moment,
// such as how a backup went. The command waits its turn.
func TestAddingAUserWaitsForAnotherProcessToSave(t *testing.T) {
	a := testApp(t)
	other, err := connect(a.Config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	saved := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		_, err := other.Exec("COMMIT")
		saved <- err
	}()
	if _, err := CLIAddUser(a, "pat@x.org", "Pat", "x", false); err != nil {
		t.Fatal(err)
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
}

func TestBackupFilesAreRereadEveryWeek(t *testing.T) {
	a := testApp(t)
	const text = "a picture"
	sum := sha256.Sum256([]byte(text))
	hash := BlobHash(hex.EncodeToString(sum[:]))
	if _, err := a.Blobs.Put(hash, strings.NewReader(text), mib); err != nil {
		t.Fatal(err)
	}
	if err := a.DB.Run(func(c *Conn) error {
		_, err := c.Exec("INSERT INTO blobs(hash, size, created) VALUES(?1, ?2, ?3)", hash, len(text), now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	nightlyOnce(a)
	weeklyOnce(ctx, a)
	first := a.BackupStatus(mainBackups).LastCheck
	if first == nil {
		t.Fatal("the first check runs with the first nightly one")
	}

	kept := filepath.Join(a.Config.BackupDir, "blobs", string(hash[:2]), string(hash))
	if err := os.WriteFile(kept, []byte("a pictuRe"), 0o644); err != nil {
		t.Fatal(err)
	}
	reads := func() string {
		t.Helper()
		b, err := os.ReadFile(kept)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	age := func(days int64) {
		t.Helper()
		if err := a.DB.Run(func(c *Conn) error {
			s, err := backupStatusLoad(c, mainBackups)
			if err != nil {
				return err
			}
			at := now() - days*day
			s.LastCheck = &at
			return backupStatusSave(c, now(), mainBackups, s, "")
		}); err != nil {
			t.Fatal(err)
		}
	}
	age(6)
	weeklyOnce(ctx, a)
	if reads() == text {
		t.Fatal("six days later no check is due")
	}
	age(7)
	weeklyOnce(ctx, a)
	if reads() != text {
		t.Fatal("a week later the check replaces the damaged file")
	}
	if s := a.BackupStatus(mainBackups); s.LastCheck == nil || *s.LastCheck < *first || s.Failure != nil {
		t.Fatalf("after the check: %+v", s)
	}
}
