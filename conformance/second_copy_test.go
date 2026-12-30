package conformance

// The Second Copy: the same backups in another folder an admin chose (/v1/admin/second-copy).
// A drive is a folder here. Unplugging it leaves an empty folder in its place, as a mount does.

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const secondCopyURL = "/v1/admin/second-copy"

// drive makes an empty folder outside the server's own folders.
func drive(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "drive")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (s *setSetup) chooseCopy(body M) any {
	s.t.Helper()
	r := s.json("PUT", secondCopyURL, s.adminPage, body)
	expect(s.t, r, 200, "save the Second Copy folder")
	return r.V
}

// copied waits until the Second Copy has the newest backup, and gives the backups then.
func (s *setSetup) copied() any {
	s.t.Helper()
	return s.backupsWhen("the Second Copy", func(v any) bool {
		at := get(v, "status", "second_copy", "last_good")
		return get(v, "second_copy", "running") == false && get(v, "status", "second_copy", "failure") == nil &&
			at != nil && at == get(v, "files", 0, "created")
	})
}

func (s *setSetup) copyFailing(words string) any {
	s.t.Helper()
	return s.backupsWhen("a Second Copy failure saying "+words, func(v any) bool {
		reason, _ := get(v, "status", "second_copy", "failure", "reason").(string)
		return get(v, "second_copy", "running") == false && strings.Contains(reason, words)
	})
}

func (s *setSetup) backUpNow() string {
	s.t.Helper()
	r := s.call("POST", backupsURL, s.adminPage, nil)
	expect(s.t, r, 200, "Back Up Now")
	return get(r.V, "backup", "name").(string)
}

func names(files any) []string {
	out := []string{}
	for _, f := range arr(files) {
		out = append(out, get(f, "name").(string))
	}
	slices.Sort(out)
	return out
}

// backupNames is the backups in a folder, as the restore command would find them.
func backupNames(t *testing.T, dir string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dir, "*.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, p := range found {
		out = append(out, filepath.Base(p))
	}
	slices.Sort(out)
	return out
}

func isEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("something was written to %s: %v", dir, entries)
	}
}

