package server

// The admin page's Settings: limits and timings an admin can change while the server runs.
// Each value is, in order: what was saved on the page (server_settings, db_settings.go), the
// server's setup (its environment variables, Config), or the built-in default.
//
// Everything reads them through App.Settings, a snapshot cached for settingsFresh that a save
// drops at once, so a hot path (an upload, a push) doesn't read the database for them. Never
// call App.Settings inside DB.Run: it takes the database lock itself.
//
// The Rust server doesn't have this table; under it the environment variables alone count.

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type settingID int

const (
	setQuota settingID = iota
	setMaxUpload
	setBackupKeep
	setServiceHours
	setStaleDays
	setActivityDays
	setDeviceDays
	setUpdateCheck
	numSettings
)

const mib = 1024 * 1024

type settingUnit int

const (
	unitMB settingUnit = iota
	unitBackups
	unitHours
	unitDays
	unitOnOff // 1 is on, 0 is off
)

// settingDef is one setting: its key (JSON and table), the name its errors start with, the
// words an activity line uses for it, its environment variable ("" when only the page sets
// it), its default and the range the page may save.
type settingDef struct {
	key, name, words, env string
	def, min, max         int64
	// noLimit: 0 means no limit (and may be saved).
	noLimit bool
	unit    settingUnit
	// setup is the value from Config when the setting has an environment variable.
	setup func(c *Config) int64
}

var settingDefs = [numSettings]settingDef{
	setQuota: {key: "quota_mb", name: "Storage per account", words: "storage per account", env: "SYNC_QUOTA_MB",
		def: 20480, min: 1, max: 10 * 1024 * 1024, noLimit: true, unit: unitMB, setup: func(c *Config) int64 {
			if c.Quota == nil {
				return 0
			}
			return int64(*c.Quota / mib)
		}},
	setMaxUpload: {key: "max_upload_mb", name: "Largest upload", words: "the largest upload", env: "SYNC_MAX_UPLOAD_MB",
		def: 2048, min: 1, max: 100 * 1024, unit: unitMB, setup: func(c *Config) int64 { return int64(c.MaxUpload / mib) }},
	setBackupKeep: {key: "backup_keep", name: "Backups to keep", words: "how many backups are kept", env: "SYNC_BACKUP_KEEP",
		def: 7, min: 1, max: 90, unit: unitBackups, setup: func(c *Config) int64 { return int64(c.BackupKeep) }},
	setServiceHours: {key: "service_mode_hours", name: "Service Mode length", words: "how long Service Mode lasts",
		def: 3, min: 1, max: 12, unit: unitHours},
	setStaleDays: {key: "stale_days", name: "Old computers left out of Service Mode", words: "how long before Service Mode leaves out a computer",
		def: 30, min: 7, max: 365, unit: unitDays},
	setActivityDays: {key: "activity_days", name: "Activity kept", words: "how long activity is kept",
		def: 90, min: 7, max: 365, unit: unitDays},
	setDeviceDays: {key: "device_days", name: "Unused computers signed out", words: "how long before an unused computer is signed out",
		def: 180, min: 30, max: 730, unit: unitDays},
	setUpdateCheck: {key: "update_check", name: "Check for new server versions", words: "the check for new server versions", env: "SYNC_UPDATE_CHECK",
		def: 1, min: 0, max: 1, unit: unitOnOff, setup: func(c *Config) int64 {
			if c.UpdateCheck {
				return 1
			}
			return 0
		}},
}

// setupValue is the setting without a saved value: the environment variable's or the default.
func (d *settingDef) setupValue(c *Config) int64 {
	if d.setup != nil {
		return d.setup(c)
	}
	return d.def
}

// setupSource says where setupValue comes from.
func (d *settingDef) setupSource(c *Config) string {
	if d.env != "" && c.FromEnv[d.env] {
		return "env"
	}
	return "default"
}

func (d *settingDef) allowed(v int64) bool {
	return (d.noLimit && v == 0) || (v >= d.min && v <= d.max)
}

