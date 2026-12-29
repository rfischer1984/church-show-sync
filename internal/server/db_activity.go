package server

// What the admin page's Sync Activity page reads (activity.go builds the page from it). Each
// source reads only what the server already keeps, newest first, at most n events in the
// filter's time range:
//
//   - library: personal library and shared folder changes from `records`. It keeps only each
//     item's latest state, so this is the last change of each item, grouped by computer, space
//     and minute. Personal libraries stay private: counts and generic kinds ("3 songs") only,
//     never item names or bodies. Shared folders: the folder's name, never what's in it.
//   - team: Team Library saves (team_service_versions), restores and other changes
//     (team_service_events) and comments (team_service_comments, never their text).
//   - signin: computers signing in (devices.created; only computers still signed in).
//   - release: app releases published.
//   - stored: activity_events, the Go server's own record of Service Mode starting and ending,
//     the admin signing out a computer, changing a setting, and backing up or downloading a
//     backup from the Settings page, and of backups starting to fail and working again.
//
// The SQL never selects a library item's body; only a shared folder's own name is read
// (folderName), from the share's copy of the folder.

import (
	"database/sql/driver"
	"encoding/json"
	"strconv"
	"strings"

	"modernc.org/sqlite"
)

// activityTable is a Go-only table (goOnlyTables): events the server has no other record of.
// detail is JSON, see activityDetail. It's pruned at night (dbPrune) to the Activity kept
// setting (90 days unless changed).
const activityTable = `CREATE TABLE IF NOT EXISTS activity_events(
             id INTEGER PRIMARY KEY, at INTEGER NOT NULL, kind TEXT NOT NULL, actor TEXT NOT NULL, detail TEXT NOT NULL);
         CREATE INDEX IF NOT EXISTS activity_events_at ON activity_events(at)`

// activityIndexes let the page read changes by time without touching item bodies: SQLite
// reads a row's columns in order, and modified_at and updated_at come after the body, so
// without them every read would walk each body's overflow pages. Each index covers its
// queries:
//
//   - records_modified: library changes by time (activityLibrary, activityFolders).
//   - records_device: one computer's library changes (the device filter, deviceLastSync).
//   - team_service_versions_updated: Team Library saves by time (activitySaves).
//   - team_service_versions_current: a show's current version's time (the Devices page's
//     Team Library status).
//
// Go-only too: the Rust server keeps them up to date without knowing them.
const activityIndexes = `CREATE INDEX IF NOT EXISTS records_modified
             ON records(modified_at, modified_device, modified_by, space_id, kind, deleted);
         CREATE INDEX IF NOT EXISTS records_device
             ON records(modified_by, modified_device, modified_at, space_id, kind, deleted);
         CREATE INDEX IF NOT EXISTS team_service_versions_updated
             ON team_service_versions(updated_at, service_id, revision, updated_by);
         CREATE INDEX IF NOT EXISTS team_service_versions_current
             ON team_service_versions(service_id, revision, updated_at)`

// Stored event kinds, as activity_events keeps them. storedKinds (activity.go) says how each
// one reads on the page.
const (
	storedServiceStart = "service-mode-start"
	storedServiceEnd   = "service-mode-end"
	storedSignOut      = "device-signout"
	// An admin's Stop Sharing (sharesUnshare).
	storedUnshare = "folders-unshared"
	// Settings page (settings.go, backups_admin.go).
	storedSettingChanged = "setting-changed"
	storedSettingCleared = "setting-cleared"
	storedBackupNow      = "backup-now"
	storedBackupDownload = "backup-download"
	// Settings page, Email (mail_settings.go).
	storedEmailChanged = "email-changed"
	storedEmailOff     = "email-off"
	// Backups starting to fail, and working again (db_backup_status.go).
	storedBackupFailed    = "backup-failed"
	storedBackupRecovered = "backup-recovered"
)

