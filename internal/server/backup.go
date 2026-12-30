package server

// Nightly backups and restores.
//
// A backup is a copy of the database (`sync-<unix time>.sqlite`, or `manual-sync-<unix time>.sqlite`
// for the admin page's Back Up Now) plus every file in `blobs/`.
// Files never change, so the database is copied first and the files after: every file
// the copy points at already exists by then. The copy has a temporary name until every
// file is there and checked, and the rename to its real name is the last step. So a name in the
// list always means a complete backup, and a Failed Backup never shows up in it. Only a Lost File,
// with no good copy anywhere, may be missing from one: the admin is told, and backups go on.
//
// A restore is staged as `data/restore.sqlite` (already checked and given a new epoch) and
// put in place by one rename the next time the server starts.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// errBackupRunning: another backup (nightly or Back Up Now) is running in this server.
var errBackupRunning = errors.New("a backup is already running")

// backupKind is one kind of backup in the backup folder: its file names and how many are kept.
// Each kind prunes only its own files, so Back Up Now never pushes a nightly backup out.
type backupKind struct {
	// prefix starts the file name: `<prefix><unix time>.sqlite`.
	prefix string
	manual bool
	keep   func(a *App) int
}

// manualKeep is how many Back Up Now backups are kept.
const manualKeep = 5

var (
	// nightlyBackups are the nightly job's and `suite-sync backup`'s, named as the Rust server
	// names them (`sync-<time>.sqlite`), kept to the Backups to keep setting.
	nightlyBackups = backupKind{prefix: "sync-", keep: func(a *App) int { return a.Settings().BackupKeep() }}
	// manualBackups are Back Up Now's (`manual-sync-<time>.sqlite`). The Rust server only
	// looks at `sync-*.sqlite`, so after a switch back it neither counts nor prunes them.
	manualBackups = backupKind{prefix: "manual-sync-", manual: true, keep: func(*App) int { return manualKeep }}
	backupKinds   = []*backupKind{&nightlyBackups, &manualBackups}
)

func (k *backupKind) owns(name string) bool {
	return filepath.Ext(name) == ".sqlite" && strings.HasPrefix(name, k.prefix)
}

// RunBackup takes one nightly backup now and keeps only the newest few (the Backups to keep
// setting). Returns the backup's path. The nightly job and `suite-sync backup` use it.
func RunBackup(a *App) (string, error) { return runBackup(a, &nightlyBackups) }

// runBackup takes one backup of kind k now, notes how it went (backup_status.go) and, only after
// a good one, prunes that kind's older ones. One at a time per App: while one runs, another
// (nightly or Back Up Now) gets errBackupRunning. A `suite-sync backup` run beside the server is
// its own process and isn't held back by this. A failed prune is logged, not returned: the
// backup is made.
func runBackup(a *App, k *backupKind) (string, error) {
	if !a.backingUp.CompareAndSwap(false, true) {
		return "", errBackupRunning
	}
	defer a.backingUp.Store(false)
	keep := k.keep(a)
	dir := a.Config.BackupDir
	a.mainFolder.Lock()
	defer a.mainFolder.Unlock()
	dest, made, review, err := makeBackup(a, k, dir, a.BackupStatus(mainBackups).doubtful())
	if err != nil {
		a.backupFailed(mainBackups, err)
		return "", err
	}
	a.backupWorked(mainBackups, filepath.Base(dest), made, review)
	if n := len(review.lost); n > 0 {
		slog.Warn("backup saved without "+plural(int64(n), "Lost File", "Lost Files"), slog.String("backup", dest))
	}
	if err := prune(dir, k, keep); err != nil {
		slog.Error("backup saved, but removing older backups failed: "+err.Error(), slog.String("backup", dest))
	}
	a.repairMain()
	a.secondCopy.due()
	return dest, nil
}

// makeBackup makes one complete backup in dir, and gives its path, its time and what's wrong with
// the live files. Files named doubtful are reread (copyStored). A try that fails leaves nothing
// with a backup's name. The files it did copy stay for the next try.
func makeBackup(a *App, k *backupKind, dir string, doubtful hashSet) (path string, made int64, review fileReview, err error) {
	if err := ensureDir(dir); err != nil {
		return "", 0, review, err
	}
	removeUnfinished(dir)
	dest := filepath.Join(dir, k.newName(dir))
	tmp := strings.TrimSuffix(dest, ".sqlite") + ".partial"
	_ = removeFile(tmp)
	defer func() {
		if err != nil {
			_ = removeFile(tmp)
		}
	}()
	if err := dbCopyLive(a.Config.DBPath(), tmp); err != nil {
		return "", 0, review, fmt.Errorf("couldn't copy the database: %w", err)
	}
	info, err := os.Stat(tmp)
	if err != nil {
		return "", 0, review, err
	}
	files, err := dbStoredFiles(tmp)
	if err != nil {
		return "", 0, review, fmt.Errorf("couldn't read the copy of the database: %w", err)
	}
	blobs := &Blobs{root: filepath.Join(dir, "blobs")}
	review, err = copyStored(a.Blobs, blobs, files, doubtful)
	if err != nil {
		return "", 0, review, err
	}
	lost := hashSet{}
	for _, f := range review.lost {
		lost[f.Hash] = true
	}
	files = slices.DeleteFunc(files, func(f storedFile) bool { return lost[f.hash] })
	if err := checkBackup(tmp, blobs, files); err != nil {
		return "", 0, review, err
	}
	nameFiles(tmp, review)
	if err := renameFile(tmp, dest); err != nil {
		return "", 0, review, err
	}
	if err := syncDir(dir); err != nil {
		_ = removeFile(dest)
		return "", 0, review, err
	}
	return dest, info.ModTime().Unix(), review, nil
}

