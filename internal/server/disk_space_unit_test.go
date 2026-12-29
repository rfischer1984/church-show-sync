package server

// The disk space warning at exact sizes, and with two disks.

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const gb = 1_000_000_000

// fakeDisks gives each folder a disk with this much free. A folder that isn't in free can't be
// measured.
func fakeDisks(t *testing.T, free map[string]int64) {
	t.Helper()
	real := freeSpace
	t.Cleanup(func() { freeSpace = real })
	freeSpace = func(dir *os.File) (int64, int64, error) {
		n, ok := free[filepath.Clean(dir.Name())]
		if !ok {
			return 0, 0, errors.New("the drive doesn't answer")
		}
		return n, 500 * gb, nil
	}
}

// addFile records an uploaded file of this size in the live data. It's a hole, so it takes no room.
func addFile(t *testing.T, a *App, hash BlobHash, size int64) {
	t.Helper()
	if err := a.DB.Run(func(c *Conn) error {
		_, err := c.Exec("INSERT INTO blobs(hash, size, created) VALUES(?1, ?2, ?3)", hash, size, now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	putHole(t, a.Blobs, hash, size)
}

func putHole(t *testing.T, b *Blobs, hash BlobHash, size int64) {
	t.Helper()
	p := b.Path(hash)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(p, size); err != nil {
		t.Skipf("this disk can't hold a file with a hole: %v", err)
	}
}

func testHash(first string) BlobHash {
	return BlobHash(first + "00000000000000000000000000000000000000000000000000000000000000")
}

func TestLowSpaceAppearsAndClearsAtTheRightSizes(t *testing.T) {
	a := testApp(t)
	free := map[string]int64{a.Config.BackupDir: gb - 1}
	fakeDisks(t, free)
	nightlyOnce(a) // makes the backup, so no other is due
	low := func() *SpaceWarning { return a.lowSpace()[mainBackups] }
	check := func(what string, has int64, want bool) {
		t.Helper()
		free[a.Config.BackupDir] = has
		nightlyOnce(a)
		if (low() != nil) != want {
			t.Fatalf("%s, %d free: %+v", what, has, low())
		}
	}
	check("under the least", gb-1, true)
	check("the least", gb, false)

	// 10 GB to copy, and 10% more. The database is well under 100 MB.
	addFile(t, a, testHash("ab"), 10*gb)
	check("under what's needed", 11*gb-1, true)
	check("enough", 11*gb+gb/10, false)
	if s := a.BackupStatus(mainBackups); s.Failure != nil {
		t.Fatalf("a warning isn't a Failed Backup: %+v", s.Failure)
	}

	// A file already there doesn't count. One at the wrong size is copied again, so it does.
	there := &Blobs{root: filepath.Join(a.Config.BackupDir, "blobs")}
	putHole(t, there, testHash("ab"), 10*gb)
	check("already copied", 2*gb, false)
	putHole(t, there, testHash("ab"), 10*gb-1)
	check("the wrong size", 2*gb, true)

	// Nothing can copy a file that's gone, so it needs no room.
	if err := os.Remove(a.Blobs.Path(testHash("ab"))); err != nil {
		t.Fatal(err)
	}
	check("gone from the live data", 2*gb, false)
}

func TestUnreadableSpaceGivesNoWarning(t *testing.T) {
	a := testApp(t)
	free := map[string]int64{a.Config.BackupDir: 5}
	fakeDisks(t, free)
	nightlyOnce(a)
	began := now() - 1000
	if err := a.DB.Run(func(c *Conn) error { _, err := c.Exec("UPDATE low_space SET since = ?1", began); return err }); err != nil {
		t.Fatal(err)
	}
	delete(free, a.Config.BackupDir)
	nightlyOnce(a)
	if w := a.lowSpace()[mainBackups]; w != nil {
		t.Fatalf("not known, so no warning: %+v", w)
	}
	free[a.Config.BackupDir] = 5
	nightlyOnce(a)
	if w := a.lowSpace()[mainBackups]; w == nil || w.Since != began {
		t.Fatalf("the same warning goes on: %+v", w)
	}
}

// A full disk can also keep the record from being saved.
func TestLowSpaceShowsWhenItCantBeSaved(t *testing.T) {
	a := testApp(t)
	nightlyOnce(a)
	free := map[string]int64{a.Config.BackupDir: 5}
	fakeDisks(t, free)
	pragma := func(q string) {
		t.Helper()
		if err := a.DB.Run(func(c *Conn) error { return c.ExecBatch(q) }); err != nil {
			t.Fatal(err)
		}
	}
	pragma("PRAGMA query_only = 1")
	nightlyOnce(a)
	first := a.lowSpace()[mainBackups]
	if first == nil {
		t.Fatal("no warning")
	}
	pragma("PRAGMA query_only = 0")
	time.Sleep(1100 * time.Millisecond)
	nightlyOnce(a)
	a.space = diskSpace{} // a restart
	nightlyOnce(a)
	if w := a.lowSpace()[mainBackups]; w == nil || w.Since != first.Since {
		t.Fatalf("began at %d: %+v", first.Since, w)
	}
}

func TestFoldersOnOneDiskNeedRoomForBoth(t *testing.T) {
	for _, disk := range []string{"main", "usb"} {
		a, folder := secondCopyApp(t, "usb")
		hourlyCheck(a) // sets up the drive
		diskOf = func(path string) (string, error) {
			if path == folder {
				return disk, nil
			}
			return "main", nil
		}
		free := map[string]int64{a.Config.BackupDir: 15 * gb, folder: 15 * gb}
		fakeDisks(t, free)
		addFile(t, a, testHash("ab"), 10*gb)
		look := func() (main, second *SpaceWarning) {
			a.checkMainSpace()
			root, server, err := a.openSecondCopy(folder)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			a.checkSecondSpace(&copyFolder{ctx: t.Context(), folder: folder, root: root, server: server, main: &Blobs{root: filepath.Join(a.Config.BackupDir, "blobs")}})
			w := a.lowSpace()
			return w[mainBackups], w[secondCopyBackups]
		}
		main, second := look()
		if disk == "usb" {
			if main != nil || second != nil {
				t.Fatalf("each has its own room: %+v, %+v", main, second)
			}
			continue
		}
		if main == nil || second == nil || !main.Shared || !second.Shared || main.Needed < 22*gb || main.Needed != second.Needed {
			t.Fatalf("20 GB to copy and 15 free: %+v, %+v", main, second)
		}

		// After a restart the backup folder is measured first, and alone it has enough room.
		began := now() - 1000
		if err := a.DB.Run(func(c *Conn) error { _, err := c.Exec("UPDATE low_space SET since = ?1", began); return err }); err != nil {
			t.Fatal(err)
		}
		a.space = diskSpace{}
		if main, _ := look(); main == nil || main.Since != began {
			t.Fatalf("the same warning goes on: %+v", main)
		}

		// Without a Second Copy only one is needed.
		a.Config.BackupCopyDir = ""
		_ = a.copyBackups(t.Context())
		if w := a.lowSpace(); w[mainBackups] != nil || w[secondCopyBackups] != nil {
			t.Fatalf("the Second Copy is off: %+v", w)
		}
	}
}

// The empty folder of an unplugged drive is on another disk, whose space says nothing.
func TestSecondCopySpaceNeedsTheDrive(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	free := map[string]int64{a.Config.BackupDir: 100 * gb, folder: 5}
	fakeDisks(t, free)
	hourlyCheck(a)
	if w := a.lowSpace(); w[secondCopyBackups] == nil || w[mainBackups] != nil {
		t.Fatalf("only the drive is full: %+v", w)
	}
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil {
		t.Fatalf("a warning isn't a failure: %+v", s.Failure)
	}
	if err := os.Remove(filepath.Join(folder, secondCopyMarker)); err != nil {
		t.Fatal(err)
	}
	hourlyCheck(a)
	if w := a.lowSpace()[secondCopyBackups]; w != nil {
		t.Fatalf("it isn't the drive: %+v", w)
	}
}