// activityDetail is an activity_events row's detail. Names are kept as they were then, so
// the event still reads right after a rename or a delete.
type activityDetail struct {
	By       string `json:"by,omitempty"`
	Team     ID     `json:"team,omitempty"`
	TeamName string `json:"team_name,omitempty"`
	Service  ID     `json:"service,omitempty"`
	Show     string `json:"show,omitempty"`
	Expired  bool   `json:"expired,omitempty"`
	DeviceID ID     `json:"device_id,omitempty"`
	Device   string `json:"device,omitempty"`
	App      Name   `json:"app,omitempty"`
	Account  ID     `json:"account_id,omitempty"`
	Owner    string `json:"account,omitempty"`
	// Hours is how long a Service Mode that ended on its own lasted (missing on events
	// recorded before the Service Mode length setting: those lasted 3 hours).
	Hours int64 `json:"hours,omitempty"`
	// A setting change: the setting in words, its old and new value in words, and for a
	// cleared one where the new value comes from ("env" or "default").
	Setting string `json:"setting,omitempty"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Source  string `json:"source,omitempty"`
	// A backup: its file name and size.
	File  string `json:"file,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	// Why a backup failed.
	Reason string `json:"reason,omitempty"`
	// Which backups started failing or work again (missing on older events: the main ones).
	Place backupPlace `json:"place,omitempty"`
	// Stop Sharing: the shared space and the folders' names.
	Space   ID       `json:"space,omitempty"`
	Folders []string `json:"folders,omitempty"`
}

func activityRecord(c *Conn, at int64, kind string, actor ID, d activityDetail) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = c.Exec("INSERT INTO activity_events(at, kind, actor, detail) VALUES(?1, ?2, ?3, ?4)", at, kind, actor, string(b))
	return err
}

// serviceEndDetail is Service Mode ending at time t, with its show's names while it exists.
func serviceEndDetail(c *Conn, m *serviceModeRow, t int64) (activityDetail, error) {
	d := activityDetail{Team: m.team, Service: m.service, Expired: m.Ends <= t}
	if d.Expired {
		d.Hours = max((m.Ends-m.Started+1800)/3600, 1)
	}
	show, err := serviceShow(c, m.showRef)
	if show != nil {
		d.Show, d.TeamName = show.Name, show.TeamName
	}
	return d, err
}

// activityRecordServiceEnd records Service Mode ending: by the admin, or on its own (expired)
// at its end time when nobody ended it first.
func activityRecordServiceEnd(c *Conn, m *serviceModeRow, by *User, t int64) error {
	d, err := serviceEndDetail(c, m, t)
	if err != nil {
		return err
	}
	if d.Expired {
		return activityRecord(c, m.Ends, storedServiceEnd, "", d)
	}
	d.By = by.Name
	return activityRecord(c, t, storedServiceEnd, by.ID, d)
}

// activityPrune drops events older than keep seconds (the Activity kept setting).
func activityPrune(c *Conn, t, keep int64) error {
	_, err := c.Exec("DELETE FROM activity_events WHERE at < ?1", t-keep)
	return err
}

// activityFilter is what every source reads: at in [lo, hi], one page kind or all, one
// computer or all.
type activityFilter struct {
	lo, hi int64
	kind   string
	device *activityDevice
}

// activityDevice is the computer the page filters by. Library changes name the computer and
// the account that made them, not their ids, so they're matched by both names; found is
// false when the computer isn't signed in any more (then only stored events can match).
type activityDevice struct {
	id, userID     ID
	name, userName string
	found          bool
}

func activityFindDevice(c *Conn, id ID) (*activityDevice, error) {
	found, err := scanAdminDevice(c.QueryRow(adminDeviceCols+" WHERE d.id = ?1", id))
	ok, err := noRows(err)
	return &activityDevice{id: id, userID: found.Account.ID, name: found.Name, userName: found.Account.Name, found: ok}, err
}

// deviceID is the filtered computer's id, or "" for every computer.
func (f *activityFilter) deviceID() string {
	if f.device == nil {
		return ""
	}
	return string(f.device.id)
}

// libraryGroup is the library changes one computer made to one space within one minute.
type libraryGroup struct {
	at, n, removed  int64
	kinds           string // "kind:count,…"
	device, by      string
	space           ID
	shared, share   bool // a shared space; one of the admin's folder shares
	spaceName       string
	owner           Person
	deviceID, accID *ID
	bucket          int64
}

