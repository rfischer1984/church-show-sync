package server

// Whether backups are working, for the admin page: when the last good one was made and, while
// they fail, why, since when and how many tries in a row. Also what the weekly check
// (backup_check.go) found, and the uploaded files that have no good copy left.
//
// Each place backups go has its own status, saved in the database. The newest is also held in
// memory, so a full disk that stops it from being saved can't hide the failure. The saved one
// is read each time when it can be, because `suite-sync backup` is its own process.

import (
	"cmp"
	"log/slog"
	"maps"
	"slices"
	"sync"
)

// backupPlace names somewhere backups are kept.
type backupPlace string

// mainBackups is the backup folder.
const mainBackups backupPlace = "main"

var backupPlaces = []backupPlace{mainBackups, secondCopyBackups}

// placeWords is what admins read about a place: is starts a sentence that ends with "failing" or
// "working again", lastGood and disk go with a time and a size, and fix is what to do.
type placeWords struct {
	is, started, lastGood, fix, disk, next, cantRepair string
}

var wordsFor = map[backupPlace]placeWords{
	mainBackups: {
		is: "Backups are", started: "Backups started failing", lastGood: "Last good backup: ",
		fix:  "Fix the cause, then press Back Up Now on the admin page to check. The server also tries again every hour.",
		disk: "The backup disk", next: "the next backup needs",
		cantRepair: "a file couldn't be put back in the backup folder",
	},
	secondCopyBackups: {
		is: "The Second Copy is", started: "The Second Copy started failing", lastGood: "Last good Second Copy: ",
		fix:  "Check that the drive is connected and has room. The server tries again every hour.",
		disk: "The Second Copy disk", next: "the next copy needs",
		cantRepair: "a file couldn't be put back in the Second Copy",
	},
}

// BackupStatus is how backups to one place are going. LastGood is when the newest complete
// backup was made (null: none since the server started keeping this). Failure is null unless
// the newest try failed.
type BackupStatus struct {
	LastGood *int64         `json:"last_good"`
	Failure  *BackupFailure `json:"failure"`
	// Repair is null unless files couldn't be put back in the folder. Good backups don't end it.
	Repair *RepairFailure `json:"repair"`
	// LastCheck is when every backed-up file was last reread (the weekly check).
	LastCheck *int64 `json:"last_check"`
	// Lost are the Lost Files, and BackupOnly the files gone or damaged in the live data that
	// the backup folder has a good copy of. Both stay until a backup or check finds them good.
	// Only the main place has them.
	Lost       []TroubledFile `json:"lost"`
	BackupOnly []TroubledFile `json:"backup_only"`
	// Damaged are other files the weekly check found damaged in the backup folder and that
	// aren't replaced yet.
	Damaged []BlobHash `json:"damaged"`
	// Checked is how each backup came out of its newest check, by file name. One it doesn't
	// have is Not Checked.
	Checked map[string]checkResult `json:"checked"`
}

// TroubledFile is an uploaded file with no good copy in the live data. Damaged: it's there but
// damaged, not gone. Name (when it may be shown) and Where are what an admin knows it by.
type TroubledFile struct {
	Hash    BlobHash `json:"hash"`
	Size    int64    `json:"size"`
	Name    string   `json:"name"`
	Where   string   `json:"where"`
	Damaged bool     `json:"damaged"`
	// Searching: the Second Copy hasn't been looked in yet, so it may not be lost.
	Searching bool `json:"searching"`
	// Unchecked: the Second Copy couldn't be looked in, so it may still have the file.
	Unchecked bool `json:"unchecked"`
}

// doubtful is every file known to be damaged somewhere, which its size may not show.
func (s BackupStatus) doubtful() hashSet {
	out := newHashSet(s.Damaged...)
	for _, list := range [][]TroubledFile{s.Lost, s.BackupOnly} {
		for _, f := range list {
			out[f.Hash] = true
		}
	}
	return out
}

// backupCheck is how the backup named file came out of its newest check.
func (s BackupStatus) backupCheck(file string) checkResult {
	return cmp.Or(s.Checked[file], backupNotChecked)
}

