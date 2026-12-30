package server

// The Second Copy's own weekly check, and taking good copies out of it for the main backup folder.
// The Second Copy's job (SecondCopies) does both, so however slow the drive is, the main backup and
// its check go on. Everything is written the way copying does: through the opened folder,
// and only while the marker is this server's.

import (
	"context"
	"errors"
	"fmt"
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
	set, err := a.secondCopySetting()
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
	c, err := a.openCopyFolder(ctx, run, folder)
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

	names, err := c.backupNames()
	if err != nil {
		return err
	}
	var unsaved repairTry
	checked := map[string]checkResult{}
	tried := hashSet{}
	for _, name := range names {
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
					unsaved.fail(name, err)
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
				unsaved.fail(string(f.hash), err)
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
	if len(unsaved.failed) > 0 {
		a.repairTried(secondCopyBackups, unsaved)
	}
	return nil
}

// repair tries again to put back what the weekly check couldn't write to this folder. The caller
// notes how it went.
func (c *copyFolder) repair() (repairTry, error) {
	try := repairTry{tried: map[string]bool{}, checked: map[string]checkResult{}}
	s := c.a.BackupStatus(secondCopyBackups)
	if s.Repair == nil {
		return try, nil
	}
	for _, file := range s.Repair.Files {
		try.tried[file] = true
	}
	names, err := c.backupNames()
	if err != nil {
		return try, err
	}
	put := func(file string, write func() error) (ok bool) {
		err := write()
		var source *sourceError
		if err != nil && !errors.As(err, &source) {
			try.fail(file, err)
		}
		return err == nil
	}
	had, unread := hashSet{}, false
	for _, name := range names {
		if try.tried[name] && put(name, func() error { _, err := c.replaceDatabase(name); return err }) {
			try.checked[name] = backupGood
		} else if s.Checked[name] == backupDamaged {
			continue
		}
		files, err := dbStoredFiles(filepath.Join(c.folder, name))
		c.run.progress()
		if err != nil {
			slog.Warn("couldn't read a backup in the Second Copy: "+err.Error(), slog.String("backup", name))
			unread = true
			continue
		}
		for _, f := range files {
			if try.tried[string(f.hash)] && !had[f.hash] && !c.hasFile(f) {
				put(string(f.hash), func() error { return c.storedFile(f) })
			}
			had[f.hash] = true
		}
	}
	if unread {
		try.keepUntried(had)
	}
	if err := c.mayWrite(); err != nil { // the drive went, which says nothing about the files
		return try, err
	}
	return try, nil
}

// replaceDatabase replaces a damaged database copy with the main folder's, if that's still there
// and good, and gives the files it records.
func (c *copyFolder) replaceDatabase(name string) ([]storedFile, error) {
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
		err = c.finish(part, storedBackup{path, info})
	}
	if err != nil {
		_ = c.root.Remove(part)
		return nil, err
	}
	return files, nil
}

// rescueLost looks in the Second Copy for the main folder's lost files. A good copy goes into the
// main backup folder, so the file is no longer lost. One the main folder can't take is a failed
// repair there.
func (c *copyFolder) rescueLost() {
	lost := c.a.BackupStatus(mainBackups).Lost
	if len(lost) == 0 {
		return
	}
	results := map[BlobHash]searchResult{}
	try := repairTry{tried: map[string]bool{}}
	for _, f := range lost {
		result, err := c.rescue(storedFile{f.Hash, f.Size})
		if c.ctx.Err() != nil {
			return
		}
		results[f.Hash] = result
		if result != searchCantLook {
			try.tried[string(f.Hash)] = true
		}
		if err != nil {
			try.fail(string(f.Hash), fmt.Errorf("couldn't copy a file from the Second Copy to the backup folder: %w", err))
		}
	}
	if err := c.mayWrite(); err != nil {
		if c.ctx.Err() != nil {
			return
		}
		for hash, result := range results { // the drive went, so nobody knows what it has
			if result == searchLacks {
				results[hash] = searchCantLook
			}
		}
	}
	c.a.secondCopySearched(func(hash BlobHash) searchResult { return results[hash] })
	c.a.repairTried(mainBackups, try)
	c.readLost()
}

// rescue copies one file from the Second Copy into the main backup folder. The error is the main
// folder's, or the round's end. Only the last rename waits for a main backup, so
// reading from the drive holds nothing up.
func (c *copyFolder) rescue(f storedFile) (searchResult, error) {
	info, err := c.stat(inFolder(f.hash))
	if errors.Is(err, fs.ErrNotExist) || err == nil && (!info.Mode().IsRegular() || info.Size() != f.size) {
		return searchLacks, nil
	}
	if err != nil {
		return searchCantLook, nil
	}
	in, err := c.root.Open(inFolder(f.hash))
	if err != nil {
		return searchCantLook, nil
	}
	defer in.Close()
	to := c.main.Path(f.hash)
	if err := makeShard(c.main.root, filepath.Dir(to)); err != nil {
		return searchCantSave, err
	}
	part := to + ".rescue.partial" // a main backup may be writing the plain one
	defer func() { _ = removeFile(part) }()
	sum, err := writeSum(untilDone{c.ctx, in, c.run}, part, true)
	if errors.Is(err, errUnreadable) || err == nil && sum != f.hash {
		return searchLacks, nil
	}
	if err != nil {
		return searchCantSave, err
	}
	for !c.a.mainFolder.TryLock() { // a long main backup isn't the drive being stuck
		if err := c.ctx.Err(); err != nil {
			return searchCantSave, err
		}
		c.run.progress()
		time.Sleep(100 * time.Millisecond)
	}
	defer c.a.mainFolder.Unlock()
	if err := renameFile(part, to); err != nil {
		return searchCantSave, err
	}
	if err := syncDir(filepath.Dir(to)); err != nil {
		return searchCantSave, err
	}
	return searchFound, nil
}