// newName is the name of a backup made now. One made in the same second as others gets the highest
// number, so names sort by time also after some were pruned.
func (k *backupKind) newName(dir string) string {
	at, number := int(now()), -1
	for _, b := range backupsIn(dir, k) {
		if made, ok := k.made(filepath.Base(b.path)); ok && made[0] == at {
			number = max(number, made[1])
		}
	}
	if number < 0 {
		return fmt.Sprintf("%s%d.sqlite", k.prefix, at)
	}
	return fmt.Sprintf("%s%d-%d.sqlite", k.prefix, at, number+1)
}

// checkBackup is the quick check every backup gets: the database copy is sound, and every file
// it records is in the backup folder at its recorded size.
func checkBackup(db string, blobs *Blobs, files []storedFile) error {
	if err := dbCheckIntegrity(db); err != nil {
		return fmt.Errorf("the copy of the database is damaged: %w", err)
	}
	for _, f := range files {
		if !blobs.hasFile(f) {
			return fmt.Errorf("a file in the backup folder is missing or the wrong size: %s", blobs.Path(f.hash))
		}
	}
	return nil
}

// removeUnfinished removes database copies left by a server that stopped during a backup.
func removeUnfinished(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if isLeftover(e) {
			_ = removeFile(filepath.Join(dir, e.Name()))
		}
	}
}

// isLeftover: a database copy that was never finished. Ones less than a day old don't count,
// because `suite-sync backup` may be making one now.
func isLeftover(e fs.DirEntry) bool {
	ours := slices.ContainsFunc(backupKinds, func(k *backupKind) bool { return strings.HasPrefix(e.Name(), k.prefix) })
	if !ours || filepath.Ext(e.Name()) != ".partial" {
		return false
	}
	info, err := e.Info()
	return err == nil && time.Since(info.ModTime()) > 24*time.Hour
}

// storedBackup is one backup's database copy. info is nil when it couldn't be read (it sorts first).
type storedBackup struct {
	path string
	info os.FileInfo
}

func (s storedBackup) modified() time.Time {
	if s.info == nil {
		return time.Time{}
	}
	return s.info.ModTime()
}

// backupsIn is every backup of kind k in the backup folder, oldest first.
func backupsIn(dir string, k *backupKind) []storedBackup {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var v []storedBackup
	for _, e := range entries {
		if !k.owns(e.Name()) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		info, _ := os.Stat(p)
		v = append(v, storedBackup{p, info})
	}
	sort.SliceStable(v, func(i, j int) bool { return v[i].modified().Before(v[j].modified()) })
	return v
}

func prune(dir string, k *backupKind, keep int) error {
	all := backupsIn(dir, k)
	slices.Reverse(all)
	for _, b := range surplus(k, all, keep, func(b storedBackup) int64 { return b.modified().Unix() }) {
		if err := removeFile(b.path); err != nil {
			return err
		}
	}
	return nil
}

// surplus is which of kind k's backups, given newest first, are more than keep. at is when one was
// made. Extra nightly ones of one day go first, so however often backups are made, those of older
// days stay. The newest one always stays.
func surplus[T any](k *backupKind, all []T, keep int, at func(T) int64) (out []T) {
	gone := make([]bool, len(all))
	over := len(all) - max(keep, 1)
	remove := func(goes func(i int) bool) {
		for i := len(all) - 1; i > 0 && len(out) < over; i-- {
			if !gone[i] && goes(i) {
				gone[i], out = true, append(out, all[i])
			}
		}
	}
	if !k.manual {
		remove(func(i int) bool { return at(all[i])/day == at(all[i-1])/day })
	}
	remove(func(int) bool { return true })
	return out
}

// Nightly is once an hour a check, and once a day the work: a nightly backup (when the newest
// nightly one is a day old, there's none, or the last try failed) and housekeeping. Once a week
// it starts rereading the backed-up files, beside the hourly checks because that can take longer
// than an hour. Runs until stop is closed.
func Nightly(a *App, stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for {
		guarded("nightly backup", func() { nightlyOnce(a) })
		go guarded("weekly check", func() { weeklyOnce(ctx, a) })
		select {
		case <-stop:
			return
		case <-time.After(time.Hour):
		}
	}
}

