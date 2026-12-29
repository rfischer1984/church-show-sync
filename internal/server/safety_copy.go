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
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Created int64  `json:"created"`
	From    string `json:"from"`
	To      string `json:"to"`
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
		out = append(out, SafetyCopy{Path: filepath.Join(safetyFolder(dbPath), e.Name()), Size: info.Size(), Created: made.Unix(), From: m[2], To: m[3]})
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
	if err := readLive(dbPath, func(c *Conn) (err error) { use, err = databaseUseOf(c); return }); err != nil {
		return fmt.Errorf("can't open the database at %s: %w", dbPath, err)
	}
	if use.empty || use.version == VersionString {
		return nil
	}
	if use.schema > Schema {
		return errNewerDatabase // it won't be opened, so there's nothing to keep safe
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
	if err != nil {
		return fmt.Errorf("couldn't make a Safety Copy of the database, so version %s stopped before changing anything: %w. Make sure the disk has room and the server can write to %s, then start it again. Or go back to the version you had",
			VersionString, err, safetyFolder(dbPath))
	}
	if path != "" {
		slog.Info("Safety Copy saved: " + path)
	}
	return nil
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
	removeUnfinishedSafetyCopies(dir)
	if err := roomForSafetyCopy(dir, size); err != nil {
		return "", err
	}
	// A name of its own, because a command and the server can both be here at once.
	f, err := os.CreateTemp(dir, "safety-*.partial")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // gone already when it got its real name
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := readLive(dbPath, func(c *Conn) error { _, err := c.Exec("VACUUM INTO ?1", tmp); return err }); err != nil {
		return "", fmt.Errorf("couldn't copy the database: %w", err)
	}
	if err := syncFile(tmp); err != nil {
		return "", err
	}
	if err := dbCheckIntegrity(tmp); err != nil {
		return "", fmt.Errorf("the copy of the database is damaged: %w", err)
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
	path = filepath.Join(dir, fmt.Sprintf("safety-%s-%s-to-%s.sqlite", time.Now().UTC().Format(safetyTime), from, VersionString))
	if err := os.Rename(tmp, path); err != nil {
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

// removeUnfinishedSafetyCopies removes what a crash in the middle of a copy left. One written to
// in the last hour may still be being made.
func removeUnfinishedSafetyCopies(dir string) {
	left, _ := filepath.Glob(filepath.Join(dir, "safety-*.partial"))
	for _, p := range left {
		if info, err := os.Stat(p); err == nil && time.Since(info.ModTime()) > time.Hour {
			_ = os.Remove(p)
		}
	}
}

// PruneSafetyCopies keeps the newest Safety Copies. Only for `serve`, once it has started: a start
// that fails must not push out a good copy.
func PruneSafetyCopies(a *App) {
	all := safetyCopies(a.Config.DBPath())
	for _, s := range all[min(safetyKeep, len(all)):] {
		if err := os.Remove(s.Path); err != nil {
			slog.Error("removing an older Safety Copy failed: " + err.Error())
		}
	}
}