// activityLibrary groups records by minute (modified_at / 60). A group is in the range when
// its newest change is, and it's read whole: rows are taken from the start of lo's minute to
// the end of hi's, so a page boundary never splits a group (the next page asks for at < the
// last group's time, and a group's rows are all within its minute). With the device filter
// the rows come from records_device (that computer's changes only), otherwise from
// records_modified.
//
// A shared folder's copy removed by an admin's Stop Sharing is left out: the unshare's own
// event (storedUnshare, in the same minute and space) says it.
func activityLibrary(c *Conn, f *activityFilter, n int) ([]libraryGroup, error) {
	where := "r.modified_at BETWEEN ?1 AND ?2"
	args := []any{f.lo - f.lo%60, f.hi - f.hi%60 + 59, f.lo, f.hi, n, storedUnshare}
	if d := f.device; d != nil {
		where += " AND r.modified_by = ?7 AND r.modified_device = ?8 AND r.space_id IN (SELECT space_id FROM members WHERE user_id = ?9)"
		args = append(args, d.userName, d.name, d.userID)
	}
	rows, err := queryAll(c, func(r scanner) (g libraryGroup, err error) {
		err = r.Scan(&g.at, &g.n, &g.removed, &g.kinds, &g.device, &g.by, &g.space, &g.bucket,
			&g.shared, &g.share, &g.spaceName, &g.owner.ID, &g.owner.Name, &g.owner.Email, &g.accID, &g.deviceID)
		return
	}, `SELECT g.at, g.n, g.removed, g.kinds, g.modified_device, g.modified_by, g.space_id, g.bucket,
                sp.kind = 'shared', EXISTS(SELECT 1 FROM share_spaces ss WHERE ss.space_id = g.space_id), sp.name,
                o.id, o.name, o.email,
                (SELECT u.id FROM members m JOIN users u ON u.id = m.user_id
                  WHERE m.space_id = g.space_id AND u.name = g.modified_by ORDER BY m.role = 'owner' DESC, u.id LIMIT 1),
                (SELECT d.id FROM members m JOIN users u ON u.id = m.user_id JOIN devices d ON d.user_id = u.id
                  WHERE m.space_id = g.space_id AND u.name = g.modified_by AND d.name = g.modified_device
                  ORDER BY d.last_seen DESC, d.id LIMIT 1)
         FROM (SELECT MAX(at) AS at, SUM(n) AS n, SUM(removed) AS removed, group_concat(kind || ':' || n) AS kinds,
                      modified_device, modified_by, space_id, bucket
               FROM (SELECT MAX(r.modified_at) AS at, COUNT(*) AS n, SUM(r.deleted) AS removed, r.kind,
                            r.modified_device, r.modified_by, r.space_id, r.modified_at / 60 AS bucket
                     FROM records r WHERE `+where+`
                     GROUP BY bucket, r.modified_device, r.modified_by, r.space_id, r.kind)
               GROUP BY bucket, modified_device, modified_by, space_id
               HAVING MAX(at) BETWEEN ?3 AND ?4
                  AND NOT (SUM(removed) = SUM(n) AND EXISTS(SELECT 1 FROM activity_events e
                             WHERE e.kind = ?6 AND e.at BETWEEN bucket * 60 AND bucket * 60 + 59
                               AND json_extract(e.detail, '$.space') = space_id))
               ORDER BY at DESC, space_id, modified_device LIMIT ?5) g
         JOIN spaces sp ON sp.id = g.space_id
         JOIN users o ON o.id = sp.owner_id
         ORDER BY g.at DESC, g.space_id, g.modified_device`, args...)
	return rows, err
}

// activityFolders is the names of the shared folders in one library group (a share holds
// copies of folders, one record each), and how many there are.
func activityFolders(c *Conn, g *libraryGroup, most int) ([]string, int, error) {
	names, err := queryAll(c, scanString, `SELECT `+folderName+` AS folder_name FROM records r
         WHERE r.modified_at BETWEEN ?1 AND ?2 AND r.modified_device = ?3 AND r.modified_by = ?4 AND r.space_id = ?5
         ORDER BY folder_name COLLATE NOCASE, r.id`, g.bucket*60, g.bucket*60+59, g.device, g.by, g.space)
	if err != nil {
		return nil, 0, err
	}
	total := len(names)
	if total > most {
		names = names[:most]
	}
	return names, total, nil
}

func scanID(r scanner) (id ID, err error) {
	err = r.Scan(&id)
	return
}

func scanString(r scanner) (s string, err error) {
	err = r.Scan(&s)
	return
}

