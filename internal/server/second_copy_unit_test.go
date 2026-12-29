package server

// The Second Copy where a second disk or an hour's wait is needed.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// secondCopyApp is a server whose setup file names a folder. disk is the disk that folder is on;
// the live data is on "main".
func secondCopyApp(t *testing.T, disk string) (a *App, folder string) {
	t.Helper()
	a = testApp(t)
	folder = filepath.Join(t.TempDir(), "drive")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	a.Config.BackupCopyDir = folder
	real := diskOf
	t.Cleanup(func() { diskOf = real })
	diskOf = func(path string) (string, error) {
		if path == folder {
			return disk, nil
		}
		return "main", nil
	}
	return a, folder
}

// hourlyCheck is the main check and the Second Copy's, as one hour brings.
func hourlyCheck(a *App) {
	nightlyOnce(a)
	_ = a.copyBackups(context.Background())
}

// A drive named in the setup file is set up once, without anyone. After that its empty folder
// is never mistaken for it, whatever disk that's on.
func TestSetupFileDriveIsMarkedOnlyOnce(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	if n := len(backupFiles(folder)); n != 1 {
		t.Fatalf("%d backups on the drive, want 1: %+v", n, a.BackupStatus(secondCopyBackups))
	}

	if err := os.Rename(folder, folder+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for tries := int64(1); tries <= 3; tries++ { // no main backup is due at any of these
		hourlyCheck(a)
		if s := a.BackupStatus(secondCopyBackups); s.Failure == nil || s.Failure.Tries != tries || s.LastGood == nil {
			t.Fatalf("check %d: %+v", tries, s)
		}
	}
	if s := a.BackupStatus(mainBackups); s.Failure != nil {
		t.Fatalf("the main backup isn't failing: %+v", s.Failure)
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 0 {
		t.Fatalf("written to the empty folder: %v, %v", entries, err)
	}

	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(folder+"-away", folder); err != nil {
		t.Fatal(err)
	}
	hourlyCheck(a)
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil {
		t.Fatalf("the drive is back: %+v", s.Failure)
	}
}

func TestSetupFileFolderOnTheSameDiskWaitsForAnAdmin(t *testing.T) {
	a, folder := secondCopyApp(t, "main")
	hourlyCheck(a)
	if s := a.BackupStatus(secondCopyBackups); s.Failure == nil {
		t.Fatal("it should say why there's no Second Copy")
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 0 {
		t.Fatalf("written to: %v, %v", entries, err)
	}
}

// The setup file can name another folder, or none, after a restart. The old one's failure and
// last good backup aren't the new one's.
func TestSecondCopyStatusFollowsTheFolder(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	if a.BackupStatus(secondCopyBackups).LastGood == nil {
		t.Fatal("the first copy should work")
	}
	a.Config.BackupCopyDir = folder + "-other"
	hourlyCheck(a)
	if s := a.BackupStatus(secondCopyBackups); s.Failure == nil || s.LastGood != nil {
		t.Fatalf("a folder that never had a copy: %+v", s)
	}
	a.Config.BackupCopyDir = ""
	hourlyCheck(a)
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil || s.LastGood != nil {
		t.Fatalf("turned off: %+v", s)
	}
}

// An older backup that the main folder can't supply doesn't stop the newer ones.
func TestOlderBackupWithoutAllItsFilesIsLeftOut(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	undo := failNextBackups(t, a) // records a file the backup folder doesn't get
	old := filepath.Join(a.Config.BackupDir, "sync-1000.sqlite")
	if err := dbCopyLive(a.Config.DBPath(), old); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	undo()
	if err := a.DB.Run(func(c *Conn) error { _, err := c.Exec("DELETE FROM blobs"); return err }); err != nil {
		t.Fatal(err)
	}
	hourlyCheck(a)
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil || s.LastGood == nil {
		t.Fatalf("the newest backup is complete: %+v", s)
	}
	if files := backupFiles(folder); len(files) != 1 || files[0].Name == filepath.Base(old) {
		t.Fatalf("only the complete one belongs there: %v", files)
	}
}

// The numbers kept go by the time in the name, and other files are left alone.
func TestSecondCopyKeepsTheNewest(t *testing.T) {
	a, folder := secondCopyApp(t, "usb") // Backups to keep: 2
	for _, name := range []string{"sync-1000.sqlite", "sync-2000.sqlite", "sync-2000-1.sqlite", "sync-notes.sqlite", "manual-sync-1.sqlite"} {
		if err := os.WriteFile(filepath.Join(folder, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hourlyCheck(a)
	for name, want := range map[string]bool{"sync-1000.sqlite": false, "sync-2000.sqlite": false, "sync-2000-1.sqlite": true, "sync-notes.sqlite": true, "manual-sync-1.sqlite": true} {
		if exists(filepath.Join(folder, name)) != want {
			t.Errorf("%s is there: %v, want %v", name, !want, want)
		}
	}
}

// A marker that disappears part-way ends the copy.
func TestCopyStopsWhenTheMarkerGoes(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	c, err := a.openCopyFolder(context.Background(), nil, folder)
	if err != nil {
		t.Fatal(err)
	}
	defer c.root.Close()
	if err := os.Remove(filepath.Join(folder, secondCopyMarker)); err != nil {
		t.Fatal(err)
	}
	newest := backupsIn(a.Config.BackupDir, &nightlyBackups)[0]
	if err := os.Remove(filepath.Join(folder, filepath.Base(newest.path))); err != nil {
		t.Fatal(err)
	}
	if _, err := c.backup(newest); err == nil {
		t.Fatal("the copy went on without the marker")
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 0 {
		t.Fatalf("written after the marker went: %v, %v", entries, err)
	}
}

// A drive that's unplugged while its files are reread isn't written to, and its files aren't
// taken for damaged.
func TestCheckStopsWhenTheMarkerGoes(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	name := filepath.Base(backupsIn(folder, &nightlyBackups)[0].path)
	bad := filepath.Join(folder, "blobs", "ab", "ab"+strings.Repeat("0", 62))
	if err := os.MkdirAll(filepath.Dir(bad), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{bad, filepath.Join(folder, name)} {
		if err := os.WriteFile(p, []byte("damaged"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	err := a.rereadSecondCopy(context.Background(), nil, folder, func() { _ = os.Remove(filepath.Join(folder, secondCopyMarker)) })
	if err == nil {
		t.Fatal("the check went on without the marker")
	}
	if b, err := os.ReadFile(filepath.Join(folder, name)); err != nil || string(b) != "damaged" {
		t.Fatalf("written after the marker went: %q, %v", b, err)
	}
	if s := a.BackupStatus(secondCopyBackups); s.LastCheck != nil || len(s.Damaged) != 0 {
		t.Fatalf("nothing was found out: %+v", s)
	}
}

// The Second Copy is reread every week too.
func TestSecondCopyIsRereadEveryWeek(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	check := func() {
		run := a.secondCopy.begin()
		defer a.secondCopy.end(run)
		a.checkSecondCopy(context.Background(), run)
	}
	check()
	if a.BackupStatus(secondCopyBackups).LastCheck == nil {
		t.Fatal("the first check comes with the first copy")
	}
	copyOf := backupsIn(folder, &nightlyBackups)[0].path
	if err := os.WriteFile(copyOf, []byte("damaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		days     int64
		repaired bool
	}{{6, false}, {7, true}} {
		if err := a.DB.Run(func(conn *Conn) error {
			s, err := backupStatusLoad(conn, secondCopyBackups)
			if err != nil {
				return err
			}
			at := now() - c.days*day
			s.LastCheck = &at
			return backupStatusSave(conn, now(), secondCopyBackups, s, "")
		}); err != nil {
			t.Fatal(err)
		}
		check()
		if _, err := readBackup(copyOf); (err == nil) != c.repaired {
			t.Fatalf("%d days later: %v", c.days, err)
		}
	}
}
