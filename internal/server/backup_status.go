package server

// Whether backups are working, for the admin page: when the last good one was made and, while
// they fail, why, since when and how many tries in a row.
//
// Each place backups go has its own status, saved in the database. The newest is also held in
// memory, so a full disk that stops it from being saved can't hide the failure. The saved one
// is read each time when it can be, because `suite-sync backup` is its own process.

import (
	"log/slog"
	"sync"
)

// backupPlace names somewhere backups are kept.
type backupPlace string

// mainBackups is the backup folder.
const mainBackups backupPlace = "main"

var backupPlaces = []backupPlace{mainBackups, secondCopyBackups}

// BackupStatus is how backups to one place are going. LastGood is when the newest complete
// backup was made (null: none since the server started keeping this). Failure is null unless
// the newest try failed.
type BackupStatus struct {
	LastGood *int64         `json:"last_good"`
	Failure  *BackupFailure `json:"failure"`
}

// BackupFailure is a run of failed tries: when it began, how many so far, and why the newest
// one failed.
type BackupFailure struct {
	Since  int64  `json:"since"`
	Tries  int64  `json:"tries"`
	Reason string `json:"reason"`
}

// backupStatuses holds the newest status of each place. unsaved marks one the database
// doesn't have yet.
type backupStatuses struct {
	mu     sync.Mutex
	latest map[backupPlace]heldStatus
}

type heldStatus struct {
	BackupStatus
	unsaved bool
}

// current is a place's status: the saved one, or the one in memory when that's newer or the
// saved one can't be read. The caller holds mu.
func (s *backupStatuses) current(db *DB, place backupPlace) BackupStatus {
	held := s.latest[place]
	if held.unsaved {
		return held.BackupStatus
	}
	var saved BackupStatus
	if err := db.Run(func(c *Conn) (err error) { saved, err = backupStatusLoad(c, place); return }); err != nil {
		slog.Error("reading the backup status failed: " + err.Error())
		return held.BackupStatus
	}
	return saved
}

// set keeps a place's new status in memory and saves it. The caller holds mu.
func (s *backupStatuses) set(db *DB, place backupPlace, next BackupStatus, file string) {
	err := db.Run(func(c *Conn) error { return backupStatusSave(c, now(), place, next, file) })
	if err != nil {
		slog.Error("saving the backup status failed: " + err.Error())
	}
	if s.latest == nil {
		s.latest = map[backupPlace]heldStatus{}
	}
	s.latest[place] = heldStatus{next, err != nil}
}

// forget drops what memory holds about a place, once the database has let go of it.
func (s *backupStatuses) forget(place backupPlace) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.latest, place)
}

// BackupStatus is how backups to a place are going now.
func (a *App) BackupStatus(place backupPlace) BackupStatus {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	return a.backupStatus.current(a.DB, place)
}

// backupWorked notes a complete backup, named file, made at time made.
func (a *App) backupWorked(place backupPlace, file string, made int64) {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	a.backupStatus.set(a.DB, place, BackupStatus{LastGood: &made}, file)
}

// backupFailed notes a Failed Backup and why it failed.
func (a *App) backupFailed(place backupPlace, reason error) {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	next := a.backupStatus.current(a.DB, place)
	failure := BackupFailure{Since: now()}
	if next.Failure != nil {
		failure = *next.Failure
	}
	failure.Tries++
	failure.Reason = reason.Error()
	next.Failure = &failure
	a.backupStatus.set(a.DB, place, next, "")
}
