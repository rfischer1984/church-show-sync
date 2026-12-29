package server

// The Safety Copy on a full disk, after a crash part-way, and after a crash in the middle of a save.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// updatedApp is a closed server's settings, with a database another version used last.
func updatedApp(t *testing.T) *Config {
	t.Helper()
	a := testApp(t)
	if err := a.DB.Run(func(c *Conn) error { return c.ExecBatch("DROP TABLE last_version") }); err != nil {
		t.Fatal(err)
	}
	if err := a.DB.Close(); err != nil {
		t.Fatal(err)
	}
	return a.Config
}

func open(t *testing.T, c *Config) error {
	t.Helper()
	a, err := OpenApp(c)
	if err == nil {
		a.DB.Close()
	}
	return err
}

func TestNoRoomForASafetyCopyLeavesTheDatabaseAlone(t *testing.T) {
	c := updatedApp(t)
	free := map[string]int64{safetyFolder(c.DBPath()): 1000}
	fakeDisks(t, free)
	before, err := os.ReadFile(c.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := open(t, c); err == nil || !strings.Contains(err.Error(), "the disk is too full") {
		t.Fatalf("with a full disk: %v", err)
	}
	if after, err := os.ReadFile(c.DBPath()); err != nil || string(after) != string(before) {
		t.Fatalf("the database changed (%v)", err)
	}
	if left, _ := os.ReadDir(safetyFolder(c.DBPath())); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	free[safetyFolder(c.DBPath())] = gb
	if err := open(t, c); err != nil {
		t.Fatal(err)
	}
	if n := len(safetyCopies(c.DBPath())); n != 1 {
		t.Fatalf("%d copies once there's room", n)
	}
}

// A server killed while it copies leaves half a copy each time. They mustn't fill the disk.
func TestUnfinishedSafetyCopiesAreRemoved(t *testing.T) {
	c := updatedApp(t)
	dir := safetyFolder(c.DBPath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old, oldJournal, recent := filepath.Join(dir, "safety-1.partial"), filepath.Join(dir, "safety-1.partial-journal"), filepath.Join(dir, "safety-2.partial")
	for _, p := range []string{old, oldJournal, recent} {
		if err := os.WriteFile(p, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ago := time.Now().Add(-2 * time.Minute)
	for _, p := range []string{old, oldJournal} {
		if err := os.Chtimes(p, ago, ago); err != nil {
			t.Fatal(err)
		}
	}
	a, err := OpenApp(c)
	if err != nil {
		t.Fatal(err)
	}
	defer a.DB.Close()
	if exists(old) || exists(oldJournal) || !exists(recent) {
		t.Fatalf("old ones there: %v %v, one that may still be being made there: %v", exists(old), exists(oldJournal), exists(recent))
	}
	PruneSafetyCopies(a)
	if exists(recent) {
		t.Fatal("a half copy is still there after the server started")
	}
}

func TestDamagedDatabaseIsCalledDamaged(t *testing.T) {
	c := updatedApp(t)
	b, err := os.ReadFile(c.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	for i := 3 * 4096; i < len(b); i++ {
		b[i] = 0xAB
	}
	if err := os.WriteFile(c.DBPath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	err = open(t, c)
	if err == nil || !strings.Contains(err.Error(), "the database is damaged") || !strings.Contains(err.Error(), "restore") || strings.Contains(err.Error(), "has room") {
		t.Fatalf("with a damaged database: %v", err)
	}
}

// A computer whose clock was once ahead has copies from the future.
func TestNewSafetyCopyIsKeptWhenTheClockWasAhead(t *testing.T) {
	c := updatedApp(t)
	dir := safetyFolder(c.DBPath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, day := range []string{"01", "02"} {
		if err := os.WriteFile(filepath.Join(dir, "safety-2091-01-"+day+"-000000.000-0.1.0a-to-0.2.0a.sqlite"), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, err := OpenApp(c)
	if err != nil {
		t.Fatal(err)
	}
	defer a.DB.Close()
	PruneSafetyCopies(a)
	copies := safetyCopies(c.DBPath())
	if len(copies) != 2 || copies[0].To != VersionString {
		t.Fatalf("copies: %v", copies)
	}
	if made := time.Since(time.Unix(copies[0].Created, 0)); made.Abs() > time.Minute {
		t.Fatalf("the new copy says it was made %v ago", made)
	}
}

// Someone going back needs the Safety Copy's name, and the server that knew it won't start.
func TestNewerDatabaseNamesTheSafetyCopies(t *testing.T) {
	c := updatedApp(t)
	if err := open(t, c); err != nil {
		t.Fatal(err)
	}
	d, err := connect(c.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("PRAGMA user_version = 99; UPDATE last_version SET version = '9.0.0'"); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if err := open(t, c); err == nil || !strings.Contains(err.Error(), "newer version") || !strings.Contains(err.Error(), safetyCopies(c.DBPath())[0].Path) {
		t.Fatalf("with a newer database: %v", err)
	}
}

// Just after a restore the database has no WAL file yet, so a crash leaves a journal instead.
func TestSafetyCopyAfterACrashInTheMiddleOfASave(t *testing.T) {
	c := updatedApp(t)
	d, err := connect(c.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{"PRAGMA journal_mode=DELETE", "PRAGMA cache_size=1", "PRAGMA cache_spill=1", "BEGIN IMMEDIATE",
		"CREATE TABLE half(x)", "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 2000) INSERT INTO half SELECT randomblob(1000) FROM n"} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// The files as they are now are what a crash here would leave.
	crashed := &Config{Data: t.TempDir(), BackupDir: c.BackupDir}
	for _, suffix := range []string{"", "-journal"} {
		if err := copyFile(c.DBPath()+suffix, crashed.DBPath()+suffix, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := open(t, crashed); err != nil {
		t.Fatal(err)
	}
	copies := safetyCopies(crashed.DBPath())
	if len(copies) != 1 {
		t.Fatalf("copies: %v", copies)
	}
	if err := openBackup(copies[0].Path, func(c *Conn) error {
		if half, err := hasTable(c, "half"); err != nil || half {
			t.Fatalf("the half save is in the copy (%v)", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