// reviewed puts in what was found out about the files. doubtful are the files known to be
// damaged before it; those it didn't look at stay so. search: there's a Second Copy that may
// have the lost ones. One already looked for stays as it was while it's looked for again.
func (s *BackupStatus) reviewed(r fileReview, doubtful hashSet, search bool) {
	known := map[BlobHash]TroubledFile{}
	for _, f := range s.Lost {
		if !f.Searching {
			known[f.Hash] = f
		}
	}
	s.Lost, s.BackupOnly = slices.Clone(r.lost), r.backupOnly
	for i := range s.Lost {
		was, looked := known[s.Lost[i].Hash]
		s.Lost[i].Searching, s.Lost[i].Unchecked = search && !looked, search && was.Unchecked
	}
	s.Damaged = slices.DeleteFunc(doubtful.sorted(), func(h BlobHash) bool { return r.looked[h] })
	lost := hashSet{}
	for _, f := range r.lost {
		lost[f.Hash] = true
	}
	s.repaired(func(file string) bool { return r.looked[BlobHash(file)] && !lost[BlobHash(file)] })
}

// BackupFailure is a run of failed tries: when it began, how many so far, and why the newest
// one failed.
type BackupFailure struct {
	Since  int64  `json:"since"`
	Tries  int64  `json:"tries"`
	Reason string `json:"reason"`
}

// RepairFailure is a run of failed tries to put good copies back in a backup folder. Files are the
// ones that are left: hashes of uploaded files, and names of backups.
type RepairFailure struct {
	BackupFailure
	Files []string `json:"files"`
}

// again is one more failed try, also the first one.
func (f BackupFailure) again(reason error) BackupFailure {
	if f.Tries == 0 {
		f.Since = now()
	}
	f.Tries++
	f.Reason = reason.Error()
	return f
}

// trouble is what an admin is warned of: backups that fail, or else repairs that do.
func (s BackupStatus) trouble() *BackupFailure {
	if s.Failure == nil && s.Repair != nil {
		return &s.Repair.BackupFailure
	}
	return s.Failure
}

// repaired takes files off the ones to repair, and ends the failure with the last one.
func (s *BackupStatus) repaired(done func(file string) bool) {
	if s.Repair == nil {
		return
	}
	next := *s.Repair
	if next.Files = slices.DeleteFunc(slices.Clone(next.Files), done); len(next.Files) > 0 {
		s.Repair = &next
	} else {
		s.Repair = nil
	}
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
	s := a.backupStatus.current(a.DB, place)
	// The admin page gets empty lists, never null.
	s.Lost = append([]TroubledFile{}, s.Lost...)
	s.BackupOnly = append([]TroubledFile{}, s.BackupOnly...)
	s.Damaged = append([]BlobHash{}, s.Damaged...)
	return s
}

// backupWorked notes a complete backup, named file, made at time made, and what it found out
// about the files.
func (a *App) backupWorked(place backupPlace, file string, made int64, review fileReview) {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	next := a.backupStatus.current(a.DB, place)
	next.LastGood, next.Failure = &made, nil
	next.reviewed(review, next.doubtful(), place == mainBackups && a.hasSecondCopy())
	checked := map[string]checkResult{file: backupGood}
	for name, check := range next.Checked {
		if name != file {
			checked[name] = check
		}
	}
	next.Checked = checked
	a.backupStatus.set(a.DB, place, next, file)
	a.emails.look()
}

// backupsChecked notes a finished weekly check: how each backup came out, the files found
// damaged and, when it could look at them all, how the newest backup's files are.
func (a *App) backupsChecked(place backupPlace, checked map[string]checkResult, damaged hashSet, review *fileReview) {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	next := a.backupStatus.current(a.DB, place)
	at := now()
	next.LastCheck, next.Checked = &at, checked
	if review != nil {
		next.reviewed(*review, damaged, place == mainBackups && a.hasSecondCopy())
	} else {
		next.Damaged = damaged.sorted()
	}
	a.backupStatus.set(a.DB, place, next, "")
	a.emails.look()
}

// backupFailed notes a Failed Backup and why it failed.
func (a *App) backupFailed(place backupPlace, reason error) {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	next := a.backupStatus.current(a.DB, place)
	var failure BackupFailure
	if next.Failure != nil {
		failure = *next.Failure
	}
	failure = failure.again(reason)
	next.Failure = &failure
	a.backupStatus.set(a.DB, place, next, "")
	a.emails.look()
}

