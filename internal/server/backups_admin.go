package server

// The Settings page's Backups card: the backups in the backup folder, Back Up Now (the nightly
// job's own runBackup, one at a time, as a manual backup with its own name and its own five
// kept, so it never pushes a nightly backup out) and downloading one. Restoring stays on the
// command line (`suite-sync restore <file>`), because it takes a restart.
//
// A download is the whole database, password hashes included, so only an admin signed in on
// the admin page gets one, and only a file the list has, matched by its exact name: nothing
// from the address is ever joined to a path.

import (
	"cmp"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// BackupFile is one backup database in the backup folder. Created is its file time; Manual
// marks Back Up Now's. Check is "good", "damaged" or "not_checked" (backup_check.go).
type BackupFile struct {
	Name    string      `json:"name"`
	Size    int64       `json:"size"`
	Created int64       `json:"created"`
	Manual  bool        `json:"manual"`
	Check   checkResult `json:"check"`
	mtime   int64       // nanoseconds, so backups made in the same second still sort newest first
}

// BackupsInfo is the backup folder, its backups (newest first), whether one is running and
// whether they work.
type BackupsInfo struct {
	Folder  string       `json:"folder"`
	Files   []BackupFile `json:"files"`
	Running bool         `json:"running"`
	// Checking is true while the weekly check rereads the files.
	Checking bool `json:"checking"`
	// Status is how backups are going, by place.
	Status     map[backupPlace]BackupStatus `json:"status"`
	SecondCopy SecondCopyInfo               `json:"second_copy"`
	// LowSpace is the places whose disk is too full for the next backup, null for the others.
	LowSpace map[backupPlace]*SpaceWarning `json:"low_space"`
	// SafetyCopies aren't Backups: they hold no uploaded files (safety_copy.go). Newest first.
	SafetyCopies []SafetyCopy `json:"safety_copies"`
}

// BackupMade is Back Up Now's answer: the new backup and the list after it.
type BackupMade struct {
	Backup  BackupFile  `json:"backup"`
	Backups BackupsInfo `json:"backups"`
}

// backupFiles is every backup file in the folder, nightly and manual, newest first. Only plain
// files are listed (not links or folders), so a download only ever opens a file the server wrote.
func backupFiles(dir string) []BackupFile {
	out := []BackupFile{}
	for _, k := range backupKinds {
		for _, s := range backupsIn(dir, k) {
			info, err := os.Lstat(s.path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			out = append(out, BackupFile{Name: info.Name(), Size: info.Size(), Created: info.ModTime().Unix(), Manual: k.manual, mtime: info.ModTime().UnixNano()})
		}
	}
	slices.SortStableFunc(out, func(a, b BackupFile) int {
		return cmp.Or(cmp.Compare(b.mtime, a.mtime), strings.Compare(b.Name, a.Name))
	})
	return out
}

const (
	noSuchBackup  = "There's no backup with that name. Reload the page to see the backups there are now."
	backupRunning = "A backup is already running. Wait a minute for it to finish, then reload the list."
)

func backupsInfo(a *App) BackupsInfo {
	status := map[backupPlace]BackupStatus{}
	for _, place := range backupPlaces {
		s := a.BackupStatus(place)
		s.Failure = s.trouble() // the page shows either
		status[place] = s
	}
	files := backupFiles(a.Config.BackupDir)
	for i := range files {
		files[i].Check = status[mainBackups].backupCheck(files[i].Name)
	}
	return BackupsInfo{Folder: a.Config.BackupDir, Files: files, Running: a.backingUp.Load(), Checking: a.checking.Load(), Status: status, SecondCopy: secondCopyInfo(a), LowSpace: a.lowSpace(), SafetyCopies: safetyCopies(a.Config.DBPath())}
}

func adminBackups(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, backupsInfo(a))
	return nil
}

// adminBackupNow takes a backup now, as the nightly job does, and answers when it's done. The
// admin sees why it failed, to test a fix at once.
func adminBackupNow(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	path, err := runBackup(a, &manualBackups)
	if errors.Is(err, errBackupRunning) {
		return apiErr(http.StatusConflict, backupRunning)
	}
	a.checkMainSpace()
	if err != nil {
		slog.Error("backup failed: " + err.Error())
		return apiErr(http.StatusInternalServerError, "The backup failed: "+err.Error())
	}
	made := BackupFile{Name: filepath.Base(path), Manual: true, Check: backupGood}
	if info, err := os.Stat(path); err == nil {
		made.Size, made.Created = info.Size(), info.ModTime().Unix()
	}
	if err := a.DB.Run(func(c *Conn) error {
		return activityRecord(c, now(), storedBackupNow, s.User.ID, activityDetail{By: s.User.Name, File: made.Name, Bytes: made.Size})
	}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, BackupMade{Backup: made, Backups: backupsInfo(a)})
	return nil
}

// adminBackupDownload sends one backup database. The name must be one the list has, exactly.
// A HEAD request isn't recorded as a download.
func adminBackupDownload(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	name := r.PathValue("name")
	files := backupFiles(a.Config.BackupDir)
	i := slices.IndexFunc(files, func(f BackupFile) bool { return f.Name == name })
	if i < 0 {
		return apiErr(http.StatusNotFound, noSuchBackup)
	}
	f, err := os.Open(filepath.Join(a.Config.BackupDir, files[i].Name))
	if err != nil {
		return apiErr(http.StatusNotFound, noSuchBackup)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return apiErr(http.StatusNotFound, noSuchBackup)
	}
	if r.Method != http.MethodHead {
		if err := a.DB.Run(func(c *Conn) error {
			return activityRecord(c, now(), storedBackupDownload, s.User.ID, activityDetail{By: s.User.Name, File: files[i].Name, Bytes: info.Size()})
		}); err != nil {
			return err
		}
	}
	h := w.Header()
	h.Set("Content-Type", "application/vnd.sqlite3")
	fileName := files[i].Name
	if !visibleASCII(fileName) || strings.ContainsAny(fileName, `"\`) {
		fileName = "sync-backup.sqlite"
	}
	h.Set("Content-Disposition", `attachment; filename="`+fileName+`"`)
	h.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, f)
	}
	return nil
}
