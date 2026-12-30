package server

// The Safety Copy: a copy of only the database, made before a different server version first uses
// it, so a bad update can't cost a church its data.
//
// OpenDB makes it before it changes anything, so no command gets ahead of it. The version is
// recorded only once the database is open. Until then every start sees a different version, and
// uses the copy that's already there. Old copies are removed only after the server has started.

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// safetyKeep is how many Safety Copies are kept.
	safetyKeep = 2
	safetyTime = "2006-01-02-150405.000" // UTC
	// unknownVersion stands in a copy's name for a version that didn't record itself.
	unknownVersion = "unknown"
)

// safetyName is a Safety Copy's file name: when it was made, the version that last used the
// database and the one about to.
var safetyName = regexp.MustCompile(`^safety-(\d{4}-\d\d-\d\d-\d{6}\.\d{3})-(.+)-to-(.+)\.sqlite$`)

var notInFileName = regexp.MustCompile(`[^0-9A-Za-z.-]+`)

// SafetyCopy is one Safety Copy, for the Backups card. From is "unknown" when the version before
// didn't record itself (0.24.0a and older).
type SafetyCopy struct {
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	Created int64     `json:"created"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	named   time.Time // the time in its name, which puts them in order
}

func safetyFolder(dbPath string) string { return filepath.Join(filepath.Dir(dbPath), "safety-copies") }

// safetyCopies is every Safety Copy, newest first.
func safetyCopies(dbPath string) []SafetyCopy {
	out := []SafetyCopy{}
	entries, _ := os.ReadDir(safetyFolder(dbPath))
	for _, e := range entries {
		m := safetyName.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		made, err := time.Parse(safetyTime, m[1])
		info, ierr := e.Info()
		if err != nil || ierr != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, SafetyCopy{Path: filepath.Join(safetyFolder(dbPath), e.Name()), Size: info.Size(), Created: info.ModTime().Unix(), named: made, From: m[2], To: m[3]})
	}
	slices.SortStableFunc(out, func(a, b SafetyCopy) int {
		return strings.Compare(b.Path, a.Path) // the time comes first in the name
	})
	return out
}

// ensureSafetyCopy makes a Safety Copy if another version was the last to use the database. It
// doesn't change the database, and an error means nothing else may either.
func ensureSafetyCopy(dbPath string) error {
	if info, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) || err == nil && info.Size() == 0 {
		return nil // a new server
	}
	var use databaseUse
	if err := readLive(dbPath, func(c *Conn) (err error) { use, err = databaseUseOf(c); return }); isDamaged(err) {
		return damagedDatabase(err)
	} else if err != nil {
		return fmt.Errorf("can't open the database at %s: %w", dbPath, err)
	}
	if use.empty || use.version == VersionString {
		return nil
	}
	if use.schema > Schema {
		// It won't be opened, so there's nothing to keep safe. Whoever is going back needs a name.
		if copies := safetyCopies(dbPath); len(copies) > 0 {
			paths := make([]string, len(copies))
			for i, s := range copies {
				paths[i] = s.Path
			}
			return fmt.Errorf("%w. Go back to that version, or restore a Safety Copy: %s", errNewerDatabase, strings.Join(paths, ", "))
		}
		return errNewerDatabase
	}
	from := strings.Trim(notInFileName.ReplaceAllString(use.version, "."), ".")
	if from == "" {
		from = unknownVersion
	}
	have := false
	if err := readLive(dbPath, func(c *Conn) error { have = haveSafetyCopy(c, dbPath, from); return nil }); err != nil {
		return fmt.Errorf("can't open the database at %s: %w", dbPath, err)
	}
	if have {
		return nil
	}
	path, err := makeSafetyCopy(dbPath, from, use.size)
	if isDamaged(err) {
		return damagedDatabase(err)
	}
	if err != nil {
		return fmt.Errorf("couldn't make a Safety Copy of the database, so version %s stopped before changing anything: %w. Make sure the disk has room and the server can write to %s, then start it again. Or go back to the version you had",
			VersionString, err, safetyFolder(dbPath))
	}
	if path != "" {
		slog.Info("Safety Copy saved: " + path)
	}
	return nil
}

func damagedDatabase(err error) error {
	return fmt.Errorf("the database is damaged, so version %s stopped before changing anything: %w. Restore a backup with `suite-sync restore`, or go back to the version you had", VersionString, err)
}

// haveSafetyCopy: there's already a good Safety Copy of the database c reads, for this change of
// version. One that can't be read or compared doesn't count.
func haveSafetyCopy(c *Conn, dbPath, from string) bool {
	return slices.ContainsFunc(safetyCopies(dbPath), func(s SafetyCopy) bool {
		if s.From != from || s.To != VersionString {
			return false
		}
		used, err := dbUsedSince(c, s.Path)
		return err == nil && !used && dbCheckIntegrity(s.Path) == nil
	})
}

// makeSafetyCopy gives the new copy's path, or "" when another process made one meanwhile.
func makeSafetyCopy(dbPath, from string, size int64) (path string, err error) {
	dir := safetyFolder(dbPath)
	if err := ensureDir(dir); err != nil {
		return "", err
	}
	removeUnfinishedSafetyCopies(dir, time.Minute)
	if err := roomForSafetyCopy(dir, size); err != nil {
		return "", err
	}
	// A name of its own, because a command and the server can both be here at once.
	f, err := os.CreateTemp(dir, "safety-*.partial")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer removeFile(tmp) // gone already when it got its real name
	defer stillCopying(tmp)()
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := dbCopyUnchanged(dbPath, tmp); err != nil {
		return "", fmt.Errorf("couldn't copy the database: %w", err)
	}
	if err := syncFile(tmp); err != nil {
		return "", err
	}
	if err := dbCheckIntegrity(tmp); err != nil {
		return "", fmt.Errorf("%w: %w", errDamagedCopy, err)
	}
	// Another process may have opened the database while this one copied it. It had its own copy
	// in place before it changed anything, and this one may be from after that.
	late := false
	if err := openBackup(tmp, func(c *Conn) error {
		version, err := lastVersion(c)
		late = err == nil && (version == VersionString || haveSafetyCopy(c, dbPath, from))
		return err
	}); err != nil || late {
		return "", err
	}
	// Later than every other one, also when the clock was once ahead.
	named := time.Now().UTC()
	if all := safetyCopies(dbPath); len(all) > 0 && !named.After(all[0].named) {
		named = all[0].named.Add(time.Millisecond)
	}
	path = filepath.Join(dir, fmt.Sprintf("safety-%s-%s-to-%s.sqlite", named.Format(safetyTime), from, VersionString))
	if err := renameFile(tmp, path); err != nil {
		return "", err
	}
	return path, syncDir(dir)
}

// roomForSafetyCopy keeps a copy from filling the disk. When the room can't be measured, the
// copying itself finds out.
func roomForSafetyCopy(dir string, size int64) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	free, _, err := freeSpace(d)
	if needed := size + size/10; err == nil && free < needed {
		return fmt.Errorf("the disk is too full: the copy needs %s and %s is free", megabytes(needed), megabytes(free))
	}
	return nil
}

func megabytes(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }

// stillCopying keeps a half-made copy's time fresh until the returned function is called, so other
// processes know it isn't left over from a crash.
func stillCopying(tmp string) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				_ = os.Chtimes(tmp, time.Time{}, time.Now())
			}
		}
	}()
	return func() { close(done) }
}

// removeUnfinishedSafetyCopies removes half-made copies, and SQLite's journals beside them, that
// nobody has touched for this long. A server that's killed while it copies leaves one each time.
func removeUnfinishedSafetyCopies(dir string, untouched time.Duration) {
	left, _ := filepath.Glob(filepath.Join(dir, "safety-*.partial*"))
	for _, p := range left {
		if info, err := os.Stat(p); err == nil && time.Since(info.ModTime()).Abs() >= untouched {
			_ = removeFile(p)
		}
	}
}

// PruneSafetyCopies keeps the newest Safety Copies. Only for `serve`, once it has started: a start
// that fails must not push out a good copy. Nobody needs a half-made one any more either: with the
// version recorded, a copy that's still being made comes too late to count.
func PruneSafetyCopies(a *App) {
	removeUnfinishedSafetyCopies(safetyFolder(a.Config.DBPath()), 0)
	all := safetyCopies(a.Config.DBPath())
	for _, s := range all[min(safetyKeep, len(all)):] {
		if err := removeFile(s.Path); err != nil {
			slog.Error("removing an older Safety Copy failed: " + err.Error())
		}
	}
}
