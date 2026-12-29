package conformance

// The Second Copy with Lost Files, and its own weekly check.

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func driveFile(dir, hash string) string { return filepath.Join(dir, "blobs", hash[:2], hash) }

// onDrive uploads files and backs them up to a new Second Copy, after both first checks.
func (s *setSetup) onDrive(files ...string) (dir string, hashes []string) {
	s.t.Helper()
	dir = drive(s.t)
	hashes = s.backedUp(files...)
	s.chooseCopy(M{"folder": dir})
	s.driveChecked()
	return dir, hashes
}

func (s *setSetup) driveChecked() any {
	s.t.Helper()
	return s.backupsWhen("the Second Copy's check", func(v any) bool {
		return get(v, "status", "second_copy", "last_check") != nil && get(v, "second_copy", "checking") == false &&
			get(v, "second_copy", "running") == false && checked(v)
	})
}

// lostFor waits until the Second Copy was looked in, and gives the hashes of the Lost Files.
func (s *setSetup) lostFor() []any {
	s.t.Helper()
	v := s.backupsWhen("the search in the Second Copy", func(v any) bool {
		for _, f := range arr(get(v, "status", "main", "lost")) {
			if get(f, "searching") == true {
				return false
			}
		}
		return get(v, "second_copy", "running") == false
	})
	out := []any{}
	for _, f := range arr(get(v, "status", "main", "lost")) {
		out = append(out, get(f, "hash"))
	}
	return out
}

func TestSecondCopyGoesOnWithoutLostFiles(t *testing.T) {
	s := setNew(t)
	dir, _ := s.onDrive("a picture")
	_, gone := s.upload(s.pat, []byte("gone"))
	_, bad := s.upload(s.pat, []byte("damaged"))
	_, fine := s.upload(s.pat, []byte("fine"))
	s.remove(s.liveFile(gone))
	s.write(s.liveFile(bad), "dAmaged")
	v := s.backUp()
	eq(t, len(arr(s.status(v, "lost"))), 2)
	v = s.copied()
	eq(t, len(s.lostFor()), 2)
	eq(t, backupNames(t, dir), names(get(v, "files")))
	s.holds(driveFile(dir, fine), "fine")
	for _, hash := range []string{gone, bad} {
		if _, err := os.Stat(driveFile(dir, hash)); err == nil {
			t.Fatal("a lost file was copied")
		}
	}
	s.restart() // another hourly check
	eq(t, get(s.copied(), "status", "second_copy", "failure"), nil)
}

func TestFileIsLostOnlyWhenTheSecondCopyLacksItToo(t *testing.T) {
	s := setNew(t)
	dir, files := s.onDrive("a picture", "a video", "a sound")
	picture, video, sound := files[0], files[1], files[2]
	for _, f := range []string{picture, video, sound} {
		s.remove(s.liveFile(f))
		s.remove(s.backupFile(f))
	}
	s.write(driveFile(dir, video), "a vidEo")
	s.remove(driveFile(dir, sound))
	s.backUp()
	lost := s.lostFor()
	eq(t, len(lost), 2)
	for _, f := range lost {
		if f == picture {
			t.Fatal("the Second Copy has a good copy, so it isn't lost")
		}
	}
	v := s.backups()
	eq(t, len(arr(s.status(v, "backup_only"))), 1)
	eq(t, get(v, "status", "main", "backup_only", 0, "hash"), picture)
	eq(t, s.status(v, "failure"), nil)
	s.holds(s.backupFile(picture), "a picture")
	if _, err := os.Stat(s.backupFile(video)); err == nil {
		t.Fatal("a damaged file was taken from the Second Copy")
	}

	// An unplugged drive can't be looked in, so the file counts as lost, until it's back.
	s.remove(s.backupFile(picture))
	move(t, dir, dir+"-away")
	s.backUp()
	eq(t, len(s.lostFor()), 3)
	move(t, dir+"-away", dir)
	s.restart()
	eq(t, len(arr(s.status(s.copied(), "lost"))), 2)
	s.holds(s.backupFile(picture), "a picture")
}

func TestWeeklyCheckRepairsTheSecondCopy(t *testing.T) {
	s := setNew(t)
	dir, files := s.onDrive("from the backup", "from live data", "not anywhere!!")
	name := get(s.backups(), "files", 0, "name").(string)
	s.updated(func() {
		s.write(driveFile(dir, files[0]), "from the bAckup")
		s.remove(s.liveFile(files[0]))
		s.write(driveFile(dir, files[1]), "from live dAta")
		s.write(s.backupFile(files[1]), "from live daTa")
		s.write(driveFile(dir, files[2]), "not Anywhere!!")
		s.write(s.backupFile(files[2]), "not aNywhere!!")
		s.write(s.liveFile(files[2]), "not anYwhere!!")
		s.write(filepath.Join(dir, name), "not a database any more")
	})
	v := s.driveChecked()
	eq(t, get(v, "status", "second_copy", "failure"), nil)
	s.holds(driveFile(dir, files[0]), "from the backup")
	s.holds(driveFile(dir, files[1]), "from live data")
	s.holds(driveFile(dir, files[2]), "not Anywhere!!")
	eq(t, get(v, "status", "second_copy", "damaged"), []any{files[2]})
	eq(t, get(v, "status", "second_copy", "checked", name), "good")
	want, err := os.ReadFile(filepath.Join(s.dir, "backups", name))
	if err != nil {
		t.Fatal(err)
	}
	s.holds(filepath.Join(dir, name), string(want))
	eq(t, s.lostFor(), []any{files[2]})

	// A good copy again anywhere reaches both folders with the next backup.
	s.write(s.liveFile(files[2]), "not anywhere!!")
	time.Sleep(1100 * time.Millisecond) // a new second, so the Second Copy's time changes
	s.backUp()
	v = s.copied()
	s.holds(driveFile(dir, files[2]), "not anywhere!!")
	eq(t, get(v, "status", "second_copy", "damaged"), []any{})
}

// The drive's check here never ends by itself (TestSyncingAndBackupsGoOnDuringTheCheck).
func TestSlowDriveHoldsNothingUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a file system that keeps empty parts of a file out of the disk")
	}
	s := setNew(t)
	dir, files := s.onDrive("a picture")
	huge := driveFile(dir, "00"+hexSha([]byte("huge"))[2:])
	s.updated(func() {
		s.write(huge, "")
		if err := os.Truncate(huge, 1<<40); err != nil {
			t.Skip("this disk can't hold a file with empty parts: ", err)
		}
	})
	s.backupsWhen("the main check beside the drive's", func(v any) bool {
		return checked(v) && get(v, "second_copy", "checking") == true
	})
	s.remove(s.liveFile(files[0]))
	s.remove(s.backupFile(files[0]))
	began := time.Now()
	v := s.backUp()
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("the backup waited %s for the drive", took)
	}
	eq(t, get(v, "status", "main", "failure"), nil)
	eq(t, get(v, "status", "main", "lost", 0, "searching"), true, "nobody knows yet whether it's lost")

	// Turning the Second Copy off ends its check, and then there's nowhere left to look.
	s.chooseCopy(M{"folder": ""})
	eq(t, s.lostFor(), []any{files[0]})
	eq(t, get(s.backups(), "second_copy", "checking"), false)
}
