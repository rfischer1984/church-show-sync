package server

// The Second Copy's own weekly check, and taking good copies out of it for the main backup folder.
// The Second Copy's job (SecondCopies) does both, so however slow the drive is, the main backup and
// its check go on. Everything is written the way copying does: through the opened folder,
// and only while the marker is this server's.

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// checkSecondCopy does the weekly check of the Second Copy's folder if it's due and copying there
// works. It's part of the round run, so a check that hangs shows as a stuck copy does
// (second_copy_stuck.go). When a round is asked for, it does one between two files.
func (a *App) checkSecondCopy(server context.Context, run *copyRun) {
	sc := a.secondCopy
	ctx, cancel := context.WithCancel(server)
	defer cancel()
	sc.mu.Lock()
	sc.stopCheck = cancel
	var set secondCopySetting
	err := a.DB.Run(func(c *Conn) (err error) { set, err = secondCopyLoad(c, a.Config); return })
	sc.mu.Unlock()
	s := a.BackupStatus(secondCopyBackups)
	if ctx.Err() != nil || err != nil || set.Folder == "" || s.Failure != nil || s.LastGood == nil || !s.checkIsOld() {
		return
	}
	sc.setChecking(run, true)
	defer sc.setChecking(run, false)
	err = a.rereadSecondCopy(ctx, run, set.Folder, func() {
		if sc.takeWanted(run) {
			a.copyLogged(server, run)
			sc.setChecking(run, true)
		}
	})
	switch {
	case ctx.Err() != nil:
		slog.Info("the weekly check of the Second Copy was ended and will start again")
	case err != nil:
		slog.Error("the weekly check of the Second Copy failed: " + err.Error())
	default:
		slog.Info("the weekly check of the Second Copy is done")
	}
}

// rereadSecondCopy rereads every file in the Second Copy's folder, replaces damaged and missing
// ones from a good copy in the main backup folder or the live data, does the same for damaged
// database copies, and notes what it found.
func (a *App) rereadSecondCopy(ctx context.Context, run *copyRun, folder string, between func()) error {
	c, err := a.openCopying(ctx, run, folder)
	if err != nil {
		return err
	}
	defer c.root.Close()
	blobs, err := fs.Sub(c.root.FS(), "blobs")
	if err != nil {
		return err
	}
	good, damaged, err := rereadFiles(ctx, run, blobs, between)
	if err != nil {
		return err
	}
	// A drive unplugged part-way makes every file look damaged.
	if err := c.mayWrite(); err != nil {
		return err
	}
	c.readLost()

	entries, err := c.list()
	if err != nil {
		return err
	}
	var cantWrite error
	checked := map[string]string{}
	tried := hashSet{}
	for _, e := range entries {
		name := e.Name()
		ours := false
		for _, k := range backupKinds {
			_, made := k.made(name)
			ours = ours || made
		}
		if !ours || !e.Type().IsRegular() {
			continue
		}
		files, err := readBackup(filepath.Join(folder, name))
		run.progress()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			slog.Error("a backup in the Second Copy is damaged: "+err.Error(), slog.String("backup", name))
			if files, err = c.replaceDatabase(name); err != nil {
				var source *sourceError
				if !errors.As(err, &source) {
					cantWrite = err
				}
				checked[name] = backupDamaged
				continue
			}
		}
		checked[name] = backupGood
		for _, f := range files {
			if good[f.hash] || tried[f.hash] || c.lost[f.hash] {
				continue
			}
			tried[f.hash] = true
			err := c.storedFile(f)
			var source *sourceError
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case err == nil:
				delete(damaged, f.hash)
			case !errors.As(err, &source):
				cantWrite = err
			}
		}
	}

	if err := c.mayWrite(); err != nil {
		return err
	}
	a.secondCopy.mu.Lock()
	defer a.secondCopy.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	a.backupsChecked(secondCopyBackups, checked, damaged, nil)
	if cantWrite != nil && !run.noted {
		a.backupFailed(secondCopyBackups, cantWrite)
	}
	return cantWrite
}

// replaceDatabase replaces a damaged database copy with the main folder's, if that's still there
// and good, and gives the files it records.
func (c *copying) replaceDatabase(name string) ([]storedFile, error) {
	path := filepath.Join(c.a.Config.BackupDir, name)
	files, err := readBackup(path)
	if err != nil {
		return nil, &sourceError{err}
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, &sourceError{err}
	}
	part := name + ".partial"
	if _, err = c.copyFile(path, part); err == nil {
		err = c.finish(part, snapshot{path, info})
	}
	if err != nil {
		_ = c.root.Remove(part)
		return nil, err
	}
	return files, nil
}

// rescueLost looks in the Second Copy for the main folder's lost files. A good copy goes into the
// main backup folder, so the file is no longer lost.
func (c *copying) rescueLost() {
	lost := c.a.BackupStatus(mainBackups).Lost
	if len(lost) == 0 {
		return
	}
	looked, found := hashSet{}, hashSet{}
	var cantWrite error
	for _, f := range lost {
		ok, err := c.rescue(storedFile{f.Hash, f.Size})
		if c.ctx.Err() != nil {
			return
		}
		if err != nil {
			cantWrite = err
			continue
		}
		looked[f.Hash] = true
		if ok {
			found[f.Hash] = true
		}
	}
	c.a.secondCopySearched(looked, found)
	if cantWrite != nil {
		c.a.backupFailed(mainBackups, cantWrite)
	}
	c.readLost()
}

// rescue copies one file from the Second Copy into the main backup folder. ok is false when there's
// no good copy; the error is the main folder's. Only the last rename waits for a main backup, so
// reading from the drive holds nothing up.
func (c *copying) rescue(f storedFile) (ok bool, err error) {
	if !c.has(inFolder(f.hash), f.size) {
		return false, nil
	}
	in, err := c.root.Open(inFolder(f.hash))
	if err != nil {
		return false, nil
	}
	defer in.Close()
	to := c.main.Path(f.hash)
	if err := makeShard(c.main.root, filepath.Dir(to)); err != nil {
		return false, err
	}
	part := to + ".rescue.partial" // a main backup may be writing the plain one
	defer func() { _ = os.Remove(part) }()
	sum, err := writeSum(untilDone{c.ctx, in, c.run}, part, true)
	if errors.Is(err, errUnreadable) || err == nil && sum != f.hash {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for !c.a.mainFolder.TryLock() { // a long main backup isn't the drive being stuck
		if err := c.ctx.Err(); err != nil {
			return false, err
		}
		c.run.progress()
		time.Sleep(100 * time.Millisecond)
	}
	defer c.a.mainFolder.Unlock()
	if err := os.Rename(part, to); err != nil {
		return false, err
	}
	return true, syncDir(filepath.Dir(to))
}