// Team Library actions (team_service_events.action) that the Sync Activity page tells apart.
// audit's callers write them, and teamActionKind reads them; the text is the Rust server's,
// shown as is in a show's activity.
const (
	auditCreated        = "Created the service"
	auditMoved          = "Moved the service to this Team Library"
	auditRestoredPrefix = "Restored version "
)

func auditRestored(revision int64) string {
	return auditRestoredPrefix + strconv.FormatInt(revision, 10)
}

// teamActionKind is the page kind of a Team Library action: a restore, the first save (the
// service was created), or another change to the show.
func teamActionKind(action string) string {
	switch {
	case strings.HasPrefix(action, auditRestoredPrefix):
		return "restore"
	case action == auditCreated:
		return "save"
	}
	return "show"
}

// teamActionKind is also the SQL function team_action_kind(action), so the Event type filter
// and the saves' restore check run in SQL with the same rule (the Rust server never sees it).
func init() {
	err := sqlite.RegisterDeterministicScalarFunction("team_action_kind", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case string:
			return teamActionKind(v), nil
		case []byte:
			return teamActionKind(string(v)), nil
		}
		return "show", nil
	})
	if err != nil {
		panic(err)
	}
}

// teamRow is one Team Library event before the show's name is filled in: who did what.
type teamRow struct {
	at      int64
	kind    string
	service ID
	team    ID
	who     string
	whoID   *ID
	did     string // "saved version 3", "commented", "restored version 2"…
}

// activitySaves is every save of a new version after the first (the first is the "Created
// the service" event). A restore also writes a version; it's left out here because its own
// event says it, with the same time and name.
func activitySaves(c *Conn, f *activityFilter, n int) ([]teamRow, error) {
	return queryAll(c, func(r scanner) (t teamRow, err error) {
		var revision int64
		err = r.Scan(&t.at, &t.service, &revision, &t.who, &t.team)
		t.kind, t.did = "save", "saved version "+strconv.FormatInt(revision, 10)
		return
	}, `SELECT v.updated_at, v.service_id, v.revision, v.updated_by, s.team_id
         FROM team_service_versions v JOIN team_services s ON s.id = v.service_id
         WHERE v.updated_at BETWEEN ?1 AND ?2 AND v.revision > 1
           AND NOT EXISTS (SELECT 1 FROM team_service_events e WHERE e.service_id = v.service_id
                             AND e.created_at = v.updated_at AND e.display_name = v.updated_by
                             AND team_action_kind(e.action) = 'restore')
         ORDER BY v.updated_at DESC, v.revision DESC LIMIT ?3`, f.lo, f.hi, n)
}

func activityTeamEvents(c *Conn, f *activityFilter, n int) ([]teamRow, error) {
	return queryAll(c, func(r scanner) (t teamRow, err error) {
		var action string
		err = r.Scan(&t.at, &t.service, &t.who, &action, &t.team)
		t.kind, t.did = teamActionKind(action), lowerFirst(action)
		return
	}, `SELECT e.created_at, e.service_id, e.display_name, e.action, s.team_id
         FROM team_service_events e JOIN team_services s ON s.id = e.service_id
         WHERE e.created_at BETWEEN ?1 AND ?2 AND (?3 = '' OR team_action_kind(e.action) = ?3)
         ORDER BY e.created_at DESC, e.seq DESC LIMIT ?4`, f.lo, f.hi, f.kind, n)
}

func activityComments(c *Conn, f *activityFilter, n int) ([]teamRow, error) {
	return queryAll(c, func(r scanner) (t teamRow, err error) {
		var id ID
		var reply bool
		err = r.Scan(&t.at, &t.service, &id, &t.who, &t.team, &reply)
		t.kind, t.whoID, t.did = "comment", &id, "commented"
		if reply {
			t.did = "replied to a comment"
		}
		return
	}, `SELECT c.created_at, c.service_id, c.author_id, c.author_name, s.team_id, c.parent_id IS NOT NULL
         FROM team_service_comments c JOIN team_services s ON s.id = c.service_id
         WHERE c.created_at BETWEEN ?1 AND ?2
         ORDER BY c.created_at DESC, c.seq DESC LIMIT ?3`, f.lo, f.hi, n)
}

// showNames is each listed service's current name and its team's name.
type showNames map[ID]struct{ show, team string }

