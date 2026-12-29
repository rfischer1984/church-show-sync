package conformance

// Lost Files, and the weekly check of every backed-up file.

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func (s *setSetup) liveFile(hash string) string {
	return filepath.Join(s.dir, "data", "blobs", hash[:2], hash)
}

func (s *setSetup) write(path, text string) {
	s.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *setSetup) remove(path string) {
	s.t.Helper()
	if err := os.Remove(path); err != nil {
		s.t.Fatal(err)
	}
}

func (s *setSetup) holds(path, text string) {
	s.t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != text {
		s.t.Fatalf("%s holds %q, %v; want %q", path, b, err, text)
	}
}

func (s *setSetup) backUp() any {
	s.t.Helper()
	r := s.call("POST", backupsURL, s.adminPage, nil)
	expect(s.t, r, 200, "Back Up Now")
	return get(r.V, "backups")
}

func checked(v any) bool {
	return get(v, "status", "main", "last_check") != nil && get(v, "checking") == false
}

// backedUp uploads files and backs them up, after the first check is over.
func (s *setSetup) backedUp(files ...string) (hashes []string) {
	s.t.Helper()
	s.backupsWhen("the first check", checked)
	for _, f := range files {
		code, hash := s.upload(s.pat, []byte(f))
		eq(s.t, code, 201)
		hashes = append(hashes, hash)
	}
	s.backUp()
	return hashes
}

// updated starts the server as if an older version, which kept no backup status, had run until
// now, after change was done to the files.
func (s *setSetup) updated(change func()) {
	s.t.Helper()
	s.stop()
	s.exec("DELETE FROM backup_status")
	change()
	s.start()
}

func (s *setSetup) status(v any, field string) any { return get(v, "status", "main", field) }

func TestLostFileIsListedAndBackupsGoOn(t *testing.T) {
	s := setNew(t)
	s.backupsWhen("the first check", checked)
	_, hash := s.upload(s.pat, []byte("a picture"))
	eq(t, get(s.push(s.pat, shFolder("op-folder-1", "folder-1", s.personal(s.pat), 0, "Private name", hash)), "status"), "ok")
	lost := func(damaged bool) any {
		return []any{M{"hash": hash, "size": 9, "name": "", "where": "Media folder in Pat Lee's library", "damaged": damaged, "searching": false}}
	}
	for _, c := range []struct{ what, live string }{{"a wrong size", "a pic"}, {"other contents", "a pictuRe"}} {
		s.write(s.liveFile(hash), c.live)
		v := s.backUp()
		eq(t, s.status(v, "lost"), lost(true), c.what)
		eq(t, s.status(v, "failure"), nil)
		s.holds(s.liveFile(hash), c.live)
		if _, err := os.Stat(s.backupFile(hash)); err == nil {
			t.Fatalf("a damaged file (%s) was backed up as if it were good", c.what)
		}
	}
	s.remove(s.liveFile(hash))
	v := s.backUp()
	eq(t, s.status(v, "lost"), lost(false), "gone")
	eq(t, get(v, "files", 0, "check"), "good", "only a Lost File may be missing from a backup")

	// The warning lasts, and ends when the file is uploaded again and backed up.
	s.restart()
	eq(t, s.status(s.backups(), "lost"), lost(false))
	s.upload(s.pat, []byte("a picture"))
	eq(t, s.status(s.backUp(), "lost"), []any{})
	s.holds(s.backupFile(hash), "a picture")
}

func TestFileOnlyInTheBackupIsListed(t *testing.T) {
	s := setNew(t)
	hash := s.backedUp("a picture")[0]
	s.remove(s.liveFile(hash))
	v := s.backUp()
	eq(t, s.status(v, "lost"), []any{})
	eq(t, s.status(v, "backup_only"), []any{M{"hash": hash, "size": 9, "name": "", "where": "Not in use now. Uploaded by Pat Lee", "damaged": false, "searching": false}})
	s.write(s.liveFile(hash), "a picture")
	eq(t, s.status(s.backUp(), "backup_only"), []any{})
}

func TestLostFileInAShowOrReleaseIsNamed(t *testing.T) {
	ts := tsNew(t)
	admin := ts.user("Admin", true)
	s := &setSetup{T: ts.T, t: t, adminPage: ts.sandboxLogin("admin@sandbox.test", "suite-admin")}
	team := ts.team(admin, "Worship")
	ts.member(team, admin, admin, true)
	hash := ts.put(admin, []byte("a video"))
	body := tsBody([]any{tsMedia(hash, "asset")})
	body["files"].(M)[hash] = M{"name": "intro.mp4"}
	tsSet(body, "Sunday Morning", "list", "name")
	ts.create(team, admin, tsID(), tsID(), body)
	eq(t, s.publish(s.adminPage, "1.2.3", []byte("a build")), 201)
	s.remove(s.liveFile(hash))
	s.remove(s.liveFile(hexSha([]byte("a build"))))
	s.firstBackup()
	names := map[any]any{}
	for _, f := range arr(s.status(s.backUp(), "lost")) {
		names[get(f, "name")] = get(f, "where")
	}
	if len(names) != 2 || names["intro.mp4"] != "Sunday Morning (Worship)" || names["build.dmg"] != "Church Show 1.2.3 (release)" {
		t.Fatalf("lost files: %v", names)
	}
}