// repairTry is how one try to put files back in a backup folder went. Files are named as in
// RepairFailure.
type repairTry struct {
	tried map[string]bool
	// failed are the ones that couldn't be written, and err why. The others that were tried are
	// in place, or nothing needs them.
	failed []string
	err    error
	// checked is what's known now about backups in the folder.
	checked map[string]checkResult
}

func (r *repairTry) fail(file string, err error) {
	r.failed, r.err = append(r.failed, file), err
}

// keepUntried is for a backup that couldn't be read: it may need the uploaded files that no other
// one does, so they stay on the list.
func (r *repairTry) keepUntried(had hashSet) {
	for file := range r.tried {
		if hash, err := ParseBlobHash(file); err == nil && !had[hash] {
			delete(r.tried, file)
		}
	}
}

// repairTried notes a try to put files back in a place's folder. A failed one is shown and
// emailed as a failed backup is, but never makes a new backup due.
func (a *App) repairTried(place backupPlace, r repairTry) {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	next := a.backupStatus.current(a.DB, place)
	if next.Repair == nil && len(r.failed) == 0 {
		return
	}
	var failure RepairFailure
	if next.Repair != nil {
		failure = *next.Repair
	}
	next.repaired(func(file string) bool { return r.tried[file] || slices.Contains(r.failed, file) })
	if len(r.failed) > 0 {
		failure.BackupFailure = failure.again(r.err)
		failure.Files = r.failed
		if next.Repair != nil {
			failure.Files = slices.Concat(next.Repair.Files, r.failed)
		}
		next.Repair = &failure
		slog.Error(wordsFor[place].cantRepair + ": " + r.err.Error())
	}
	next.Checked = maps.Clone(next.Checked)
	for name, check := range r.checked {
		if next.Checked[name] != "" {
			next.Checked[name] = check
		}
	}
	a.backupStatus.set(a.DB, place, next, "")
	a.emails.look()
}

// searchResult is how looking in the Second Copy for a lost file went.
type searchResult int

const (
	notSearched searchResult = iota
	// searchFound: it's in the main backup folder now.
	searchFound
	// searchLacks: the Second Copy has no good copy, or there's no Second Copy.
	searchLacks
	// searchCantLook: the Second Copy, or the file there, can't be opened.
	searchCantLook
	// searchCantSave: the main backup folder can't take what the Second Copy has.
	searchCantSave
)

// secondCopySearched notes how looking in the Second Copy for each lost file went. A file that was
// looked for once and wasn't there stays lost while the Second Copy can't be opened.
func (a *App) secondCopySearched(result func(BlobHash) searchResult) {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	next := a.backupStatus.current(a.DB, mainBackups)
	changed := false
	var lost []TroubledFile
	kept := slices.Clone(next.BackupOnly)
	for _, f := range next.Lost {
		was := f
		switch result(f.Hash) {
		case searchFound:
			f.Searching, f.Unchecked, changed = false, false, true
			kept = append(kept, f)
			continue
		case searchLacks:
			f.Searching, f.Unchecked = false, false
		case searchCantLook:
			f.Searching, f.Unchecked = false, f.Searching || f.Unchecked
		case searchCantSave:
			f.Searching, f.Unchecked = f.Searching || f.Unchecked, false
		}
		changed = changed || f != was
		lost = append(lost, f)
	}
	if changed {
		next.Lost, next.BackupOnly = lost, kept
		a.backupStatus.set(a.DB, mainBackups, next, "")
		a.emails.look()
	}
}

// everyFile is one search result for all the lost files.
func everyFile(r searchResult) func(BlobHash) searchResult {
	return func(BlobHash) searchResult { return r }
}

// doubt makes the next backup reread a file in the main backup folder that turned out damaged.
func (a *App) doubt(hash BlobHash) {
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	next := a.backupStatus.current(a.DB, mainBackups)
	if next.doubtful()[hash] {
		return
	}
	next.Damaged = append(slices.Clone(next.Damaged), hash)
	a.backupStatus.set(a.DB, mainBackups, next, "")
	a.emails.look()
}
