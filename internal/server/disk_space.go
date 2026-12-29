package server

// Whether each backup disk has room for the next backup. Low space is a warning for the admin,
// not a Failed Backup.
//
// Each folder is measured by the job that writes to it: the backup folder by the hourly check,
// the Second Copy's by its own copying, through the folder it opened and only with this server's
// marker in it. Nobody else looks there, because a network drive that's gone can hang. When
// something can't be read there's no warning, rather than a false one.

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

// leastRoom is the least free space a backup disk should have.
const leastRoom = 1_000_000_000

// SpaceWarning says a disk has less free than the next backup needs. Shared: the backup folder
// and the Second Copy are both on that disk, and needed is for the two together.
type SpaceWarning struct {
	Since  int64 `json:"since"`
	Needed int64 `json:"needed"`
	Free   int64 `json:"free"`
	Shared bool  `json:"shared"`
}

// spaceMeasure is what the newest look at a place's folder found. need is what the next backup
// writes there, before the margin. An empty folder means the place isn't used.
type spaceMeasure struct {
	folder      string
	disk        string // "" when not known
	free, total int64
	need        int64
}

// sharesRoom: both folders fill the same free space. Partitions of one disk have the same disk
// name, but not the same size.
func (m *spaceMeasure) sharesRoom(o *spaceMeasure) bool {
	return m.disk != "" && m.disk == o.disk && m.total == o.total
}

// lowSpaceRecord is when a warning began. It outlives a restart and a check that couldn't
// measure, so one warning isn't taken for two. together: the folder's own backup would fit, but
// not with the other place's on the same disk.
type lowSpaceRecord struct {
	folder   string
	since    int64
	together bool
}

type heldRecord struct {
	*lowSpaceRecord
	unsaved bool
}

// diskSpace holds the newest measures and warnings. A place that couldn't be measured has
// neither. held has the records a full disk kept from being saved.
type diskSpace struct {
	mu       sync.Mutex
	measured map[backupPlace]*spaceMeasure
	low      map[backupPlace]*SpaceWarning
	held     map[backupPlace]heldRecord
}

// withMargin is the room to want for a backup of this many bytes.
func withMargin(need int64) int64 { return max(need+need/10, leastRoom) }

// lowSpace is the warning for each place, null where there's none.
func (a *App) lowSpace() map[backupPlace]*SpaceWarning {
	a.space.mu.Lock()
	defer a.space.mu.Unlock()
	out := map[backupPlace]*SpaceWarning{}
	for _, place := range backupPlaces {
		out[place] = a.space.low[place]
	}
	return out
}

// spaceMeasured notes a new look at a place's folder (nil: it couldn't be measured) and judges
// both places by it.
func (a *App) spaceMeasured(place backupPlace, m *spaceMeasure) {
	s := &a.space
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.measured == nil {
		s.measured, s.low, s.held = map[backupPlace]*spaceMeasure{}, map[backupPlace]*SpaceWarning{}, map[backupPlace]heldRecord{}
	}
	s.measured[place] = m
	for _, p := range backupPlaces {
		var other *spaceMeasure
		for _, o := range backupPlaces {
			if o != p {
				other = s.measured[o]
			}
		}
		if p != place && s.measured[p] != nil && m != nil && m.sharesRoom(s.measured[p]) {
			s.measured[p].free = m.free
		}
		s.judge(a.DB, p, s.measured[p], other)
	}
	a.emails.look()
}

// spaceNow is a place's warning and the folder it's about. room: the disk was measured and has
// enough. A place that couldn't be measured has neither.
type spaceNow struct {
	warning *SpaceWarning
	folder  string
	room    bool
}

func (a *App) spaceNow() map[backupPlace]spaceNow {
	s := &a.space
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[backupPlace]spaceNow{}
	for _, place := range backupPlaces {
		if m := s.measured[place]; m != nil {
			// A record without a warning is one that may still hold (judge).
			out[place] = spaceNow{s.low[place], m.folder, s.low[place] == nil && s.record(a.DB, place) == nil}
		}
	}
	return out
}