func activityShowNames(c *Conn, services []ID) (showNames, error) {
	out := showNames{}
	if len(services) == 0 {
		return out, nil
	}
	ids, err := json.Marshal(services)
	if err != nil {
		return nil, err
	}
	type row struct {
		id         ID
		show, team string
	}
	rows, err := queryAll(c, func(r scanner) (x row, err error) {
		err = r.Scan(&x.id, &x.show, &x.team)
		return
	}, `SELECT s.id, COALESCE(`+serviceNameSQL+`, ''), t.name
         FROM team_services s
         JOIN team_service_versions v ON v.service_id = s.id AND v.revision = s.revision
         JOIN teams t ON t.id = s.team_id
         WHERE s.id IN (SELECT value FROM json_each(?1))`, string(ids))
	for _, x := range rows {
		out[x.id] = struct{ show, team string }{x.show, x.team}
	}
	return out, err
}

type signinRow struct {
	at      int64
	device  ActivityRef
	app     Name
	account ActivityRef
}

func activitySignins(c *Conn, f *activityFilter, n int) ([]signinRow, error) {
	return queryAll(c, func(r scanner) (s signinRow, err error) {
		var dev, acc ID
		err = r.Scan(&s.at, &dev, &s.device.Name, &s.app, &acc, &s.account.Name)
		s.device.ID, s.account.ID = &dev, &acc
		return
	}, `SELECT d.created, d.id, d.name, d.app, u.id, u.name FROM devices d JOIN users u ON u.id = d.user_id
         WHERE d.created BETWEEN ?1 AND ?2 AND (?3 = '' OR d.id = ?3)
         ORDER BY d.created DESC, d.id LIMIT ?4`, f.lo, f.hi, f.deviceID(), n)
}

type releaseRow struct {
	at                     int64
	app, platform, version string
}

func activityReleases(c *Conn, f *activityFilter, n int) ([]releaseRow, error) {
	return queryAll(c, func(r scanner) (x releaseRow, err error) {
		err = r.Scan(&x.at, &x.app, &x.platform, &x.version)
		return
	}, `SELECT published, app, platform, version FROM releases WHERE published BETWEEN ?1 AND ?2
         ORDER BY published DESC, app, platform LIMIT ?3`, f.lo, f.hi, n)
}

type storedRow struct {
	at     int64
	kind   string
	actor  ID
	detail activityDetail
}

// activityStored is the Go server's own events: of the given stored kinds, or of every kind
// (kinds nil), so a kind this version doesn't know is still read (storedEvents says so in the
// log). A Service Mode that ran out and that nobody has ended or restarted since is read from
// service_mode itself (it's recorded when Service Mode is next ended or started), when
// withExpired.
func activityStored(c *Conn, f *activityFilter, kinds []string, withExpired bool, n int, t int64) ([]storedRow, error) {
	device := f.deviceID()
	list := "null"
	if kinds != nil {
		b, err := json.Marshal(kinds)
		if err != nil {
			return nil, err
		}
		list = string(b)
	}
	rows, err := queryAll(c, func(r scanner) (s storedRow, err error) {
		var detail string
		if err = r.Scan(&s.at, &s.kind, &s.actor, &detail); err == nil {
			err = json.NewDecoder(strings.NewReader(detail)).Decode(&s.detail)
		}
		return
	}, `SELECT at, kind, actor, detail FROM activity_events
         WHERE at BETWEEN ?1 AND ?2 AND (?3 = 'null' OR kind IN (SELECT value FROM json_each(?3)))
           AND (?4 = '' OR json_extract(detail, '$.device_id') = ?4)
         ORDER BY at DESC, id DESC LIMIT ?5`, f.lo, f.hi, list, device, n)
	if err != nil || device != "" || !withExpired {
		return rows, err
	}
	var m serviceModeRow
	err = c.QueryRow("SELECT team_id, service_id, started, ends, started_by FROM service_mode WHERE ends <= ?1 AND ends BETWEEN ?2 AND ?3", t, f.lo, f.hi).
		Scan(&m.team, &m.service, &m.Started, &m.Ends, &m.StartedBy)
	if found, err := noRows(err); !found {
		return rows, err
	}
	d, err := serviceEndDetail(c, &m, t)
	if err != nil {
		return nil, err
	}
	return append(rows, storedRow{at: m.Ends, kind: storedServiceEnd, detail: d}), nil
}
