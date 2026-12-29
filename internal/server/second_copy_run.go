package server

// Copying backups to the Second Copy (second_copy.go). It copies finished backups from the main
// backup folder, in the order they're made in: the database copy under a temporary name, the
// files it needs, a check, and the rename to its real name last. The file names and layout are
// the same, so `suite-sync restore` works on either folder.
//
// It runs beside the main backup, never inside it, so a slow or broken drive can't hold one up.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SecondCopies keeps the Second Copy up to date until stop is closed: after each good backup,
// and once an hour, so a drive that returns catches up. One copy runs at a time, but a stuck one
// (second_copy_stuck.go) doesn't hold up this loop.
func SecondCopies(a *App, stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-stop; cancel() }()
	hour, minute := time.NewTicker(time.Hour), time.NewTicker(time.Minute)
	defer hour.Stop()
	defer minute.Stop()
	due := true
	for {
		if due && !a.secondCopy.isCopying() {
			due = false
			run := a.secondCopy.begin()
			go guarded("Second Copy", func() {
				if err := a.copyRound(ctx, run); err != nil {
					slog.Error("Second Copy failed: " + err.Error())
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-a.secondCopy.wake:
			due = true
		case <-hour.C:
			due = true
		case <-a.secondCopy.ended:
		case <-minute.C:
			guarded("Second Copy", func() { _ = a.watchCopies() })
		}
	}
}

// copyBackups is one round now.
func (a *App) copyBackups(ctx context.Context) error {
	return a.copyRound(ctx, a.secondCopy.begin())
}

// copyRound brings the Second Copy up to date and saves how it went. It does nothing when the
// Second Copy is off, or while another copy is stuck on the same folder. A copy ended by a new
// setting or the server stopping isn't a failure.
func (a *App) copyRound(ctx context.Context, run *copyRun) error {
	sc := a.secondCopy
	defer sc.end(run)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sc.mu.Lock()
	var set secondCopySetting
	err := a.DB.Run(func(c *Conn) (err error) {
		if set, err = secondCopyLoad(c, a.Config); err != nil {
			return err
		}
		return secondCopyFollow(c, set.Folder)
	})
	free := sc.follow(run, set.Folder)
	if free {
		sc.stop = cancel
	}
	if set.Source != "" && set.Folder == "" {
		a.spaceMeasured(secondCopyBackups, &spaceMeasure{})
	}
	sc.mu.Unlock()
	if err != nil && set.Source == "" {
		return err // the folder isn't known; a status that couldn't be cleared doesn't matter here
	}
	if set.Folder == "" || !free {
		return nil
	}

	newest, err := a.copyTo(ctx, run, set.Folder)
	same, _ := onDataDisk(a.Config, set.Folder)
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	sc.sameDisk = same
	if err != nil {
		if !run.noted { // the same try, already counted while it was stuck
			a.backupFailed(secondCopyBackups, err)
		}
		return err
	}
	if newest == nil {
		return nil
	}
	made := newest.modified().Unix()
	if was := a.BackupStatus(secondCopyBackups); was.Failure != nil || was.LastGood == nil || *was.LastGood != made {
		a.backupWorked(secondCopyBackups, filepath.Base(newest.path), made)
		slog.Info("Second Copy saved: " + filepath.Join(set.Folder, filepath.Base(newest.path)))
	}
	return nil
}

// copyTo copies the main backups the folder lacks, newest first, then prunes it to the same
// numbers. It gives the newest one, or nil when there are no backups yet.
//
// The newest must be copied whole. An older one the main folder can't supply any more, such as
// one an older version left without all its files, is skipped.
func (a *App) copyTo(ctx context.Context, run *copyRun, folder string) (*snapshot, error) {
	root, server, err := a.openSecondCopy(folder)
	if err != nil {
		a.secondSpaceMeasured(ctx, nil)
		return nil, err
	}
	defer root.Close()
	c := &copying{ctx: ctx, run: run, folder: folder, root: root, server: server, main: &Blobs{root: filepath.Join(a.Config.BackupDir, "blobs")}}
	a.checkSecondSpace(c)
	defer a.checkSecondSpace(c)
	if err := c.removeUnfinished(); err != nil {
		return nil, err
	}

	type wanted struct {
		snapshot
		kind *backupKind
	}
	var all []wanted
	for _, k := range backupKinds {
		kept := slices.DeleteFunc(snapshots(a.Config.BackupDir, k), func(s snapshot) bool { return s.info == nil || !s.info.Mode().IsRegular() })
		for _, s := range kept[max(len(kept)-k.keep(a), 0):] {
			all = append(all, wanted{s, k})
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	slices.SortStableFunc(all, func(x, y wanted) int { return y.modified().Compare(x.modified()) })
	added := map[*backupKind]bool{}
	for i, w := range all {
		name := filepath.Base(w.path)
		_, unusable := a.secondCopy.unusable.Load(name)
		if i > 0 && (unusable || c.has(name, w.info.Size())) {
			continue
		}
		made, err := c.backup(w.snapshot)
		var source *sourceError
		if i > 0 && errors.As(err, &source) {
			slog.Warn("an older backup can't be copied to the Second Copy: "+err.Error(), slog.String("backup", w.path))
			a.secondCopy.unusable.Store(name, true)
			continue
		}
		if err != nil {
			return nil, err
		}
		added[w.kind] = added[w.kind] || made
	}
	for k := range added {
		if !added[k] {
			continue
		}
		if err := c.prune(k, k.keep(a)); err != nil {
			slog.Error("Second Copy saved, but removing older backups there failed: "+err.Error(), slog.String("folder", folder))
		}
	}
	return &all[0].snapshot, nil
}

// sourceError: the main backup folder doesn't have what a backup needs.
type sourceError struct{ error }

func (e *sourceError) Unwrap() error { return e.error }

// copying is one round of copying into an open folder. Paths in root are relative to it.
type copying struct {
	ctx    context.Context
	run    *copyRun // notes progress
	folder string
	root   *os.Root
	server string
	main   *Blobs
}

// mayWrite is checked right before every write: the marker is still this server's, and nobody
// ended the copy.
func (c *copying) mayWrite() error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	found, err := readMarker(c.root)
	if err != nil {
		return err
	}
	if found != c.server {
		return errors.New("this server's marker file is gone from " + c.folder + ", so the copy stopped")
	}
	c.run.progress()
	return nil
}

func (c *copying) stat(path string) (fs.FileInfo, error) {
	info, err := c.root.Stat(path)
	c.run.progress()
	return info, err
}

func (c *copying) has(path string, size int64) bool {
	info, err := c.stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == size
}

// backup copies one backup, or only the files it lacks there when the database copy is already
// in place (made is false then).
func (c *copying) backup(s snapshot) (made bool, err error) {
	files, err := dbStoredFiles(s.path)
	if err != nil {
		return false, &sourceError{fmt.Errorf("couldn't read the backup: %w", err)}
	}
	there := &Blobs{root: "blobs"} // its paths, inside the folder
	files = slices.DeleteFunc(files, func(f storedFile) bool { return c.has(there.Path(f.hash), f.size) })
	for _, f := range files {
		if !c.main.hasFile(f) {
			return false, &sourceError{fmt.Errorf("a file in the backup folder is missing or the wrong size: %s", c.main.Path(f.hash))}
		}
	}
	name := filepath.Base(s.path)
	part := strings.TrimSuffix(name, ".sqlite") + ".partial"
	made = !c.has(name, s.info.Size())
	if made {
		defer func() {
			if err != nil {
				_ = c.root.Remove(part)
			}
		}()
		if err := c.copyFile(s.path, part); err != nil {
			return false, fmt.Errorf("couldn't copy the database: %w", err)
		}
	}
	for _, f := range files {
		if err := c.storedFile(f, there.Path(f.hash)); err != nil {
			return false, fmt.Errorf("couldn't copy an uploaded file: %w", err)
		}
	}
	for _, f := range files {
		if !c.has(there.Path(f.hash), f.size) {
			return false, fmt.Errorf("a file in the Second Copy is missing or the wrong size: %s", filepath.Join(c.folder, there.Path(f.hash)))
		}
	}
	if !made {
		return false, nil
	}
	if err := dbCheckIntegrity(filepath.Join(c.folder, part)); err != nil {
		return false, fmt.Errorf("the copy of the database is damaged: %w", err)
	}
	if err := c.mayWrite(); err != nil {
		return false, err
	}
	// The backup's own time, for a person looking at the folder. Some drives can't keep it.
	_ = c.root.Chtimes(part, s.info.ModTime(), s.info.ModTime())
	if err := c.root.Rename(part, name); err != nil {
		return false, err
	}
	return true, syncIn(c.root, ".")
}

// storedFile copies one uploaded file under a temporary name, then renames it.
func (c *copying) storedFile(f storedFile, to string) error {
	shard := filepath.Dir(to)
	if _, err := c.root.Stat(shard); err != nil {
		if err := c.mayWrite(); err != nil {
			return err
		}
		if err := c.root.MkdirAll(shard, 0o777); err != nil {
			return err
		}
		if err := syncIn(c.root, filepath.Dir(shard)); err != nil {
			return err
		}
	}
	part := to + ".partial"
	err := c.copyFile(c.main.Path(f.hash), part)
	if err == nil {
		err = c.root.Rename(part, to)
	}
	if err != nil {
		_ = c.root.Remove(part)
		return err
	}
	return syncIn(c.root, shard)
}

// copyFile copies a file from the main backup folder and makes sure it's on the disk.
func (c *copying) copyFile(from, to string) error {
	in, err := os.Open(from)
	if errors.Is(err, fs.ErrNotExist) {
		return &sourceError{err} // pruned since it was listed
	}
	if err != nil {
		return err
	}
	defer in.Close()
	if err := c.mayWrite(); err != nil {
		return err
	}
	out, err := c.root.Create(to)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(&steadyWriter{run: c.run, f: out}, untilDone{c.ctx, in}); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	return out.Close()
}

// untilDone reads until ctx ends, so a new setting or the server stopping doesn't wait for a
// large file.
type untilDone struct {
	ctx context.Context
	r   io.Reader
}

func (u untilDone) Read(b []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	return u.r.Read(b)
}

// syncIn makes renames inside a folder survive a power cut. Many network drives can't do that
// for a folder, which is no reason to turn them down.
func syncIn(root *os.Root, dir string) error {
	f, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	err = f.Sync()
	if err == nil || isUnsupportedSync(err) || errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL) {
		return nil
	}
	return err
}

func (c *copying) list() ([]fs.DirEntry, error) {
	d, err := c.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.ReadDir(-1)
}

// removeUnfinished removes database copies left by a server that stopped while copying, as
// removeUnfinished does in the main folder.
func (c *copying) removeUnfinished() error {
	entries, err := c.list()
	if err != nil {
		return err
	}
	for _, e := range entries {
		ours := slices.ContainsFunc(backupKinds, func(k *backupKind) bool { return strings.HasPrefix(e.Name(), k.prefix) })
		if !ours || filepath.Ext(e.Name()) != ".partial" {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = c.root.Remove(e.Name())
		}
	}
	return nil
}

// prune removes kind k's oldest backups beyond keep. It goes by the time in the name, because a
// drive may not keep file times.
func (c *copying) prune(k *backupKind, keep int) error {
	entries, err := c.list()
	if err != nil {
		return err
	}
	type named struct {
		name string
		made [2]int
	}
	var all []named
	for _, e := range entries {
		if made, ok := k.made(e.Name()); ok && e.Type().IsRegular() {
			all = append(all, named{e.Name(), made})
		}
	}
	slices.SortFunc(all, func(x, y named) int { return slices.Compare(y.made[:], x.made[:]) })
	for _, n := range all[min(keep, len(all)):] {
		if err := c.mayWrite(); err != nil {
			return err
		}
		if err := c.root.Remove(n.name); err != nil {
			return err
		}
	}
	return nil
}

// made is the time in a backup's name, and its number among those of the same second.
func (k *backupKind) made(name string) (made [2]int, ok bool) {
	if !k.owns(name) {
		return made, false
	}
	at, n, numbered := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(name, k.prefix), ".sqlite"), "-")
	var err error
	if made[0], err = strconv.Atoi(at); err != nil {
		return made, false
	}
	if numbered {
		made[1], err = strconv.Atoi(n)
	}
	return made, err == nil
}