// judge sets a place's warning from its measure and the other place's. The caller holds mu.
func (s *diskSpace) judge(db *DB, place backupPlace, m, other *spaceMeasure) {
	delete(s.low, place)
	if m == nil {
		return // the record stays, for when it can be measured again
	}
	began := s.record(db, place)
	need, shared := m.need, other != nil && m.sharesRoom(other)
	if shared {
		need += other.need
	}
	switch needed := withMargin(need); {
	case m.folder != "" && m.free < needed:
		next := lowSpaceRecord{folder: m.folder, since: now(), together: m.free >= withMargin(m.need)}
		if began != nil && began.folder == m.folder {
			next.since = began.since
		}
		s.setRecord(db, place, began, &next)
		s.low[place] = &SpaceWarning{Since: next.since, Needed: needed, Free: m.free, Shared: shared}
	case m.folder != "" && began != nil && began.together && other == nil:
		// There may still be too little for both.
	default:
		s.setRecord(db, place, began, nil)
	}
}

// record is a place's record: the saved one, unless a newer one couldn't be saved.
func (s *diskSpace) record(db *DB, place backupPlace) *lowSpaceRecord {
	held := s.held[place]
	if held.unsaved {
		return held.lowSpaceRecord
	}
	var saved *lowSpaceRecord
	if err := db.Run(func(c *Conn) (err error) { saved, err = lowSpaceLoad(c, place); return }); err != nil {
		slog.Error("reading the disk space warning failed: " + err.Error())
		return held.lowSpaceRecord
	}
	return saved
}

func (s *diskSpace) setRecord(db *DB, place backupPlace, was, next *lowSpaceRecord) {
	same := was == next || was != nil && next != nil && *was == *next
	if same && !s.held[place].unsaved {
		s.held[place] = heldRecord{next, false}
		return
	}
	err := db.Run(func(c *Conn) error { return lowSpaceSave(c, place, next) })
	if err != nil {
		slog.Error("saving the disk space warning failed: " + err.Error())
	}
	s.held[place] = heldRecord{next, err != nil}
}

// ------------------------------------------------------------------ measuring

// checkMainSpace measures the backup folder's disk. There's no folder before the first backup.
func (a *App) checkMainSpace() {
	m, err := a.measureMain()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("couldn't check the backup folder's free space: " + err.Error())
	}
	a.spaceMeasured(mainBackups, m)
}

func (a *App) measureMain() (*spaceMeasure, error) {
	dir, err := os.Open(a.Config.BackupDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return a.measure(context.Background(), dir, &Blobs{root: filepath.Join(a.Config.BackupDir, "blobs")}, os.Stat, a.Blobs)
}

// checkSecondSpace measures the disk of the folder being copied to.
func (a *App) checkSecondSpace(c *copyFolder) {
	m, err := a.measureSecond(c)
	if err != nil && c.ctx.Err() == nil {
		slog.Warn("couldn't check the Second Copy folder's free space: " + err.Error())
	}
	a.secondSpaceMeasured(c.ctx, m)
}

// secondSpaceMeasured notes a look at the Second Copy's folder, unless the copy was ended because
// it isn't the folder any more.
func (a *App) secondSpaceMeasured(ctx context.Context, m *spaceMeasure) {
	a.secondCopy.mu.Lock()
	defer a.secondCopy.mu.Unlock()
	if ctx.Err() == nil {
		a.spaceMeasured(secondCopyBackups, m)
	}
}

func (a *App) measureSecond(c *copyFolder) (*spaceMeasure, error) {
	if err := c.mayWrite(); err != nil {
		return nil, err
	}
	dir, err := c.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return a.measure(c.ctx, dir, &Blobs{root: "blobs"}, c.stat, a.Blobs, c.main)
}

// measure is the free space where dir is, and what the next backup writes there: the database
// and the files not in there yet. A file that no source has can't be copied, so it doesn't count.
func (a *App) measure(ctx context.Context, dir *os.File, there *Blobs, stat func(string) (fs.FileInfo, error), sources ...*Blobs) (*spaceMeasure, error) {
	folder := filepath.Clean(dir.Name())
	m := &spaceMeasure{folder: folder}
	var err error
	if m.free, m.total, err = freeSpace(dir); err != nil {
		return nil, err
	}
	if m.total <= 0 || m.free < 0 {
		return nil, errors.New("the drive doesn't say how large it is")
	}
	m.disk, _ = diskOf(folder)
	var files []storedFile
	if err := a.DB.Run(func(c *Conn) (err error) { m.need, files, err = backupContents(c); return }); err != nil {
		return nil, err
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := stat(there.Path(f.hash))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err == nil && info.Mode().IsRegular() && info.Size() == f.size {
			continue
		}
		for _, from := range sources {
			if from.hasFile(f) {
				m.need += f.size
				break
			}
		}
	}
	return m, nil
}

// freeSpace is the room this server's own user can fill where dir is, and the size of the whole
// (disk_space_*.go). A variable for the tests, which can't fill a disk.
var freeSpace = folderSpace
