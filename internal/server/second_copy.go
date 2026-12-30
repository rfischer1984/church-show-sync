package server

// The Second Copy: the same backups in another folder, meant to be on a different disk such as a
// USB or network drive. An admin chooses the folder on the Settings page, or the setup file names
// it (SYNC_BACKUP_COPY_DIR).
//
// An unplugged drive can leave an empty folder in its place, and writing there would fill the
// main disk. So a chosen folder gets a small marker file with this server's own ID
// (secondCopyMarker), and nothing is ever written to a folder without it. The marker is written
// when an admin chooses the folder. A folder from the setup file has nobody to choose it, so it
// gets one by itself only once, and only on another disk than the live data. Otherwise it
// waits for an admin. The server never makes the folder itself.
//
// second_copy_run.go does the copying, and second_copy_check.go the weekly check.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// secondCopyBackups is the Second Copy's folder.
const secondCopyBackups backupPlace = "second_copy"

// secondCopyMarker is the file that says which server a folder is for.
const secondCopyMarker = "church-show-sync-second-copy.json"

type markerFile struct {
	Server string `json:"server"`
	About  string `json:"about"`
}

// secondCopySetting is the folder in use ("" when it's off) and where it comes from: "saved" on
// the page, "env" (the server's setup file) or "default" (off).
type secondCopySetting struct {
	Folder    string `json:"folder"`
	Source    string `json:"source"`
	Updated   *int64 `json:"updated,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
}

// SecondCopyInfo is the Second Copy as the Settings page shows it. Setup is the setup file's
// folder. SameDisk is true when the folder was last seen on the live data's disk.
type SecondCopyInfo struct {
	secondCopySetting
	Setup    string `json:"setup"`
	SameDisk bool   `json:"same_disk"`
	Running  bool   `json:"running"`
	// Checking is true while the weekly check rereads the files there.
	Checking bool `json:"checking"`
}

// SecondCopySave is a save's body. An empty folder turns the Second Copy off, and clear goes back
// to the setup file's. confirm is a yes to taking a folder that has another server's marker, or
// that has lost this one's.
type SecondCopySave struct {
	Folder  *string `json:"folder"`
	Clear   bool    `json:"clear" serde:"default"`
	Confirm bool    `json:"confirm" serde:"default"`
}

// secondCopy is the running server's side of it. mu covers the setting changing against a copy
// saving how it went, so an old folder's result never lands on a new one.
type secondCopy struct {
	mu        sync.Mutex
	stop      context.CancelFunc // ends the copy running now
	stopCheck context.CancelFunc // ends the weekly check running now
	sameDisk  bool
	runs      []*copyRun // usually one; a stuck one stays (second_copy_stuck.go)
	wake      chan struct{}
	ended     chan struct{} // a run ended
	// unusable is the names of main backups that can't be copied.
	unusable sync.Map
}

func newSecondCopy() *secondCopy {
	return &secondCopy{wake: make(chan struct{}, 1), ended: make(chan struct{}, 1)}
}

// due asks for a copy now instead of at the next hourly check.
func (s *secondCopy) due() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func secondCopyFromSetup(cfg *Config) secondCopySetting {
	if cfg.BackupCopyDir == "" {
		return secondCopySetting{Source: "default"}
	}
	return secondCopySetting{Folder: filepath.Clean(cfg.BackupCopyDir), Source: "env"}
}

// secondCopySetting is the setting now.
func (a *App) secondCopySetting() (set secondCopySetting, err error) {
	err = a.DB.Run(func(c *Conn) (err error) { set, err = secondCopyLoad(c, a.Config); return })
	return set, err
}

func secondCopyInfo(a *App) SecondCopyInfo {
	info := SecondCopyInfo{Setup: secondCopyFromSetup(a.Config).Folder}
	var err error
	if info.secondCopySetting, err = a.secondCopySetting(); err != nil {
		slog.Error("reading the Second Copy folder failed: " + err.Error())
	}
	// Never look at the folder here: a network drive that's gone could hold up the page.
	a.secondCopy.mu.Lock()
	defer a.secondCopy.mu.Unlock()
	info.SameDisk = info.Folder != "" && a.secondCopy.sameDisk
	info.Running = info.Folder != "" && (a.secondCopy.copying() || len(a.secondCopy.wake) > 0)
	info.Checking = info.Folder != "" && a.secondCopy.rereading()
	return info
}

func (a *App) hasSecondCopy() bool {
	set, err := a.secondCopySetting()
	return err == nil && set.Folder != ""
}

// ------------------------------------------------------------------ is it the right folder

// checkSecondFolder is the checks that need no marker: a folder that's there, apart from the
// live data and the main backups. Links are followed first.
func checkSecondFolder(cfg *Config, folder string) error {
	if !filepath.IsAbs(folder) {
		return errors.New("Type the folder's full path, such as " + exampleFolder + ".")
	}
	info, err := os.Stat(folder)
	if err != nil {
		tried, signInErr := signInToShare(cfg, folder)
		if signInErr != nil {
			return signInErr
		}
		if tried {
			info, err = os.Stat(folder)
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("There's no folder at " + folder + ". The server doesn't make it. If it's on a drive, connect the drive." + aboutFolder(folder))
	case err != nil:
		if more := aboutFolder(folder); more != "" {
			return fmt.Errorf("the server can't open the folder: %w.%s", err, more)
		}
		return fmt.Errorf("the server can't open the folder: %w", err)
	case !info.IsDir():
		return errors.New(folder + " isn't a folder.")
	}
	at, err := followed(folder)
	if err != nil {
		return err
	}
	for _, own := range []string{cfg.Data, cfg.BackupDir} {
		own, err := followed(own)
		if err != nil {
			return err
		}
		if within(at, own) || within(own, at) {
			return errors.New("The Second Copy can't be in the server's data folder or backup folder, or hold either of them. Choose a folder somewhere else.")
		}
	}
	return nil
}

// followed is a path with every link in it followed, also when its end doesn't exist yet.
func followed(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if up := filepath.Dir(path); errors.Is(err, fs.ErrNotExist) && up != path {
		up, err := followed(up)
		return filepath.Join(up, filepath.Base(path)), err
	}
	return real, err
}

// within reports whether path is dir or in it. It compares the folders themselves too, because
// one folder can have two names (upper and lower case, or mounted twice).
func within(path, dir string) bool {
	parent, err := os.Stat(dir)
	for {
		if path == dir {
			return true
		}
		if info, err2 := os.Stat(path); err == nil && err2 == nil && os.SameFile(info, parent) {
			return true
		}
		up := filepath.Dir(path)
		if up == path {
			return false
		}
		path = up
	}
}

// onDataDisk is whether the folder is on the live data's disk. known is false when the computer
// doesn't say.
func onDataDisk(cfg *Config, folder string) (same, known bool) {
	a, errA := diskOf(folder)
	b, errB := diskOf(cfg.Data)
	return errA == nil && errB == nil && a == b, errA == nil && errB == nil
}

// diskOf names the disk a folder is on (second_copy_disk_*.go). A variable for the tests, which
// have only one disk.
var diskOf = folderDisk

// readMarker is the ID in a folder's marker, "" when there's no marker. A marker that can't be
// understood counts as another server's.
func readMarker(folder *os.Root) (string, error) {
	b, err := folder.ReadFile(secondCopyMarker)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var m markerFile
	if json.Unmarshal(b, &m) != nil || m.Server == "" {
		return "unknown", nil
	}
	return m.Server, nil
}

func writeMarker(folder *os.Root, server string) error {
	b, err := json.Marshal(markerFile{Server: server, About: "Church Show Sync keeps a Second Copy of its backups here. Without this file it writes nothing to this folder."})
	if err != nil {
		return err
	}
	const part = secondCopyMarker + ".partial"
	defer func() { _ = folder.Remove(part) }()
	f, err := folder.Create(part)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := patiently(func() error { return folder.Rename(part, secondCopyMarker) }); err != nil {
		return err
	}
	return syncIn(folder, ".")
}

func (a *App) markerState(folder string) (server string, marked bool, err error) {
	err = a.DB.Run(func(c *Conn) (err error) {
		if server, err = serverID(c); err != nil {
			return err
		}
		marked, err = secondCopyMarked(c, folder)
		return err
	})
	return
}

// openSecondCopy opens the folder to copy into, once it's sure it's the right one. Everything
// is then written through what it opened, so a drive that's unplugged after this can't send
// the rest to the folder it was mounted on.
func (a *App) openSecondCopy(folder string) (*os.Root, string, error) {
	if err := checkSecondFolder(a.Config, folder); err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, "", err
	}
	server, err := a.readyMarker(root, folder)
	if err != nil {
		root.Close()
		return nil, "", err
	}
	return root, server, nil
}

// readyMarker makes sure the folder has this server's marker, and gives this server's ID. It
// writes the marker itself only for a folder from the setup file that never had one, on
// another disk than the live data.
func (a *App) readyMarker(root *os.Root, folder string) (string, error) {
	server, marked, err := a.markerState(folder)
	if err != nil {
		return "", err
	}
	found, err := readMarker(root)
	switch {
	case err != nil:
		return "", err
	case found != "" && found != server:
		return "", errors.New(folder + " is for another sync server, so nothing was written there. Choose another folder in Settings, or choose this one again to take it over.")
	case found == "" && marked:
		return "", errors.New(folder + " doesn't have this server's marker file, so nothing was written there. If it's on a drive, connect the drive. If this is a new drive, choose the folder again in Settings.")
	case marked:
		return server, nil
	}
	if found == "" {
		if same, known := onDataDisk(a.Config, folder); same || !known {
			return "", errors.New(folder + " seems to be on the same disk as the live data, so nothing was written there. If it's meant to be on a drive, connect the drive. To use it as it is, choose it in Settings.")
		}
	}
	// Noted first: if the server stops in between, an admin is asked instead.
	if err := a.DB.Run(func(c *Conn) error { return secondCopyMark(c, folder) }); err != nil {
		return "", err
	}
	if found == "" {
		return server, writeMarker(root, server)
	}
	return server, nil
}

// chooseSecondFolder puts this server's marker in a folder an admin chose.
func (a *App) chooseSecondFolder(folder string, confirm bool) error {
	if hasControl(folder) {
		return apiErr(http.StatusBadRequest, "The folder can't have line breaks or other control characters.")
	}
	if err := checkSecondFolder(a.Config, folder); err != nil {
		return apiErr(http.StatusBadRequest, err.Error())
	}
	cant := func(err error) error {
		return apiErr(http.StatusBadRequest, "The server can't use that folder: "+err.Error())
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return cant(err)
	}
	defer root.Close()
	server, marked, err := a.markerState(folder)
	if err != nil {
		return err
	}
	found, err := readMarker(root)
	switch {
	case err != nil:
		return cant(err)
	case confirm:
	case found != "" && found != server:
		return apiErr(http.StatusConflict, "Another sync server keeps its Second Copy in this folder. If you use it here, that server stops copying to it, and its oldest backups there are removed as new ones are made.")
	case found == "" && marked:
		return apiErr(http.StatusConflict, "This folder was set up before, but its marker file is gone. If it's on a drive, the drive may not be connected, and backups would fill the server's own disk. Use it only if this is a new or erased drive.")
	}
	if err := writeMarker(root, server); err != nil {
		return cant(err)
	}
	return nil
}

// ------------------------------------------------------------------ route

func adminSecondCopySave(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	var body SecondCopySave
	if err := decodeJSON(r, &body, RequestBytes); err != nil {
		return err
	}
	var folder *string // null goes back to the setup file's
	chosen := false
	use := ""
	switch {
	case body.Clear:
		use = secondCopyFromSetup(a.Config).Folder
	case body.Folder == nil:
		return apiErr(http.StatusBadRequest, "The request needs a folder.")
	default:
		if strings.TrimSpace(*body.Folder) != "" {
			use, chosen = filepath.Clean(*body.Folder), true
			if err := a.chooseSecondFolder(use, body.Confirm); err != nil {
				return err
			}
		}
		folder = &use
	}
	same := false
	if use != "" {
		same, _ = onDataDisk(a.Config, use)
	}
	if err := a.saveSecondCopy(folder, chosen, same, &s.User); err != nil {
		return err
	}
	a.secondCopy.due()
	slog.Info("Second Copy folder changed", slog.String("by", s.User.Email), slog.String("folder", folderWords(use)))
	writeJSON(w, http.StatusOK, backupsInfo(a))
	return nil
}

// saveSecondCopy saves the folder, and ends a copy still running to the old one.
func (a *App) saveSecondCopy(folder *string, marked, sameDisk bool, by *User) error {
	sc := a.secondCopy
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if err := a.DB.Run(func(c *Conn) error { return secondCopySave(c, a.Config, folder, marked, by, now()) }); err != nil {
		return err
	}
	if sc.stop != nil {
		sc.stop()
	}
	if sc.stopCheck != nil {
		sc.stopCheck()
	}
	sc.sameDisk = sameDisk
	a.backupStatus.forget(secondCopyBackups)
	a.spaceMeasured(secondCopyBackups, nil)
	return nil
}
