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
		if due && a.secondCopy.askCheck() {
			due = false
		}
		if due && !a.secondCopy.isCopying() {
			due = false
			run := a.secondCopy.begin()
			go guarded("Second Copy", func() {
				defer a.secondCopy.end(run)
				a.copyLogged(ctx, run)
				a.checkSecondCopy(ctx, run)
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
	run := a.secondCopy.begin()
	defer a.secondCopy.end(run)
	return a.copyRound(ctx, run)
}

func (a *App) copyLogged(ctx context.Context, run *copyRun) {
	if err := a.copyRound(ctx, run); err != nil {
		slog.Error("Second Copy failed: " + err.Error())
	}
}

// copyRound brings the Second Copy up to date and saves how it went. It does nothing when the
// Second Copy is off, or while another copy is stuck on the same folder. A copy ended by a new
// setting or the server stopping isn't a failure.
func (a *App) copyRound(ctx context.Context, run *copyRun) error {
	sc := a.secondCopy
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
	if set.Folder == "" {
		a.secondCopySearched(everyFile(searchLacks)) // there's nowhere to look for lost files
		return nil
	}
	if !free {
		a.secondCopySearched(everyFile(searchCantLook))
		return nil
	}

	doubtful := a.BackupStatus(secondCopyBackups).doubtful()
	newest, settled, repairs, err := a.copyTo(ctx, run, set.Folder, doubtful)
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
	if was := a.BackupStatus(secondCopyBackups); was.Failure != nil || was.LastGood == nil || *was.LastGood != made || len(settled) > 0 {
		a.backupWorked(secondCopyBackups, filepath.Base(newest.path), made, fileReview{looked: settled})
		slog.Info("Second Copy saved: " + filepath.Join(set.Folder, filepath.Base(newest.path)))
	}
	a.repairTried(secondCopyBackups, repairs)
	return nil
}

// copyTo copies the main backups the folder lacks, newest first, then prunes it to the same
// numbers. It gives the newest one, or nil when there are no backups yet.
//
// The newest must be copied whole. An older one the main folder can't supply any more, such as a
// damaged one or one an older version left without all its files, is skipped. A Lost File is left out of both.
//
// doubtful are files in the folder known to be damaged; settled are those with a good copy now.
// repairs is how putting back what the weekly check couldn't went.
func (a *App) copyTo(ctx context.Context, run *copyRun, folder string, doubtful hashSet) (newest *storedBackup, settled hashSet, repairs repairTry, err error) {
	c, err := a.openCopyFolder(ctx, run, folder)
	if err != nil {
		a.secondSpaceMeasured(ctx, nil)
		if ctx.Err() == nil {
			a.secondCopySearched(everyFile(searchCantLook))
		}
		return nil, nil, repairs, err
	}
	defer c.root.Close()
	c.doubtful = doubtful
	a.checkSecondSpace(c)
	defer a.checkSecondSpace(c)
	c.rescueLost()
	if err := c.removeUnfinished(); err != nil {
		return nil, nil, repairs, err
	}

	type wanted struct {
		storedBackup
		kind *backupKind
	}
	var all []wanted
	names, err := c.backupNames()
	if err != nil {
		return nil, nil, repairs, err
	}
	for _, k := range backupKinds {
		kept := slices.DeleteFunc(backupsIn(a.Config.BackupDir, k), func(s storedBackup) bool { return s.info == nil || !s.info.Mode().IsRegular() })
		if len(kept) == 0 {
			continue
		}
		// With what's there already, some may be more than are kept.
		both := slices.Clone(names)
		for _, s := range kept {
			both = append(both, filepath.Base(s.path))
		}
		gone := k.surplusNames(both, k.keep(a))
		for i, s := range kept {
			if newest := i == len(kept)-1; newest || !slices.Contains(gone, filepath.Base(s.path)) {
				all = append(all, wanted{s, k})
			}
		}
	}
	if len(all) == 0 {
		return nil, nil, repairs, nil
	}
	slices.SortStableFunc(all, func(x, y wanted) int { return y.modified().Compare(x.modified()) })
	added := map[*backupKind]bool{}
	for i, w := range all {
		name := filepath.Base(w.path)
		_, unusable := a.secondCopy.unusable.Load(name)
		if i > 0 && (unusable || c.has(name, w.info.Size())) {
			continue
		}
		made, err := c.backup(w.storedBackup)
		var source *sourceError
		if i > 0 && errors.As(err, &source) {
			slog.Warn("an older backup can't be copied to the Second Copy: "+err.Error(), slog.String("backup", w.path))
			a.secondCopy.unusable.Store(name, true)
			continue
		}
		if err != nil {
			return nil, nil, repairs, err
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
	if repairs, err = c.repair(); err != nil {
		return nil, nil, repairs, err
	}
	return &all[0].storedBackup, c.settled, repairs, nil
}

// sourceError: the main backup folder doesn't have what a backup needs.
type sourceError struct{ error }

func (e *sourceError) Unwrap() error { return e.error }

// copyFolder is the Second Copy folder, open for one round of copying or checking. Paths in root are relative to it.
type copyFolder struct {
	ctx    context.Context
	run    *copyRun // notes progress
	folder string
	root   *os.Root
	server string
	a      *App
	main   *Blobs
	// lost are the main folder's Lost Files, which a copy goes on without.
	lost hashSet
	// doubtful are files here known to be damaged, and settled those replaced or found good.
	doubtful, settled hashSet
}

// openCopyFolder opens the folder to copy into (openSecondCopy). The caller closes root.
func (a *App) openCopyFolder(ctx context.Context, run *copyRun, folder string) (*copyFolder, error) {
	root, server, err := a.openSecondCopy(folder)
	if err != nil {
		return nil, err
	}
	c := &copyFolder{ctx: ctx, run: run, folder: folder, root: root, server: server, a: a, main: &Blobs{root: filepath.Join(a.Config.BackupDir, "blobs")}, settled: hashSet{}}
	c.readLost()
	return c, nil
}

func (c *copyFolder) readLost() {
	c.lost = hashSet{}
	for _, f := range c.a.BackupStatus(mainBackups).Lost {
		c.lost[f.Hash] = true
	}
}

// mayWrite is checked right before every write: the marker is still this server's, and nobody
// ended the copy.
func (c *copyFolder) mayWrite() error {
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

func (c *copyFolder) stat(path string) (fs.FileInfo, error) {
	info, err := c.root.Stat(path)
	c.run.progress()
	return info, err
}

func (c *copyFolder) has(path string, size int64) bool {
	info, err := c.stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == size
}

// inFolder is an uploaded file's path inside the folder.
func inFolder(hash BlobHash) string { return (&Blobs{root: "blobs"}).Path(hash) }

// hasFile goes by a file's size, but for the doubtful ones, whose contents it reads.
func (c *copyFolder) hasFile(f storedFile) bool {
	path := inFolder(f.hash)
	if !c.has(path, f.size) {
		return false
	}
	if !c.doubtful[f.hash] || c.settled[f.hash] {
		return true
	}
	in, err := c.root.Open(path)
	if err != nil {
		return false
	}
	defer in.Close()
	sum, err := sumOf(untilDone{c.ctx, in, c.run})
	if err != nil || sum != f.hash {
		return false
	}
	c.settled[f.hash] = true
	return true
}

// backup copies one backup, or only the files it lacks there when the database copy is already
// in place (made is false then).
func (c *copyFolder) backup(s storedBackup) (made bool, err error) {
	files, err := dbStoredFiles(s.path)
	if err != nil {
		return false, &sourceError{fmt.Errorf("couldn't read the backup: %w", err)}
	}
	files = slices.DeleteFunc(files, func(f storedFile) bool { return c.lost[f.hash] || c.hasFile(f) })
	for _, f := range files {
		if !c.main.hasFile(f) && !c.a.Blobs.hasFile(f) {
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
		if _, err := c.copyFile(s.path, part); err != nil {
			err = fmt.Errorf("couldn't copy the database: %w", err)
			if errors.Is(err, errUnreadable) && c.ctx.Err() == nil {
				err = &sourceError{err}
			}
			return false, err
		}
	}
	for _, f := range files {
		if err := c.storedFile(f); err != nil {
			return false, fmt.Errorf("couldn't copy an uploaded file: %w", err)
		}
	}
	for _, f := range files {
		if !c.has(inFolder(f.hash), f.size) {
			return false, fmt.Errorf("a file in the Second Copy is missing or the wrong size: %s", filepath.Join(c.folder, inFolder(f.hash)))
		}
	}
	if !made {
		return false, nil
	}
	return true, c.finish(part, s)
}

// finish checks a database copy and gives it its real name. When the backup it was copied from is
// what's damaged it's a sourceError. Otherwise the drive damaged it.
func (c *copyFolder) finish(part string, s storedBackup) error {
	if err := dbCheckIntegrity(filepath.Join(c.folder, part)); err != nil {
		if err := dbCheckIntegrity(s.path); err != nil {
			return &sourceError{fmt.Errorf("the backup is damaged: %w", err)}
		}
		return fmt.Errorf("the copy of the database is damaged: %w", err)
	}
	if err := c.mayWrite(); err != nil {
		return err
	}
	// The backup's own time, for a person looking at the folder. Some drives can't keep it.
	_ = c.root.Chtimes(part, s.info.ModTime(), s.info.ModTime())
	if err := patiently(func() error { return c.root.Rename(part, filepath.Base(s.path)) }); err != nil {
		return err
	}
	return syncIn(c.root, ".")
}

// storedFile copies one uploaded file under a temporary name, then renames it. It takes the first
// copy with the right contents, from the main backup folder or the live data. With none it's a
// sourceError, and the next main backup takes a closer look at the file.
func (c *copyFolder) storedFile(f storedFile) error {
	to := inFolder(f.hash)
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
	for _, from := range []*Blobs{c.main, c.a.Blobs} {
		if !from.hasFile(f) {
			continue
		}
		sum, err := c.copyFile(from.Path(f.hash), part)
		var source *sourceError
		switch {
		case c.ctx.Err() != nil:
			_ = c.root.Remove(part)
			return c.ctx.Err()
		case errors.As(err, &source), errors.Is(err, errUnreadable), err == nil && sum != f.hash:
			continue
		case err == nil:
			err = patiently(func() error { return c.root.Rename(part, to) })
		}
		if err != nil {
			_ = c.root.Remove(part)
			return err
		}
		c.settled[f.hash] = true
		return syncIn(c.root, shard)
	}
	_ = c.root.Remove(part)
	c.a.doubt(f.hash)
	return &sourceError{fmt.Errorf("no good copy of a file is left on the server: %s", c.main.Path(f.hash))}
}

// copyFile copies a file from the server and makes sure it's on the disk. It gives the SHA-256
// of what it copied.
func (c *copyFolder) copyFile(from, to string) (BlobHash, error) {
	in, err := os.Open(from)
	if errors.Is(err, fs.ErrNotExist) {
		return "", &sourceError{err} // pruned since it was listed
	}
	if err != nil {
		return "", err
	}
	defer in.Close()
	if err := c.mayWrite(); err != nil {
		return "", err
	}
	out, err := c.root.Create(to)
	if err != nil {
		return "", err
	}
	defer out.Close()
	sum, err := copySum(&steadyWriter{run: c.run, f: out}, untilDone{ctx: c.ctx, r: in})
	if err != nil {
		return "", err
	}
	if err := out.Sync(); err != nil {
		return "", err
	}
	return sum, out.Close()
}

// untilDone reads until ctx ends, so a new setting or the server stopping doesn't wait for a
// large file.
type untilDone struct {
	ctx context.Context
	r   io.Reader
	run *copyRun // notes that the drive answers, when reading from it
}

func (u untilDone) Read(b []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := u.r.Read(b)
	u.run.progress()
	return n, err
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

func (c *copyFolder) list() ([]fs.DirEntry, error) {
	d, err := c.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.ReadDir(-1)
}

// removeUnfinished removes database copies left by a server that stopped while copying, as
// removeUnfinished does in the main folder.
func (c *copyFolder) removeUnfinished() error {
	entries, err := c.list()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if isLeftover(e) {
			_ = c.root.Remove(e.Name())
		}
	}
	return nil
}

// prune removes kind k's oldest backups beyond keep. It goes by the time in the name, because a
// drive may not keep file times.
func (c *copyFolder) prune(k *backupKind, keep int) error {
	names, err := c.backupNames()
	if err != nil {
		return err
	}
	for _, name := range k.surplusNames(names, keep) {
		if err := c.mayWrite(); err != nil {
			return err
		}
		if err := patiently(func() error { return c.root.Remove(name) }); err != nil {
			return err
		}
	}
	return nil
}

// backupNames is every backup in the folder, of every kind.
func (c *copyFolder) backupNames() (names []string, err error) {
	entries, err := c.list()
	for _, e := range entries {
		ours := slices.ContainsFunc(backupKinds, func(k *backupKind) bool { _, ok := k.made(e.Name()); return ok })
		if ours && e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	return names, err
}

// surplusNames is surplus for backups known by their names, in any order. Other kinds are left out.
func (k *backupKind) surplusNames(names []string, keep int) []string {
	type named struct {
		name string
		made [2]int
	}
	var all []named
	for _, name := range names {
		if made, ok := k.made(name); ok {
			all = append(all, named{name, made})
		}
	}
	slices.SortFunc(all, func(x, y named) int { return slices.Compare(y.made[:], x.made[:]) })
	all = slices.Compact(all)
	var out []string
	for _, n := range surplus(k, all, keep, func(n named) int64 { return int64(n.made[0]) }) {
		out = append(out, n.name)
	}
	return out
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