func move(t *testing.T, from, to string) {
	t.Helper()
	err := os.Rename(from, to)
	// Windows moves no folder in which a program has a file open, as an indexer does for a moment.
	for until := time.Now().Add(5 * time.Second); err != nil && time.Now().Before(until); err = os.Rename(from, to) {
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestSecondCopyHasTheSameBackups(t *testing.T) {
	s := setNew(t)
	dir := drive(t)
	v := s.firstBackup()
	eq(t, get(v, "second_copy", "folder"), "")
	eq(t, get(v, "second_copy", "source"), "default")
	_, hash := s.upload(s.pat, []byte("a picture"))
	s.backUpNow()

	v = s.chooseCopy(M{"folder": dir})
	eq(t, get(v, "second_copy", "folder"), dir)
	eq(t, get(v, "second_copy", "source"), "saved")
	eq(t, get(v, "second_copy", "updated_by"), "Admin")
	eq(t, get(v, "second_copy", "same_disk"), true, "the test's folders share a disk")
	v = s.copied()
	eq(t, len(arr(get(v, "files"))), 2)
	eq(t, backupNames(t, dir), names(get(v, "files")))
	if b, err := os.ReadFile(filepath.Join(dir, "blobs", hash[:2], hash)); err != nil || string(b) != "a picture" {
		t.Fatalf("the Second Copy's file: %q, %v", b, err)
	}

	// Each good backup is copied, and the same numbers are kept (five made by hand).
	s.restart()
	for range 6 {
		s.backUpNow()
		time.Sleep(300 * time.Millisecond) // a name is its second, and a pruned one is used again
	}
	v = s.copied()
	eq(t, len(arr(get(v, "files"))), 6)
	eq(t, backupNames(t, dir), names(get(v, "files")))
	left, _ := filepath.Glob(filepath.Join(dir, "*.partial"))
	eq(t, len(left), 0)

	// Turning it off leaves the files.
	before := backupNames(t, dir)
	v = s.chooseCopy(M{"folder": ""})
	eq(t, get(v, "second_copy", "folder"), "")
	eq(t, get(v, "status", "second_copy", "last_good"), nil)
	eq(t, get(v, "status", "second_copy", "failure"), nil)
	s.backUpNow()
	s.restart()
	s.firstBackup()
	eq(t, backupNames(t, dir), before)
	eq(t, s.kindTexts("settings"), []string{
		"Admin changed the Second Copy folder from " + dir + " to off",
		"Admin changed the Second Copy folder from off to " + dir,
	})
}

func TestUnpluggedDriveIsNeverWrittenTo(t *testing.T) {
	s := setNew(t)
	dir := drive(t)
	away := dir + "-away"
	s.firstBackup()
	s.chooseCopy(M{"folder": dir})
	s.copied()
	move(t, dir, away)
	if err := os.Mkdir(dir, 0o755); err != nil { // the empty folder a drive is mounted on
		t.Fatal(err)
	}

	missed := s.backUpNow()
	v := s.copyFailing("marker")
	eq(t, get(v, "status", "main", "failure"), nil, "the main backup still works")
	isEmpty(t, dir)
	s.restart()
	v = s.backupsWhen("another try", func(v any) bool { return num(get(v, "status", "second_copy", "failure", "tries")) >= 2 })
	eq(t, get(v, "status", "main", "failure"), nil)
	isEmpty(t, dir)

	// With no folder at all, none is made.
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	missedToo := s.backUpNow()
	s.copyFailing("There's no folder at " + dir)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the server made the folder: %v", err)
	}

	// The drive returns: the check when the server starts is the hourly one.
	move(t, away, dir)
	s.restart()
	v = s.copied()
	eq(t, backupNames(t, dir), names(get(v, "files")))
	for _, name := range []string{missed, missedToo} {
		if !slices.Contains(backupNames(t, dir), name) {
			t.Fatalf("%s wasn't caught up", name)
		}
	}
	acts := slices.DeleteFunc(s.kindTexts("backup"), func(s string) bool { return !strings.Contains(s, "Second Copy") })
	if len(acts) != 2 || !strings.HasPrefix(acts[0], "The Second Copy is working again: ") || !strings.HasPrefix(acts[1], "The Second Copy started failing: ") {
		t.Fatalf("Sync Activity: %q", acts)
	}
}

// A disk that only the Second Copy uses can fail without touching the main backup's status.
func TestSecondCopyFailureSaysWhy(t *testing.T) {
	s := setNew(t)
	dir := drive(t)
	s.firstBackup()
	s.chooseCopy(M{"folder": dir})
	s.copied()
	before := backupNames(t, dir)
	_, hash := s.upload(s.pat, []byte("a picture"))
	unblock := blockFolder(t, filepath.Join(dir, "blobs", hash[:2]))
	s.backUpNow()
	v := s.copyFailing(noAccess)
	eq(t, get(v, "status", "main", "failure"), nil)
	eq(t, backupNames(t, dir), before, "a copy that isn't complete isn't listed")
	unblock()
	s.restart()
	v = s.copied()
	eq(t, backupNames(t, dir), names(get(v, "files")))
}

func TestRestoreFromTheSecondCopy(t *testing.T) {
	s := setNew(t)
	dir := drive(t)
	s.firstBackup()
	_, hash := s.upload(s.pat, []byte("a picture"))
	space := s.personal(s.pat)
	eq(t, get(s.push(s.pat, song("op-1", "song-1", space, 0, "Amazing Grace")), "status"), "ok")
	s.chooseCopy(M{"folder": dir})
	name := s.backUpNow()
	s.copied()
	s.stop()
	if err := os.RemoveAll(s.dir); err != nil { // the first disk dies
		t.Fatal(err)
	}

	for _, started := range []bool{false, true} {
		n := &setSetup{T: &T{t: t, dir: t.TempDir()}, t: t}
		t.Cleanup(n.stop)
		if started { // the new server ran once before anyone thought of the restore
			n.start()
			n.stop()
		}
		n.cli("", "restore", filepath.Join(dir, name))
		n.start()
		pat := n.login("pat@x.org", "churchshow", "Broadcast")
		eq(t, get(n.changes(pat, space, 0).V, "changes", 0, "name"), "Amazing Grace")
		r := n.call("GET", "/v1/blobs/"+hash, pat, nil)
		expect(t, r, 200, "the file")
		eq(t, string(r.Bytes), "a picture")

		// It's the same server as far as the drive knows, so the Second Copy goes on.
		n.adminPage = n.login("admin@x.org", "suite-admin", "Admin page")
		n.firstBackup()
		made := n.backUpNow()
		n.copied()
		if !slices.Contains(backupNames(t, dir), made) || !slices.Contains(backupNames(t, dir), name) {
			t.Fatalf("want %s beside %s: %v", made, name, backupNames(t, dir))
		}
		n.stop()
	}
}

// A backup from before servers had an ID leaves this server's as it is.
func TestRestoringAnOldBackupKeepsTheServersID(t *testing.T) {
	s := setNew(t)
	dir := drive(t)
	s.firstBackup()
	s.chooseCopy(M{"folder": dir})
	name := s.backUpNow()
	s.copied()
	marker := func() string {
		b, err := os.ReadFile(filepath.Join(dir, "church-show-sync-second-copy.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := marker()
	old := filepath.Join(s.dir, "backups", name)
	o := &T{t: t, dir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(o.dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	stripped := filepath.Join(o.dir, "data", "sync.sqlite")
	if err := os.WriteFile(stripped, b, 0o644); err != nil {
		t.Fatal(err)
	}
	o.exec("DROP TABLE server_id")
	o.exec("DROP TABLE second_copy_marked")
	s.cli("", "restore", stripped)
	s.restart()
	s.adminPage = s.login("admin@x.org", "suite-admin", "Admin page")
	s.backUpNow()
	s.copied()
	eq(t, marker(), before)
}

func TestSecondCopyFolderIsChecked(t *testing.T) {
	s := setNew(t)
	s.firstBackup()
	s.upload(s.pat, []byte("a picture"))
	s.backUpNow() // so the backup folder has a file folder
	dir := drive(t)
	errorIs(t, s.json("PUT", secondCopyURL, s.adminPage, M{}), 400, "The request needs a folder.")
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	data, backups := filepath.Join(s.dir, "data"), filepath.Join(s.dir, "backups")
	const overlaps = "The Second Copy can't be in the server's data folder or backup folder, or hold either of them. Choose a folder somewhere else."
	cases := [][2]string{
		{"backups", "Type the folder's full path"},
		{filepath.Join(dir, "gone"), "There's no folder at "},
		{file, "isn't a folder"},
		{dir + "\n", "control characters"},
		{data, overlaps}, {backups, overlaps}, {s.dir, overlaps},
		{filepath.Join(data, "blobs"), overlaps}, {filepath.Join(backups, "blobs"), overlaps},
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link")
		if err := os.Symlink(filepath.Join(data, "blobs"), link); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, [2]string{link, overlaps})
	}
	for _, c := range cases {
		r := s.json("PUT", secondCopyURL, s.adminPage, M{"folder": c[0], "confirm": true})
		expect(t, r, 400, c[0])
		if msg := get(r.V, "error").(string); !strings.Contains(msg, c[1]) {
			t.Fatalf("%s: want %q: %q", c[0], c[1], msg)
		}
	}
	eq(t, get(s.backups(), "second_copy", "folder"), "", "nothing was saved")

	blockFolder(t, dir)
	r := s.json("PUT", secondCopyURL, s.adminPage, M{"folder": dir})
	expect(t, r, 400, "a folder that can't be written to")
	if msg := get(r.V, "error").(string); !strings.Contains(msg, noAccess) {
		t.Fatalf("the reason isn't there: %q", msg)
	}
}

func TestSecondCopyRefusesOtherApps(t *testing.T) {
	s := setNew(t)
	errorIs(t, s.json("PUT", secondCopyURL, "", M{}), 401, "Sign in first.")
	errorIs(t, s.json("PUT", secondCopyURL, s.login("pat@x.org", "suite-admin", "Admin page"), M{}), 403, "Only the server's admin can do that.")
	errorIs(t, s.json("PUT", secondCopyURL, s.admin, M{}), 403, "This app can't use that address. Use the server's admin page.")
}

// Taking over a folder that isn't this server's, or that has lost its marker, needs a yes.
func TestSecondCopyAsksBeforeTakingAFolder(t *testing.T) {
	dir := drive(t)
	one, two := setNew(t), setNew(t)
	one.firstBackup()
	two.firstBackup()
	one.chooseCopy(M{"folder": dir})
	one.copied()

	r := two.json("PUT", secondCopyURL, two.adminPage, M{"folder": dir})
	expect(t, r, 409, "another server's folder")
	eq(t, get(two.backups(), "second_copy", "folder"), "")
	two.chooseCopy(M{"folder": dir, "confirm": true})
	two.copied()
	one.backUpNow()
	one.copyFailing("another sync server")

	marker := filepath.Join(dir, "church-show-sync-second-copy.json")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	expect(t, two.json("PUT", secondCopyURL, two.adminPage, M{"folder": dir}), 409, "a folder without its marker")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the marker was written without a yes: %v", err)
	}
	two.chooseCopy(M{"folder": dir, "confirm": true})
	two.backUpNow()
	two.copied()
}

// SYNC_BACKUP_COPY_DIR has nobody to ask. A folder on the live data's own disk may be the empty
// folder of a drive that isn't there, so it waits for an admin.
func TestSecondCopyFolderFromTheSetupFile(t *testing.T) {
	dir := drive(t)
	s := setNew(t, "SYNC_BACKUP_COPY_DIR="+dir)
	s.firstBackup()
	v := s.copyFailing("same disk")
	eq(t, get(v, "second_copy", "folder"), dir)
	eq(t, get(v, "second_copy", "source"), "env")
	eq(t, get(v, "second_copy", "setup"), dir)
	isEmpty(t, dir)

	s.chooseCopy(M{"folder": dir})
	s.copied()
	v = s.chooseCopy(M{"clear": true})
	eq(t, get(v, "second_copy", "source"), "env")
	s.backUpNow()
	s.copied()

	// The page's value wins, also when it's off.
	before := backupNames(t, dir)
	v = s.chooseCopy(M{"folder": ""})
	eq(t, get(v, "second_copy", "folder"), "")
	eq(t, get(v, "second_copy", "source"), "saved")
	s.backUpNow()
	s.restart()
	s.firstBackup()
	eq(t, backupNames(t, dir), before)
}

// `suite-sync backup` makes the Second Copy too, and says when it can't.
func TestBackupCommandMakesTheSecondCopy(t *testing.T) {
	s := setNew(t)
	dir := drive(t)
	s.firstBackup()
	s.chooseCopy(M{"folder": dir})
	s.copied()
	s.stop()
	s.cli("", "backup")
	eq(t, len(backupNames(t, dir)), 2)
	move(t, dir, dir+"-away")
	if out := s.cli("", "backup"); !strings.Contains(out, "Saved ") || !strings.Contains(out, "The Second Copy failed: There's no folder at "+dir) {
		t.Fatalf("the command said: %s", out)
	}
}

// strippedBackup is a copy of a backup with the changes that q makes.
func strippedBackup(t *testing.T, backup string, q ...string) string {
	t.Helper()
	o := &T{t: t, dir: t.TempDir()}
	b, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(o.dir, "data", "sync.sqlite")
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, q := range q {
		o.exec(q)
	}
	return path
}

// A backup from before 0.24 knows nothing of the Second Copy and email, so they stay as they are.
// A backup that knows them has its own settings, also when they were off.
func TestRestoreKeepsSettingsTheBackupDoesntKnow(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	s.firstBackup()
	allOff := filepath.Join(s.dir, "backups", s.backUpNow())
	dir := drive(t)
	s.chooseCopy(M{"folder": dir})
	s.saveEmail(box.settings(nil))
	s.copied()
	old := strippedBackup(t, allOff, "DROP TABLE server_id", "DROP TABLE second_copy_marked", "DROP TABLE second_copy", "DROP TABLE mail_settings", "DROP TABLE backup_status")
	restore := func(backup string) any {
		t.Helper()
		s.cli("", "restore", backup)
		s.restart()
		s.adminPage = s.login("admin@x.org", "suite-admin", "Admin page")
		return s.backups()
	}
	v := restore(old)
	eq(t, get(v, "second_copy", "folder"), dir)
	eq(t, get(v, "second_copy", "source"), "saved")
	eq(t, get(v, "second_copy", "updated_by"), "Admin")
	s.backUpNow()
	s.copied()
	expect(t, s.testEmail(), 200, "test email")
	box.waitFor(1)

	v = restore(allOff)
	eq(t, get(v, "second_copy", "folder"), "")
	eq(t, get(s.call("GET", emailURL, s.adminPage, nil).V, "host"), "")
}