// nightlyOnce is one hourly check. The backup and the housekeeping are due on their own: Back
// Up Now's backups don't count as nightly ones, a failed try of any kind makes a backup due
// again however new the last good one is (a failed repair doesn't), and housekeeping runs once a day (and when
// the server starts) whether or not a backup was due.
func nightlyOnce(a *App) {
	a.checkMainSpace()
	if nightlyBackupDue(a.Config.BackupDir) || a.BackupStatus(mainBackups).Failure != nil {
		switch p, err := RunBackup(a); {
		case errors.Is(err, errBackupRunning):
			slog.Info("nightly backup skipped: a backup is already running")
		case err != nil:
			slog.Error("backup failed: " + err.Error())
		default:
			slog.Info("backup saved: " + p)
		}
		a.checkMainSpace()
	} else {
		a.mainFolder.Lock()
		a.repairMain()
		a.mainFolder.Unlock()
	}
	if !a.housekept.IsZero() && time.Since(a.housekept) < 24*time.Hour {
		return
	}
	set := a.Settings()
	if err := a.DB.Run(func(c *Conn) error { return dbPrune(c, set) }); err != nil {
		slog.Error("housekeeping failed: " + err.Error())
		return
	}
	a.housekept = time.Now()
}

// nightlyBackupDue: the newest nightly backup is more than a day old, or there's none.
func nightlyBackupDue(dir string) bool {
	s := backupsIn(dir, &nightlyBackups)
	if len(s) == 0 {
		return true
	}
	info := s[len(s)-1].info
	return info == nil || time.Since(info.ModTime()) > 24*time.Hour
}

// StageRestore stages a backup to be restored at the next start. Works on a copy, never the
// backup itself. The backup's files (its `blobs/` folder) are put in place now (restoreFiles). It
// gives a line for each uploaded file the backup records that isn't good in the live data after
// that, which doesn't stop the restore.
func StageRestore(config *Config, backup string) (missing []string, err error) {
	if info, err := os.Stat(backup); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("there's no backup at %s", backup)
	}
	if err := ensureDir(config.Data); err != nil {
		return nil, err
	}
	tmp := filepath.Join(config.Data, "restore.partial")
	_ = removeFile(tmp)
	if err := copyFile(backup, tmp, false); err != nil {
		return nil, err
	}
	if err := dbPrepareRestore(tmp); err != nil {
		_ = removeFile(tmp)
		return nil, err
	}
	files, err := dbStoredFiles(tmp)
	if err != nil {
		_ = removeFile(tmp)
		return nil, err
	}
	from, live := &Blobs{root: filepath.Join(filepath.Dir(backup), "blobs")}, &Blobs{root: filepath.Join(config.Data, "blobs")}
	failed := restoreFiles(from, live, files)
	var review fileReview
	for _, f := range files {
		if failed[f.hash] != nil {
			review.lost = append(review.lost, TroubledFile{Hash: f.hash, Size: f.size})
		}
	}
	if len(failed) > 0 {
		nameFiles(tmp, review)
	}
	for _, f := range review.lost {
		missing = append(missing, fileWords(f)+", "+string(f.Hash)+": "+failed[f.Hash].Error())
	}
	if err := renameFile(tmp, filepath.Join(config.Data, "restore.sqlite")); err != nil {
		return nil, err
	}
	return missing, syncDir(config.Data)
}

// applyPendingRestore puts a staged restore in place, keeping today's app releases; the old
// database is kept as `before-restore-<time>`.
func applyPendingRestore(config *Config) error {
	staged := filepath.Join(config.Data, "restore.sqlite")
	if !exists(staged) {
		return nil
	}
	dropped, err := dbKeepLiveReleases(staged, config.DBPath())
	if err != nil {
		return err
	}
	if len(dropped) > 0 {
		slog.Warn("restore: these releases were in the backup but stay unpublished: " + strings.Join(dropped, ", "))
	}
	if err := dbKeepBackupSettings(staged, config.DBPath()); err != nil {
		return err
	}
	if !exists(filepath.Join(config.Data, identityFile)) {
		// This may be a trial copy on another computer. It would look like the real server on the
		// network, with another key, so somebody has to turn Local Connections on here.
		if err := localForgetOn(staged); err != nil {
			return err
		}
	}
	if err := dbRetire(config.DBPath(), filepath.Join(config.Data, fmt.Sprintf("before-restore-%d", now()))); err != nil {
		return err
	}
	if err := renameFile(staged, config.DBPath()); err != nil {
		return err
	}
	if err := syncDir(config.Data); err != nil {
		return err
	}
	slog.Warn("restored a backup; devices will download everything again")
	return nil
}