func TestWeeklyCheckRepairsFromGoodLiveFilesOnly(t *testing.T) {
	s := setNew(t)
	files := s.backedUp("backup damaged", "live damaged!!", "both damaged!!", "not backed up!")
	bad, live, both, missing := files[0], files[1], files[2], files[3]
	s.updated(func() {
		s.write(s.backupFile(bad), "backup dAmaged")
		s.write(s.liveFile(live), "live damaged")
		s.write(s.liveFile(both), "both dAmaged!!")
		s.write(s.backupFile(both), "both daMaged!!")
		s.remove(s.backupFile(missing))
	})
	v := s.backupsWhen("the check", checked)
	s.holds(s.backupFile(bad), "backup damaged")
	s.holds(s.backupFile(live), "live damaged!!")
	s.holds(s.backupFile(missing), "not backed up!")
	s.holds(s.liveFile(live), "live damaged")
	s.holds(s.liveFile(both), "both dAmaged!!")
	verify := func(v any) {
		t.Helper()
		eq(t, s.status(v, "failure"), nil)
		eq(t, len(arr(s.status(v, "lost"))), 1)
		eq(t, get(v, "status", "main", "lost", 0, "hash"), both)
		eq(t, len(arr(s.status(v, "backup_only"))), 1)
		eq(t, get(v, "status", "main", "backup_only", 0, "hash"), live)
		for _, f := range arr(get(v, "files")) {
			eq(t, get(f, "check"), "good")
		}
	}
	verify(v)
	verify(s.backUp()) // the sizes look right, but the warning lasts

	// A good live file again: the next backup takes it, though the damaged one's size is right.
	s.write(s.liveFile(both), "both damaged!!")
	eq(t, s.status(s.backUp(), "lost"), []any{})
	s.holds(s.backupFile(both), "both damaged!!")
}

func TestDamagedBackupIsMarked(t *testing.T) {
	s := setNew(t)
	s.backedUp("a picture")
	name := get(s.backups(), "files", 0, "name").(string)
	s.updated(func() { s.write(filepath.Join(s.dir, "backups", name), "not a database any more") })
	v := s.backupsWhen("the check", checked)
	for _, f := range arr(get(v, "files")) {
		want := "good"
		if get(f, "name") == name {
			want = "damaged"
		}
		eq(t, get(f, "check"), want, get(f, "name"))
	}
}

func TestDamagedBackupFileThatCantBeReplacedIsAFailure(t *testing.T) {
	s := setNew(t)
	hash := s.backedUp("a picture")[0]
	var unblock func()
	s.updated(func() {
		s.write(s.backupFile(hash), "a pictuRe")
		unblock = blockFolder(t, filepath.Dir(s.backupFile(hash)))
	})
	v := s.backupsWhen("the check", checked)
	eq(t, get(v, "status", "main", "failure", "tries"), 1)
	eq(t, get(v, "files", 0, "check"), "not_checked")
	expect(t, s.call("POST", backupsURL, s.adminPage, nil), 500, "the file is still damaged")
	unblock()
	eq(t, s.status(s.backUp(), "failure"), nil)
	s.holds(s.backupFile(hash), "a picture")
}

// The check here never ends by itself: it rereads a file of 1 TB, which takes no room on disk.
func TestSyncingAndBackupsGoOnDuringTheCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a file system that keeps empty parts of a file out of the disk")
	}
	s := setNew(t)
	s.backedUp("a picture")
	huge := s.backupFile("00" + hexSha([]byte("huge"))[2:])
	s.updated(func() {
		s.write(huge, "")
		if err := os.Truncate(huge, 1<<40); err != nil {
			t.Skip("this disk can't hold a file with empty parts: ", err)
		}
	})
	running := func() any {
		t.Helper()
		v := s.backupsWhen("the check's start", func(v any) bool { return get(v, "checking") == true })
		eq(t, s.status(v, "last_check"), nil)
		return v
	}
	eq(t, get(running(), "files", 0, "check"), "not_checked")
	began := time.Now()
	code, _ := s.upload(s.pat, []byte("another picture"))
	eq(t, code, 201)
	eq(t, get(s.push(s.pat, song("op-song-1", "song-1", s.personal(s.pat), 0, "Amazing Grace")), "status"), "ok")
	eq(t, get(s.backUp(), "files", 0, "check"), "good")
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("syncing and backing up waited %s for the check", took)
	}
	running()

	// Stopping doesn't wait for it, and it starts again.
	began = time.Now()
	s.stop()
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("stopping waited %s for the check", took)
	}
	s.start()
	running()
	s.stop()
	s.remove(huge)
	s.start()
	for _, f := range arr(get(s.backupsWhen("the check", checked), "files")) {
		eq(t, get(f, "check"), "good")
	}
}