// thousands writes n with commas: 10240 → "10,240".
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	if n < 0 {
		return "-" + thousands(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// valueWords is a value as the page and activity lines say it: "No limit", "10 GB", "500 MB",
// "7 backups", "3 hours", "90 days", "On".
func (d *settingDef) valueWords(v int64) string {
	switch d.unit {
	case unitMB:
		switch {
		case d.noLimit && v == 0:
			return "No limit"
		case v >= 1024 && v%1024 == 0:
			return thousands(v/1024) + " GB"
		}
		return thousands(v) + " MB"
	case unitBackups:
		return plural(v, "backup", "backups")
	case unitHours:
		return plural(v, "hour", "hours")
	case unitOnOff:
		if v == 0 {
			return "Off"
		}
		return "On"
	}
	return plural(v, "day", "days")
}

// rangeError is the answer to a value outside the setting's range.
func (d *settingDef) rangeError() *APIError {
	var text string
	switch d.unit {
	case unitMB:
		text = "from " + d.valueWords(d.min) + " to " + d.valueWords(d.max)
	case unitOnOff:
		text = "1 for on or 0 for off"
	default:
		many := map[settingUnit]string{unitBackups: "", unitHours: " hours", unitDays: " days"}[d.unit]
		text = fmt.Sprintf("a whole number from %s to %s%s", thousands(d.min), thousands(d.max), many)
	}
	if d.noLimit {
		text += ", or No limit"
	}
	return apiErr(http.StatusBadRequest, d.name+" must be "+text+".")
}

// Settings is a snapshot of every setting's current value.
type Settings struct {
	vals  [numSettings]int64
	saved [numSettings]*savedSetting
}

// Quota is storage per account in bytes, or nil for no limit.
func (s *Settings) Quota() *uint64 {
	v := s.vals[setQuota]
	if v <= 0 {
		return nil
	}
	q := uint64(v) * mib
	return &q
}

// MaxUpload is the largest single file in bytes.
func (s *Settings) MaxUpload() uint64 { return uint64(max(s.vals[setMaxUpload], 0)) * mib }

// BackupKeep is how many nightly backups are kept.
func (s *Settings) BackupKeep() int { return int(max(s.vals[setBackupKeep], 1)) }

// ServiceModeSeconds is how long Service Mode lasts unless the admin ends it first, so a
// forgotten one never stops updates for good. A change applies to the next start.
func (s *Settings) ServiceModeSeconds() int64 { return s.vals[setServiceHours] * 3600 }

// StaleSeconds: computers not seen for this long are left out of Service Mode, so a retired
// laptop that's still signed in doesn't keep the page from ever saying Ready for Service.
func (s *Settings) StaleSeconds() int64 { return s.vals[setStaleDays] * day }

// ActivitySeconds is how long activity_events keeps an event.
func (s *Settings) ActivitySeconds() int64 { return s.vals[setActivityDays] * day }

// DeviceSeconds: a computer not heard from for this long is signed out (its device is deleted).
func (s *Settings) DeviceSeconds() int64 { return s.vals[setDeviceDays] * day }

// UpdateCheck is whether the server looks for a newer version of itself.
func (s *Settings) UpdateCheck() bool { return s.vals[setUpdateCheck] != 0 }

// settingsFrom is the settings over a server's setup, given what was saved. A saved value
// outside its range (a hand edit) is ignored.
func settingsFrom(c *Config, saved map[string]savedSetting) *Settings {
	s := &Settings{}
	for id := range numSettings {
		d := &settingDefs[id]
		s.vals[id] = d.setupValue(c)
		if v, ok := saved[d.key]; ok && d.allowed(v.Value) {
			s.vals[id], s.saved[id] = v.Value, &v
		}
	}
	return s
}

// settingsLoad reads the settings inside the caller's DB.Run.
func settingsLoad(c *Conn, cfg *Config) (*Settings, error) {
	saved, err := settingsSaved(c)
	if err != nil {
		return nil, err
	}
	return settingsFrom(cfg, saved), nil
}

// settingsFresh is how long a snapshot is used before it's read again. A save on this server
// drops it at once; this only bounds how stale it can get otherwise.
const settingsFresh = 30 * time.Second

type settingsCache struct {
	mu  sync.Mutex
	cur *Settings
	at  time.Time
	// gen counts saves, so a read that started before a save doesn't put its older snapshot back.
	gen uint64
}

// Settings is the current settings. It reads the database at most once per settingsFresh
// (or after a save). If that read fails it logs it and goes on with the last snapshot, or the
// server's setup when there's none.
func (a *App) Settings() *Settings {
	sc := &a.settings
	sc.mu.Lock()
	if sc.cur != nil && time.Since(sc.at) < settingsFresh {
		defer sc.mu.Unlock()
		return sc.cur
	}
	gen := sc.gen
	sc.mu.Unlock()
	var s *Settings
	err := a.DB.Run(func(c *Conn) (err error) { s, err = settingsLoad(c, a.Config); return })
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if err != nil {
		slog.Error("reading the saved settings failed: " + err.Error())
		if sc.cur != nil {
			return sc.cur
		}
		return settingsFrom(a.Config, nil)
	}
	if sc.gen == gen {
		sc.cur, sc.at = s, time.Now()
	}
	return s
}

// dropSettings makes the next App.Settings read the database.
func (a *App) dropSettings() {
	a.settings.mu.Lock()
	a.settings.gen++
	a.settings.cur = nil
	a.settings.mu.Unlock()
}

// ------------------------------------------------------------------ routes

// SettingInfo is one setting on the Settings page. Source is "saved" (set on the page), "env"
// (from the server's setup file) or "default"; Setup is the value without a saved one, and
// SetupSource says where Setup comes from ("env" or "default"), also when a value is saved.
// ValueWords and SetupWords are Value and Setup as the page shows them ("10 GB", "No limit").
type SettingInfo struct {
	Value       int64  `json:"value"`
	ValueWords  string `json:"value_words"`
	Source      string `json:"source"`
	Setup       int64  `json:"setup"`
	SetupSource string `json:"setup_source"`
	SetupWords  string `json:"setup_words"`
	Default     int64  `json:"default"`
	Min         int64  `json:"min"`
	Max         int64  `json:"max"`
	NoLimit     bool   `json:"no_limit"`
	Env         string `json:"env,omitempty"`
	Updated     *int64 `json:"updated,omitempty"`
	UpdatedBy   string `json:"updated_by,omitempty"`
}

// StorageTotals is what accounts use now: every account's storage added up, and the most
// any one account without admin rights uses (the per-account limit applies to them).
type StorageTotals struct {
	Used     uint64 `json:"used"`
	Largest  uint64 `json:"largest"`
	Accounts int    `json:"accounts"`
}

type SettingsPage struct {
	Settings      map[string]SettingInfo `json:"settings"`
	Storage       StorageTotals          `json:"storage"`
	Backups       BackupsInfo            `json:"backups"`
	ServerVersion *ServerVersionInfo     `json:"server_version"`
}

// settingChange is one checked change: a new value, or clear.
type settingChange struct {
	id    settingID
	value int64
	clear bool
}

// settingByKey is the setting with this key.
func settingByKey(key string) (settingID, error) {
	id := slices.IndexFunc(settingDefs[:], func(d settingDef) bool { return d.key == key })
	if id < 0 {
		return 0, apiErr(http.StatusBadRequest, "There's no setting called \""+key+"\".")
	}
	return settingID(id), nil
}

// settingsChanges reads a save's body, `{"<key>": n, …, "clear": ["<key>", …]}`: the settings
// given get that value, the ones named in clear lose their saved value and go back to the
// setup file's or the default. Every key must be a setting's, every value a whole number in
// its range, and no setting both given and cleared. Settings are checked in settingDefs'
// order, so one bad value always gives the same answer.
func settingsChanges(body map[string]Value) ([]settingChange, error) {
	var clear []string
	if v, ok := body["clear"]; ok {
		if err := fromValue(v.V, &clear); err != nil {
			return nil, apiErr(http.StatusBadRequest, "The request isn't in the expected form: clear: "+err.Error())
		}
	}
	keys := make([]string, 0, len(body))
	for key := range body {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range append(keys, clear...) {
		if _, err := settingByKey(key); err != nil && key != "clear" {
			return nil, err
		}
	}
	var out []settingChange
	for id := range numSettings {
		d := &settingDefs[id]
		raw, given := body[d.key]
		if given {
			var v int64
			if err := fromValue(raw.V, &v); err != nil {
				return nil, apiErr(http.StatusBadRequest, "The request isn't in the expected form: "+d.key+": "+err.Error())
			}
			if !d.allowed(v) {
				return nil, d.rangeError()
			}
			out = append(out, settingChange{id: id, value: v})
		}
		if slices.Contains(clear, d.key) {
			if given {
				return nil, apiErr(http.StatusBadRequest, d.name+" can't be changed and cleared at once.")
			}
			out = append(out, settingChange{id: id, clear: true})
		}
	}
	return out, nil
}

func adminSettings(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	return writeSettingsPage(a, w)
}

func adminSettingsSave(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	var body map[string]Value
	if err := decodeJSON(r, &body, RequestBytes); err != nil {
		return err
	}
	changes, err := settingsChanges(body)
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		err := a.DB.Run(func(c *Conn) error { return settingsSave(c, a.Config, changes, &s.User, now()) })
		a.dropSettings()
		if err != nil {
			return err
		}
		names := make([]string, len(changes))
		for i, ch := range changes {
			names[i] = settingDefs[ch.id].key
		}
		slog.Info("settings changed", slog.String("by", s.User.Email), slog.String("settings", strings.Join(names, ", ")))
		a.updateDue()
	}
	return writeSettingsPage(a, w)
}

// writeSettingsPage answers with every setting, storage use and the backups.
func writeSettingsPage(a *App, w http.ResponseWriter) error {
	backups := backupsInfo(a)
	return answerRead(a, w, serviceErr, func(c *Conn) (*SettingsPage, error) {
		page := &SettingsPage{Settings: map[string]SettingInfo{}, Backups: backups}
		set, err := settingsLoad(c, a.Config)
		if err != nil {
			return nil, err
		}
		for id := range numSettings {
			d := &settingDefs[id]
			setup := d.setupValue(a.Config)
			from := d.setupSource(a.Config)
			info := SettingInfo{Value: set.vals[id], ValueWords: d.valueWords(set.vals[id]), Source: from,
				Setup: setup, SetupSource: from, SetupWords: d.valueWords(setup), Default: d.def, Min: d.min, Max: d.max, NoLimit: d.noLimit, Env: d.env}
			if saved := set.saved[id]; saved != nil {
				info.Source, info.Updated, info.UpdatedBy = "saved", &saved.Updated, saved.UpdatedBy
			}
			page.Settings[d.key] = info
		}
		if page.ServerVersion, err = serverVersionInfo(c, set); err != nil {
			return nil, err
		}
		page.Storage, err = accountsStorageTotals(c)
		return page, err
	})
}
