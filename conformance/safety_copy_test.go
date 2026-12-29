package conformance

// The Safety Copy: before a different version first uses the database, the server copies it. A
// test makes the version differ by editing the record of who used the database last.

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// as024 makes the database one that 0.24.0a used last: it kept no record of its version.
func (s *T) as024() { s.exec("DROP TABLE last_version") }

func (s *T) lastUsedBy(version string) { s.exec("UPDATE last_version SET version = ?1", version) }

func (s *T) safetyFolder() string { return filepath.Join(s.dir, "data", "safety-copies") }

// safetyFiles is every file in the Safety Copies folder, by name.
func (s *T) safetyFiles() []string {
	s.t.Helper()
	entries, err := os.ReadDir(s.safetyFolder())
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// fails runs a command that must fail, and gives what it wrote.
func (s *T) fails(args ...string) string {
	s.t.Helper()
	cmd := exec.Command(serverBin, args...)
	cmd.Env = s.env()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	late := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	if !late.Stop() || err == nil {
		s.t.Fatalf("suite-sync %s should have failed:\n%s", strings.Join(args, " "), out.String())
	}
	return out.String()
}

// crash ends the server without letting it tidy up, so its newest saves are only in the WAL file.
func (s *T) crash() {
	s.t.Helper()
	_ = s.cmd.Process.Kill()
	_ = s.cmd.Wait()
	s.cmd = nil
	if info, err := os.Stat(filepath.Join(s.dir, "data", "sync.sqlite-wal")); err != nil || info.Size() == 0 {
		s.t.Fatalf("the crash left no unfinished WAL file: %v", err)
	}
}

// databaseFiles is the bytes of the database and its WAL file.
func (s *T) databaseFiles() [2]string {
	s.t.Helper()
	var out [2]string
	for i, name := range []string{"sync.sqlite", "sync.sqlite-wal"} {
		b, err := os.ReadFile(filepath.Join(s.dir, "data", name))
		if err != nil && !os.IsNotExist(err) {
			s.t.Fatal(err)
		}
		out[i] = string(b)
	}
	return out
}

// inCopy reads one value from a Safety Copy.
func (s *T) inCopy(name, q string) (v string) {
	s.t.Helper()
	d, err := sql.Open("sqlite", "file:"+filepath.Join(s.safetyFolder(), name)+"?mode=ro&immutable=1")
	if err != nil {
		s.t.Fatal(err)
	}
	defer d.Close()
	if err := d.QueryRow(q).Scan(&v); err != nil {
		s.t.Fatal(err)
	}
	return v
}

func TestSafetyCopyBeforeADifferentVersion(t *testing.T) {
	s := setNew(t)
	s.restart()
	eq(t, len(s.safetyFiles()), 0, "a new server and a plain restart make no copy")
	eq(t, get(s.backups(), "safety_copies"), []any{})

	s.stop()
	s.as024()
	s.start()
	names := s.safetyFiles()
	eq(t, len(names), 1)
	if !strings.HasSuffix(names[0], "-unknown-to-"+s.version()+".sqlite") {
		t.Fatalf("the name doesn't hold both versions: %s", names[0])
	}
	eq(t, s.inCopy(names[0], "SELECT COUNT(*) FROM sqlite_master WHERE name = 'last_version'"), "0", "the copy is from before any change")
	eq(t, s.inCopy(names[0], "SELECT COUNT(*) FROM users"), "2")

	v := s.firstBackup()
	copies := arr(get(v, "safety_copies"))
	eq(t, len(copies), 1)
	eq(t, get(copies[0], "path"), filepath.Join(s.safetyFolder(), names[0]))
	eq(t, get(copies[0], "from"), "unknown")
	eq(t, get(copies[0], "to"), s.version())
	if made := num(get(copies[0], "created")); time.Since(time.Unix(made, 0)).Abs() > time.Minute || num(get(copies[0], "size")) <= 0 {
		t.Fatalf("the copy's time or size: %v", copies[0])
	}
	for _, f := range arr(get(v, "files")) {
		if strings.Contains(get(f, "name").(string), "safety") {
			t.Fatalf("a Safety Copy is listed as a Backup: %v", f)
		}
	}

	s.restart()
	eq(t, s.safetyFiles(), names, "the version is recorded now")
}

func (s *T) version() string {
	return get(s.call("GET", "/health", "", nil).V, "version").(string)
}

func TestSafetyCopyHoldsWhatACrashLeftUnfinished(t *testing.T) {
	s := setNew(t)
	s.as024()
	s.userAs("last@x.org", false)
	s.as024()
	s.crash()
	eq(t, len(s.safetyFiles()), 1, "the command above made its own")
	s.start()
	names := s.safetyFiles()
	eq(t, len(names), 2)
	eq(t, s.inCopy(names[1], "SELECT COUNT(*) FROM users WHERE email = 'last@x.org'"), "1")
}

func TestNoSafetyCopyNoStart(t *testing.T) {
	s := setNew(t)
	s.as024()
	s.crash()
	unblock := blockFolder(t, s.safetyFolder())
	before := s.databaseFiles()
	for _, args := range [][]string{{"serve"}, {"user", "list"}, {"backup"}} {
		out := s.fails(args...)
		for _, words := range []string{"couldn't make a Safety Copy", "permission denied", s.safetyFolder(), "start it again"} {
			if !strings.Contains(out, words) {
				t.Fatalf("%v doesn't say %q: %s", args, words, out)
			}
		}
		if s.databaseFiles() != before {
			t.Fatalf("%v changed the database", args)
		}
	}
	unblock()
	eq(t, len(s.safetyFiles()), 0)
	s.start()
	eq(t, len(s.safetyFiles()), 1)
	eq(t, s.call("GET", "/v1/me", s.pat, nil).Code, 200)
}

func TestFailedStartsLeaveSafetyCopiesAlone(t *testing.T) {
	s := setNew(t)
	for _, v := range []string{"0.22.0a", "0.23.0a"} {
		s.stop()
		s.lastUsedBy(v)
		s.start()
	}
	good := s.safetyFiles()
	eq(t, len(good), 2)

	// The start fails after the copy, part-way through its changes.
	s.stop()
	s.as024()
	s.exec("ALTER TABLE server_id RENAME TO server_id_kept")
	s.exec("CREATE TABLE server_id(id INTEGER PRIMARY KEY)")
	var after []string
	for try := range 10 {
		s.fails("serve")
		names := s.safetyFiles()
		if try == 0 {
			after = names
			eq(t, len(names), 3)
		}
		eq(t, names, after, "every try uses the first one's copy")
	}
	eq(t, after[:2], good)

	s.exec("DROP TABLE server_id")
	s.exec("ALTER TABLE server_id_kept RENAME TO server_id")
	s.start()
	eq(t, s.safetyFiles(), after[1:], "the newest two are kept after a start that worked")
}

func TestSafetyCopyIsMadeAgainWhenTheDatabaseWasUsed(t *testing.T) {
	s := setNew(t)
	s.stop()
	s.as024()
	s.start()
	eq(t, len(s.safetyFiles()), 1)
	// Back to 0.24.0a, some use there, and forward again.
	s.userAs("new@x.org", false)
	s.stop()
	s.as024()
	s.start()
	names := s.safetyFiles()
	eq(t, len(names), 2)
	eq(t, s.inCopy(names[1], "SELECT COUNT(*) FROM users"), "3")

	// A damaged copy isn't used again.
	s.stop()
	s.as024()
	if err := os.WriteFile(filepath.Join(s.safetyFolder(), names[1]), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.start()
	names = s.safetyFiles()
	eq(t, len(names), 2)
	eq(t, s.inCopy(names[1], "SELECT COUNT(*) FROM users"), "3")
}

func TestGoingBackAndRestoringASafetyCopy(t *testing.T) {
	s := setNew(t)
	code, hash := s.upload(s.pat, []byte("a picture"))
	eq(t, code, 201)
	s.stop()
	s.as024()
	s.start()
	forward := s.safetyFiles()[0]
	s.userAs("later@x.org", false)
	epoch := s.epoch(s.pat)

	// The database was last used by a newer version, and this older one restores the copy.
	s.stop()
	s.lastUsedBy("9.0.0a")
	s.exec("CREATE TABLE from_the_future(id INTEGER)")
	out := s.cli("", "restore", filepath.Join(s.safetyFolder(), forward))
	if strings.Contains(out, "couldn't be restored") || !strings.Contains(out, "next starts") {
		t.Fatalf("restore said: %s", out)
	}
	s.start()
	if s.epoch(s.pat) == epoch {
		t.Fatal("computers aren't told to download everything again")
	}
	users := s.cli("", "user", "list")
	if strings.Contains(users, "later@x.org") || !strings.Contains(users, "pat@x.org") {
		t.Fatalf("accounts after the restore: %s", users)
	}
	r := s.call("GET", "/v1/blobs/"+hash, s.pat, nil)
	eq(t, string(r.Bytes), "a picture")

	// Going back without a restore works too, and is a change of version like any other.
	s.stop()
	s.lastUsedBy("9.0.0a")
	s.start()
	names := s.safetyFiles()
	if !strings.HasSuffix(names[len(names)-1], "-9.0.0a-to-"+s.version()+".sqlite") {
		t.Fatalf("no copy of the newer version's database: %v", names)
	}
}

func TestSafetyCopyWithSeveralAtOnce(t *testing.T) {
	s := setNew(t)
	for range 5 {
		s.as024()
		had := len(s.safetyFiles())
		var wg sync.WaitGroup
		outs := make([]string, 6)
		for i := range outs {
			wg.Go(func() {
				cmd := exec.Command(serverBin, "user", "list")
				cmd.Env = s.env()
				out, err := cmd.CombinedOutput()
				if err != nil || !strings.Contains(string(out), "pat@x.org") {
					outs[i] = fmt.Sprintf("%s (%v)\n", out, err)
				}
			})
		}
		wg.Wait()
		eq(t, strings.Join(outs, ""), "")
		names := s.safetyFiles()
		if len(names) == 0 || len(names) < had {
			t.Fatalf("copies: %v", names)
		}
		for _, name := range names {
			if strings.HasSuffix(name, ".partial") {
				t.Fatalf("an unfinished copy is left: %v", names)
			}
			eq(t, s.inCopy(name, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'last_version'"), "0", "from before any change")
		}
	}
}
