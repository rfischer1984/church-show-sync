package server

// The weekly check: every file in a backup folder is reread and compared with its hash, so slow
// disk damage is found while there's still a good copy to repair it from.
//
// The rereading can take hours, so it holds no lock: computers keep syncing, and a backup that
// starts goes first. Only the short steps that write (one repair at a time, and the summing up)
// take backupFolders, the lock a backup holds. Nothing is saved until the end, so a check the
// server stopped during starts again. Nothing here writes to the live data.

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// checkEvery is how often every backed-up file is reread.
const checkEvery = 7 * 24 * time.Hour

// How a backup in the list came out of its newest check.
const (
	backupGood = "good"
	// backupDamaged: its database copy can't be read or fails SQLite's check.
	backupDamaged = "damaged"
	// backupNotChecked: made by an older version, or a file it needs couldn't be repaired yet.
	backupNotChecked = "not_checked"
)

// errStopped: the server is stopping.
var errStopped = errors.New("the server is stopping")

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// allSnapshots is every backup in the folder, of every kind, oldest first.
func allSnapshots(dir string) []snapshot {
	var all []snapshot
	for _, k := range backupKinds {
		all = append(all, snapshots(dir, k)...)
	}
	slices.SortStableFunc(all, func(a, b snapshot) int { return a.modified().Compare(b.modified()) })
	return all
}

// weeklyCheckDue: the last check is a week old, there was none, or a backup is Not Checked.
// While backups fail there's no check: the failure is what needs fixing first, and a check
// that can't write its repairs would start over every hour.
func weeklyCheckDue(a *App, place backupPlace, dir string) bool {
	all := allSnapshots(dir)
	s := a.BackupStatus(place)
	if len(all) == 0 || s.Failure != nil {
		return false
	}
	if s.LastCheck == nil || time.Since(time.Unix(*s.LastCheck, 0)) >= checkEvery {
		return true
	}
	return slices.ContainsFunc(all, func(b snapshot) bool {
		return s.backupCheck(filepath.Base(b.path)) == backupNotChecked
	})
}

// weeklyOnce does the weekly check if it's due. One at a time: an hourly check that finds one
// still running leaves it be.
func weeklyOnce(a *App, stop <-chan struct{}) {
	if stopped(stop) || !weeklyCheckDue(a, mainBackups, a.Config.BackupDir) || !a.checking.CompareAndSwap(false, true) {
		return
	}
	defer a.checking.Store(false)
	switch err := rereadBackups(a, mainBackups, a.Config.BackupDir, stop); {
	case errors.Is(err, errStopped):
		slog.Info("the weekly check of the backups stopped with the server and will start again")
	case err != nil:
		slog.Error("the weekly check of the backups failed: " + err.Error())
	default:
		slog.Info("the weekly check of the backups is done")
	}
}

// rereadBackups is the weekly check of one place: rereads every file in dir, replaces damaged
// and missing ones from good live files, checks every backup's database copy, and notes what it
// found. A file that can't be replaced counts as a failure to back up.
func rereadBackups(a *App, place backupPlace, dir string, stop <-chan struct{}) error {
	folder, err := os.Stat(dir)
	if err != nil {
		return err
	}
	// writing runs f while no backup is running, unless dir is no longer the same folder: a
	// drive unplugged since then leaves an empty one, which must not be filled.
	writing := func(f func() error) error {
		a.backupFolders.Lock()
		defer a.backupFolders.Unlock()
		if is, err := os.Stat(dir); err != nil {
			return err
		} else if !os.SameFile(folder, is) {
			return fmt.Errorf("the backup folder changed during the check: %s", dir)
		}
		return f()
	}
	blobs := &Blobs{root: filepath.Join(dir, "blobs")}
	good, damaged, err := blobs.reread(stop, func() { a.backupFolders.Lock(); a.backupFolders.Unlock() })
	if err != nil {
		return err
	}

	checked := map[string]string{}
	unsaved := hashSet{} // files a backup needs that couldn't be replaced
	var cantWrite error  // why
	tried := hashSet{}   // files not good at first that have had their try
	for _, b := range allSnapshots(dir) {
		name := filepath.Base(b.path)
		files, err := readBackup(b.path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // pruned since
		}
		if err != nil {
			slog.Error("a backup is damaged: "+err.Error(), slog.String("backup", b.path))
			checked[name] = backupDamaged
			continue
		}
		checked[name] = backupGood
		for _, f := range files {
			if stopped(stop) {
				return errStopped
			}
			if !good[f.hash] && !tried[f.hash] {
				tried[f.hash] = true
				var copyErr error
				if err := writing(func() error {
					var found fileReview
					found, copyErr = copyStored(a.Blobs, blobs, []storedFile{f}, damaged)
					if copyErr == nil && len(found.lost) == 0 {
						delete(damaged, f.hash)
					}
					return nil
				}); err != nil {
					return err
				}
				if copyErr != nil {
					unsaved[f.hash], cantWrite = true, copyErr
				}
			}
			if unsaved[f.hash] {
				checked[name] = backupNotChecked
			}
		}
	}

	return writing(func() error { return sumUpCheck(a, place, dir, blobs, checked, damaged, cantWrite) })
}

// sumUpCheck notes what a weekly check found. A backup may have been made since the check began,
// so it goes by the newest good one there is now. The caller holds backupFolders.
func sumUpCheck(a *App, place backupPlace, dir string, blobs *Blobs, checked map[string]string, damaged hashSet, cantWrite error) error {
	before := a.BackupStatus(place)
	var newest string
	now := map[string]string{}
	for _, b := range allSnapshots(dir) {
		name := filepath.Base(b.path)
		now[name] = cmp.Or(checked[name], before.backupCheck(name))
		if now[name] != backupDamaged {
			newest = b.path
		}
	}
	// The whole folder was just reread, so an older find of damage there no longer counts.
	before.Damaged = nil
	doubtful := before.doubtful()
	maps.Copy(doubtful, damaged)
	var review *fileReview
	if newest != "" {
		files, err := dbStoredFiles(newest)
		if err != nil {
			return err
		}
		found, err := copyStored(a.Blobs, blobs, files, doubtful)
		if err == nil {
			nameFiles(newest, found)
			review = &found
		}
		cantWrite = cmp.Or(cantWrite, err)
	}
	a.backupsChecked(place, now, doubtful, review)
	if cantWrite != nil {
		a.backupFailed(place, cantWrite)
	}
	return cantWrite
}

// readBackup checks a backup's database copy and gives the files it records.
func readBackup(path string) ([]storedFile, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	if err := dbCheckIntegrity(path); err != nil {
		return nil, err
	}
	return dbStoredFiles(path)
}

// nameFiles fills in what an admin knows the files by, from a database copy. A failure leaves
// them with only their hashes.
func nameFiles(db string, r fileReview) {
	err := openBackup(db, func(c *Conn) error {
		for _, list := range [][]TroubledFile{r.lost, r.backupOnly} {
			for i := range list {
				if err := fileKnownAs(c, &list[i]); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		slog.Error("finding the names of lost files failed: " + err.Error())
	}
}
