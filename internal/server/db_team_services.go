package server

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// migrateTeamServices makes this part of the database.
func migrateTeamServices(c *Conn) error {
	return c.ExecBatch(`CREATE TABLE team_services (
            id TEXT PRIMARY KEY, team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
            owner_id TEXT NOT NULL REFERENCES users(id), revision INTEGER NOT NULL
         );
         CREATE INDEX team_services_team ON team_services(team_id);
         CREATE TABLE team_service_versions (
            service_id TEXT NOT NULL REFERENCES team_services(id) ON DELETE CASCADE,
            revision INTEGER NOT NULL, body TEXT NOT NULL, updated_at INTEGER NOT NULL,
            updated_by TEXT NOT NULL, PRIMARY KEY(service_id, revision)
         );
         CREATE TABLE team_service_refs (
            service_id TEXT NOT NULL, revision INTEGER NOT NULL, hash TEXT NOT NULL REFERENCES blobs(hash),
            PRIMARY KEY(service_id, revision, hash),
            FOREIGN KEY(service_id, revision) REFERENCES team_service_versions(service_id, revision) ON DELETE CASCADE
         );
         CREATE INDEX team_service_refs_hash ON team_service_refs(hash);
         CREATE TABLE team_service_permissions (
            service_id TEXT NOT NULL REFERENCES team_services(id) ON DELETE CASCADE,
            team_id TEXT NOT NULL, user_id TEXT NOT NULL,
            permission TEXT NOT NULL CHECK(permission IN ('edit', 'comment')),
            PRIMARY KEY(service_id, user_id),
            FOREIGN KEY(team_id, user_id) REFERENCES team_members(team_id, user_id) ON DELETE CASCADE
         );
         CREATE INDEX team_service_permissions_member ON team_service_permissions(team_id, user_id);
         CREATE TABLE team_service_events (
            seq INTEGER PRIMARY KEY, service_id TEXT NOT NULL REFERENCES team_services(id) ON DELETE CASCADE,
            id TEXT NOT NULL UNIQUE, display_name TEXT NOT NULL, action TEXT NOT NULL, created_at INTEGER NOT NULL
         );
         CREATE INDEX team_service_events_service ON team_service_events(service_id, seq);
         CREATE TABLE team_service_ops (
            user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, operation_id TEXT NOT NULL,
            digest BLOB NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(user_id, operation_id)
         );
         CREATE INDEX team_service_ops_created ON team_service_ops(created_at);
         CREATE TABLE team_service_deleted (id TEXT PRIMARY KEY);
         CREATE TABLE team_service_comments (
            seq INTEGER PRIMARY KEY AUTOINCREMENT, service_id TEXT NOT NULL REFERENCES team_services(id) ON DELETE CASCADE,
            id TEXT NOT NULL, parent_id TEXT, section_id TEXT, item_id TEXT, author_id TEXT NOT NULL REFERENCES users(id),
            author_name TEXT NOT NULL, text TEXT NOT NULL, created_at INTEGER NOT NULL,
            UNIQUE(service_id, id),
            FOREIGN KEY(service_id, parent_id) REFERENCES team_service_comments(service_id, id)
         );
         CREATE INDEX team_service_comments_service ON team_service_comments(service_id, seq);
         CREATE TABLE team_service_reads (
            service_id TEXT NOT NULL REFERENCES team_services(id) ON DELETE CASCADE,
            user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
            through INTEGER NOT NULL, PRIMARY KEY(service_id, user_id)
         );`)
}

const day = 86_400

// supersededInWeek is true for a version v (of a service, at least 90 days old) that a later
// version from the same Monday-to-Sunday week (UTC) replaced: the weekly history keeps only
// the last version of each week between 90 days and a year old. ?2 is a year ago, ?3 90 days
// ago. The Unix epoch was a Thursday: four days are taken off before dividing into weeks.
const supersededInWeek = `EXISTS (
         SELECT 1 FROM team_service_versions later
         WHERE later.service_id = v.service_id AND later.revision > v.revision
           AND later.updated_at >= ?2 AND later.updated_at < ?3
           AND (later.updated_at - 345600) / 604800 = (v.updated_at - 345600) / 604800)`

// teamServicesAssetReadable (`assets::readable`): a file used by a team service version the
// user's team can still see, or by a Team Library they belong to.
func teamServicesAssetReadable(c *Conn, user ID, hash BlobHash) (bool, error) {
	t := now()
	var ok bool
	err := c.QueryRow(`SELECT EXISTS(SELECT 1
         FROM team_service_refs r
         JOIN team_services s ON s.id = r.service_id
         JOIN team_service_versions v ON v.service_id = r.service_id AND v.revision = r.revision
         JOIN team_members m ON m.team_id = s.team_id AND m.user_id = ?4
         JOIN users u ON u.id = m.user_id AND u.disabled = 0
         WHERE r.hash = ?1 AND (r.revision = s.revision OR (v.updated_at >= ?2
           AND (v.updated_at >= ?3 OR NOT `+supersededInWeek+`))))`, hash, t-365*day, t-90*day, user).Scan(&ok)
	if err != nil || ok {
		return ok, err
	}
	return plannerAssetsReadable(c, user, hash)
}

// pruneVersions drops versions the history no longer keeps: never the head, everything over
// a year old, and between 90 days and a year all but the last of each week.
const pruneVersions = `DELETE FROM team_service_versions AS v
     WHERE (?1 IS NULL OR v.service_id = ?1)
       AND v.revision <> (SELECT s.revision FROM team_services s WHERE s.id = v.service_id)
       AND (v.updated_at < ?2 OR (v.updated_at < ?3 AND ` + supersededInWeek + `))`

func teamServicesPruneVersions(c *Conn, id *ID) error {
	t := now()
	_, err := c.Exec(pruneVersions, nullable(id), t-365*day, t-90*day)
	return err
}

// teamServicesPrune is the nightly trim of Team Library history.
func teamServicesPrune(c *Conn) error {
	if err := teamServicesPruneVersions(c, nil); err != nil {
		return err
	}
	_, err := c.Exec("DELETE FROM team_service_ops WHERE created_at < ?1", now()-365*day)
	return err
}

// ------------------------------------------------------------------ problems and permissions

type problemKind int

const (
	problemForbidden problemKind = iota
	problemNotFound
	problemInvalid
	problemConflict
)

// Problem is why a Team Library (or team template) request can't be done. The routes turn it
// into an answer with their own wording for Forbidden and NotFound.
type Problem struct {
	Kind problemKind
	Text string
}

func (p *Problem) Error() string {
	switch p.Kind {
	case problemForbidden:
		return "You don't have permission to do that in this Team Library."
	case problemNotFound:
		return "That team service couldn't be found."
	}
	return p.Text
}

var (
	errForbidden = &Problem{Kind: problemForbidden}
	errNotFound  = &Problem{Kind: problemNotFound}
)

func conflict(text string) *Problem { return &Problem{Kind: problemConflict, Text: text} }

// Permission is what one person may do with a team service, from least to most.
type Permission int

const (
	PermissionView Permission = iota
	PermissionComment
	PermissionEdit
	PermissionOwner
)

var permissionNames = []string{"view", "comment", "edit", "owner"}

func (p Permission) String() string { return permissionNames[p] }

func (p Permission) MarshalJSON() ([]byte, error) { return []byte(`"` + p.String() + `"`), nil }

func (p Permission) label() string {
	return [...]string{"Can view", "Can comment", "Can edit", "Owner"}[p]
}

// ParsePermission reads a permission the way serde reads the lowercase enum.
func ParsePermission(s string) (Permission, error) {
	for i, n := range permissionNames {
		if s == n {
			return Permission(i), nil
		}
	}
	return 0, fmt.Errorf("unknown variant `%s`, expected one of `view`, `comment`, `edit`, `owner`", s)
}

// PermissionName is a permission as a request sends it (checked on decode).
type PermissionName string

func init() {
	checkedTypes[reflect.TypeFor[PermissionName]()] = func(s string) error { _, err := ParsePermission(s); return err }
}

// ------------------------------------------------------------------ services

type serviceVersion struct {
	Revision  int64
	UpdatedAt int64
	UpdatedBy string
	Body      Portable
	Refs      hashSet
}

type Service struct {
	ID         ID
	TeamID     ID
	OwnerID    ID
	OwnerName  string
	Editors    []string
	Permission Permission
	Version    *serviceVersion
}

func (s *Service) MarshalJSON() ([]byte, error) {
	return marshalOrdered([]kv{
		{"id", s.ID}, {"team_id", s.TeamID}, {"owner_id", s.OwnerID}, {"owner_name", s.OwnerName},
		{"editors", s.Editors}, {"permission", s.Permission},
		{"revision", s.Version.Revision}, {"updated_at", s.Version.UpdatedAt}, {"updated_by", s.Version.UpdatedBy},
		{"body", s.Version.Body}, {"refs", s.Version.Refs.sorted()},
	})
}

type Services struct {
	Services []*Service `json:"services"`
}

type serviceSummary struct {
	ID        ID      `json:"id"`
	Name      string  `json:"name"`
	Date      string  `json:"date"`
	Time      *string `json:"time,omitempty"`
	TeamID    ID      `json:"team_id"`
	TeamName  string  `json:"team_name"`
	OwnerID   ID      `json:"owner_id"`
	OwnerName string  `json:"owner_name"`
}

type AdminServices struct {
	Services []serviceSummary `json:"services"`
}

// teamServicesAdminList gives admins the information they need to find the permission and
// ownership controls.
func teamServicesAdminList(c *Conn, s *Session) (*AdminServices, error) {
	u, err := managementActor(c, s)
	if err != nil {
		return nil, err
	}
	if !u.Admin {
		return nil, errForbidden
	}
	list, err := queryAll(c, scanAdminShow, serviceListSQL("",
		"team_name COLLATE NOCASE, service_name COLLATE NOCASE, service_date, service_time, s.id"))
	if err != nil {
		return nil, err
	}
	out := &AdminServices{Services: make([]serviceSummary, len(list))}
	for i, r := range list {
		// The Rust server answers 500 for a saved list with no date; this one gives "".
		var date string
		if r.Date != nil {
			date = *r.Date
		}
		out.Services[i] = serviceSummary{ID: r.ID, Name: r.Name, Date: date, Time: r.Time,
			TeamID: r.TeamID, TeamName: r.TeamName, OwnerID: r.OwnerID, OwnerName: r.OwnerName}
	}
	return out, nil
}

type serviceHeader struct {
	ownerID   ID
	ownerName string
	revision  int64
}

func loadHeader(c *Conn, team, service ID) (*serviceHeader, error) {
	var h serviceHeader
	err := c.QueryRow(`SELECT s.owner_id, u.name, s.revision FROM team_services s JOIN users u ON u.id = s.owner_id
             WHERE s.team_id = ?1 AND s.id = ?2`, team, service).Scan(&h.ownerID, &h.ownerName, &h.revision)
	if ok, err := noRows(err); !ok {
		if err != nil {
			return nil, err
		}
		return nil, errNotFound
	}
	return &h, nil
}

// serviceAccess is who is acting on a service and what they may do with it (nil permission:
// an admin managing it from the Admin page, who can't see it).
type serviceAccess struct {
	head       *serviceHeader
	user       *User
	permission *Permission
}

func loadAccess(c *Conn, team, service ID, s *Session, manage bool) (*serviceAccess, error) {
	var user *User
	var err error
	if manage {
		user, err = managementActor(c, s)
	} else {
		user, err = serviceActor(c, s)
	}
	if err != nil {
		return nil, err
	}
	member := false
	if s.App == "churchshow" {
		m, err := teamsMember(c, team, user.ID)
		if err != nil {
			return nil, err
		}
		member = m != nil
	}
	if !(member || manage && user.Admin) {
		return nil, errForbidden
	}
	head, err := loadHeader(c, team, service)
	if err != nil {
		return nil, err
	}
	a := &serviceAccess{head: head, user: user}
	if member {
		p, err := permissionOf(c, service, head.ownerID, user.ID)
		if err != nil {
			return nil, err
		}
		a.permission = &p
	}
	return a, nil
}

func (a *serviceAccess) require(required Permission) error {
	if a.permission != nil && *a.permission >= required {
		return nil
	}
	return errForbidden
}

func (a *serviceAccess) manage() error {
	if a.user.Admin {
		return nil
	}
	return a.require(PermissionOwner)
}

func (a *serviceAccess) service(c *Conn, team, id ID) (*Service, error) {
	if a.permission == nil {
		return nil, errForbidden
	}
	version, err := loadVersion(c, id, a.head.revision)
	if err != nil {
		return nil, err
	}
	if version == nil {
		return nil, errNotFound
	}
	editors := []string{a.head.ownerName}
	rows, err := c.Query(`SELECT u.name FROM team_service_permissions p
             JOIN team_members m ON m.team_id = p.team_id AND m.user_id = p.user_id
             JOIN users u ON u.id = m.user_id
             WHERE p.service_id = ?1 AND p.team_id = ?2 AND p.permission = 'edit'
               AND p.user_id <> ?3 AND u.disabled = 0
             ORDER BY u.name COLLATE NOCASE, u.id`, id, team, a.head.ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		editors = append(editors, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &Service{ID: id, TeamID: team, OwnerID: a.head.ownerID, OwnerName: a.head.ownerName,
		Editors: editors, Permission: *a.permission, Version: version}, nil
}

func serviceActor(c *Conn, s *Session) (*User, error) {
	if s.App != "churchshow" {
		return nil, errForbidden
	}
	return activeActor(c, s)
}

func managementActor(c *Conn, s *Session) (*User, error) {
	switch s.App {
	case "churchshow":
		return serviceActor(c, s)
	case "suite-admin":
		u, err := activeActor(c, s)
		if err != nil {
			return nil, err
		}
		if !u.Admin {
			return nil, errForbidden
		}
		return u, nil
	}
	return nil, errForbidden
}

func activeActor(c *Conn, s *Session) (*User, error) {
	u, err := accountsUser(c, s.User.ID)
	if err != nil {
		return nil, err
	}
	if u == nil || u.Disabled {
		return nil, errForbidden
	}
	return u, nil
}

func teamServicesCanAttachFor(c *Conn, s *Session, hash BlobHash) (bool, error) {
	u, err := serviceActor(c, s)
	if err != nil {
		return false, err
	}
	return teamServicesCanAttach(c, u.ID, s.App, hash)
}

func permissionOf(c *Conn, service, owner, user ID) (Permission, error) {
	if owner == user {
		return PermissionOwner, nil
	}
	var grant string
	err := c.QueryRow("SELECT permission FROM team_service_permissions WHERE service_id = ?1 AND user_id = ?2", service, user).Scan(&grant)
	if _, err := noRows(err); err != nil {
		return 0, err
	}
	switch grant {
	case "edit":
		return PermissionEdit, nil
	case "comment":
		return PermissionComment, nil
	}
	return PermissionView, nil
}

func requireMember(c *Conn, team, user ID) error {
	m, err := teamsMember(c, team, user)
	if err != nil {
		return err
	}
	if m == nil {
		return errForbidden
	}
	return nil
}

func teamServicesList(c *Conn, team ID, s *Session) (*Services, error) {
	u, err := serviceActor(c, s)
	if err != nil {
		return nil, err
	}
	if err := requireMember(c, team, u.ID); err != nil {
		return nil, err
	}
	ids, err := queryIDs(c, `SELECT s.id FROM team_services s
         JOIN team_service_versions v ON v.service_id = s.id AND v.revision = s.revision
         WHERE s.team_id = ?1 ORDER BY v.updated_at DESC, s.id`, team)
	if err != nil {
		return nil, err
	}
	out := &Services{Services: []*Service{}}
	for _, id := range ids {
		svc, err := teamServicesGet(c, team, id, s)
		if err != nil {
			return nil, err
		}
		out.Services = append(out.Services, svc)
	}
	return out, nil
}

func teamServicesGet(c *Conn, team, id ID, s *Session) (*Service, error) {
	a, err := loadAccess(c, team, id, s, false)
	if err != nil {
		return nil, err
	}
	return a.service(c, team, id)
}

// serviceSave is a save's operation id, body and file list (Save in Rust).
type serviceSave struct {
	OperationID ID
	Body        Portable
	Refs        hashSet
}

// JSON is serde_json::to_vec(&Save), as hashed for retries.
func (s serviceSave) JSON() string {
	refs, _ := marshalJSON(s.Refs.sorted())
	return `{"operation_id":` + canonicalJSON(string(s.OperationID)) + `,"body":` + s.Body.JSON() + `,"refs":` + string(refs) + `}`
}

func insertService(c *Conn, team, id ID, owner *User, body Portable, refs hashSet) error {
	if _, err := c.Exec("INSERT INTO team_services(id, team_id, owner_id, revision) VALUES(?1, ?2, ?3, 1)", id, team, owner.ID); err != nil {
		return err
	}
	if err := writeVersion(c, id, 1, body, refs, owner.Name); err != nil {
		return err
	}
	return audit(c, id, owner, auditCreated)
}

// payload is serde_json::to_vec of a tuple of strings and numbers ending in an optional save.
func payload(parts ...any) []byte {
	var b strings.Builder
	b.WriteByte('[')
	for i, p := range parts {
		if i > 0 {
			b.WriteByte(',')
		}
		switch v := p.(type) {
		case string:
			b.WriteString(canonicalJSON(v))
		case ID:
			b.WriteString(canonicalJSON(string(v)))
		case int64:
			b.WriteString(strconv.FormatInt(v, 10))
		case serviceSave:
			b.WriteString(v.JSON())
		}
	}
	b.WriteByte(']')
	return []byte(b.String())
}

// A save's file checks read presentation files from disk, so they run outside the database
// lock: a first transaction makes the checks the Rust server makes before them (access,
// retry ledger, file authorization, and for a save on an older revision the versions to merge
// with), then is rolled back so a save that fails leaves nothing behind, as one Rust
// transaction would. The files are read and the save worked out with no lock held. A second
// transaction makes the same checks again and writes, provided the service is still at the
// revision the save was worked out against. Presentations are only opened after their hashes
// passed the authorization check.

// saveAttempts is how often a save is worked out again because another save landed in
// between, before the last try works it out under the lock.
const saveAttempts = 3

// errReplan: the service changed between working out a save and writing it.
var errReplan = errors.New("the service changed while a save was worked out")

func teamServicesCreate(db *DB, store *Blobs, team, id ID, s *Session, save serviceSave) (*Service, error) {
	var done bool
	err := db.Run(func(c *Conn) error {
		return c.Tx(true, func() (err error) {
			if _, done, err = createChecks(c, team, id, s, save); err != nil {
				return err
			}
			return errRollback
		})
	})
	if err != nil {
		return nil, err
	}
	validated := false
	if !done {
		if err := assetsValidate(store, save.Body, save.Refs); err != nil {
			return nil, err
		}
		validated = true
	}
	var out *Service
	err = db.Run(func(c *Conn) error {
		return c.Tx(true, func() error {
			u, done, err := createChecks(c, team, id, s, save)
			if err != nil {
				return err
			}
			if !done {
				if !validated { // the retry record went away in between: rare, check here
					if err := assetsValidate(store, save.Body, save.Refs); err != nil {
						return err
					}
				}
				if err := insertService(c, team, id, u, save.Body, save.Refs); err != nil {
					return err
				}
			}
			out, err = teamServicesGet(c, team, id, s)
			return err
		})
	})
	return out, err
}

// createChecks is everything a create checks before its files, in the Rust order. done: the
// same operation was already applied.
func createChecks(c *Conn, team, id ID, s *Session, save serviceSave) (*User, bool, error) {
	u, err := serviceActor(c, s)
	if err != nil {
		return nil, false, err
	}
	if err := requireMember(c, team, u.ID); err != nil {
		return nil, false, err
	}
	done, err := replay(c, u.ID, save.OperationID, payload("create", team, id, save))
	if err != nil || done {
		return u, done, err
	}
	if err := checkNewID(c, id); err != nil {
		return nil, false, err
	}
	return u, false, assetsAuthorize(c, u.ID, s.App, save.Refs)
}

func checkNewID(c *Conn, id ID) error {
	var used bool
	if err := c.QueryRow("SELECT EXISTS(SELECT 1 FROM team_services WHERE id = ?1 UNION ALL SELECT 1 FROM team_service_deleted WHERE id = ?1)", id).Scan(&used); err != nil {
		return err
	}
	if used {
		return conflict("That service ID is already in use.")
	}
	return nil
}

// teamServicesUpdate is Church Show's save (SaveMode::Desktop; the Planner's save modes
// belong to the Planner app).
func teamServicesUpdate(db *DB, store *Blobs, team, id ID, s *Session, baseRevision int64, save serviceSave) (*Service, error) {
	for attempt := 1; ; attempt++ {
		var plan *updatePlan
		if attempt < saveAttempts {
			var st *updateState
			err := db.Run(func(c *Conn) error {
				return c.Tx(true, func() (err error) {
					if st, err = updateChecks(c, team, id, s, baseRevision, save, true); err != nil {
						return err
					}
					return errRollback
				})
			})
			if err != nil {
				return nil, err
			}
			if !st.done {
				if plan, err = st.plan(store, save); err != nil {
					return nil, err
				}
			}
		}
		var out *Service
		err := db.Run(func(c *Conn) error {
			return c.Tx(true, func() error {
				st, err := updateChecks(c, team, id, s, baseRevision, save, plan == nil)
				if err != nil {
					return err
				}
				if !st.done {
					if plan == nil {
						if plan, err = st.plan(store, save); err != nil {
							return err
						}
					} else if plan.head != st.head {
						return errReplan
					} else if st.merging {
						if err := checkBaseKept(c, id, baseRevision); err != nil {
							return err
						}
					}
					if err := saveVersion(c, id, st.head, plan.body, plan.refs, st.user.Name); err != nil {
						return err
					}
				}
				out, err = teamServicesGet(c, team, id, s)
				return err
			})
		})
		if errors.Is(err, errReplan) {
			continue
		}
		return out, err
	}
}

// updateState is what a save's checks found.
type updateState struct {
	user    *User
	done    bool // the same operation was already applied
	head    int64
	merging bool // the save was made on an older revision
	// The base and head versions to merge, when loaded.
	base, current *serviceVersion
}

// updatePlan is a worked-out save: what it writes on top of revision head.
type updatePlan struct {
	head int64
	body Portable
	refs hashSet
}

// updateChecks is everything a save checks before its files, in the Rust order. With
// versions, a save on an older revision also loads the base and head versions (after
// pruning old versions, as the merge does).
func updateChecks(c *Conn, team, id ID, s *Session, baseRevision int64, save serviceSave, versions bool) (*updateState, error) {
	a, err := loadAccess(c, team, id, s, false)
	if err != nil {
		return nil, err
	}
	if err := a.require(PermissionEdit); err != nil {
		return nil, err
	}
	done, err := replay(c, a.user.ID, save.OperationID, payload("update", team, id, baseRevision, save))
	if err != nil || done {
		return &updateState{user: a.user, done: done}, err
	}
	if err := assetsAuthorize(c, a.user.ID, s.App, save.Refs); err != nil {
		return nil, err
	}
	st := &updateState{user: a.user, head: a.head.revision, merging: baseRevision != a.head.revision}
	if st.merging && versions {
		if st.base, st.current, err = mergeVersions(c, id, st.head, baseRevision); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// plan checks the save's files and, for a save on an older revision, merges it. It reads
// presentation files and touches no database.
func (st *updateState) plan(store *Blobs, save serviceSave) (*updatePlan, error) {
	if err := assetsValidate(store, save.Body, save.Refs); err != nil {
		return nil, err
	}
	p := &updatePlan{head: st.head, body: save.Body, refs: save.Refs}
	if st.merging {
		var err error
		if p.body, p.refs, err = mergeSave(store, st.base, st.current, save); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func teamServicesDelete(c *Conn, team, id ID, s *Session) error {
	return c.Tx(true, func() error {
		a, err := loadAccess(c, team, id, s, false)
		if err != nil {
			return err
		}
		if err := a.require(PermissionOwner); err != nil {
			return err
		}
		if _, err := c.Exec("INSERT INTO team_service_deleted(id) VALUES(?1)", id); err != nil {
			return err
		}
		_, err = c.Exec("DELETE FROM team_services WHERE id = ?1", id)
		return err
	})
}

func teamServicesMove(c *Conn, from, id, to ID, s *Session) (*Service, error) {
	var out *Service
	err := c.Tx(true, func() error {
		a, err := loadAccess(c, from, id, s, false)
		if err != nil {
			return err
		}
		if err := a.require(PermissionOwner); err != nil {
			return err
		}
		if err := requireMember(c, to, a.user.ID); err != nil {
			return err
		}
		if from != to {
			if _, err := c.Exec("DELETE FROM team_service_permissions WHERE service_id = ?1", id); err != nil {
				return err
			}
			if _, err := c.Exec("UPDATE team_services SET team_id = ?2 WHERE id = ?1", id, to); err != nil {
				return err
			}
			if err := audit(c, id, a.user, auditMoved); err != nil {
				return err
			}
		}
		out, err = teamServicesGet(c, to, id, s)
		return err
	})
	return out, err
}

type permissionMember struct {
	ID         ID         `json:"id"`
	Name       string     `json:"name"`
	Lead       bool       `json:"lead"`
	Permission Permission `json:"permission"`
}

type Permissions struct {
	Members []permissionMember `json:"members"`
	OwnerID ID                 `json:"owner_id"`
}

func teamServicesPermissions(c *Conn, team, id ID, s *Session) (*Permissions, error) {
	a, err := loadAccess(c, team, id, s, true)
	if err != nil {
		return nil, err
	}
	rows, err := c.Query(`SELECT m.user_id, u.name, m.lead FROM team_members m JOIN users u ON u.id = m.user_id
         WHERE m.team_id = ?1 AND u.disabled = 0 ORDER BY u.name COLLATE NOCASE, m.user_id`, team)
	if err != nil {
		return nil, err
	}
	out := &Permissions{Members: []permissionMember{}, OwnerID: a.head.ownerID}
	for rows.Next() {
		var m permissionMember
		if err := rows.Scan(&m.ID, &m.Name, &m.Lead); err != nil {
			rows.Close()
			return nil, err
		}
		out.Members = append(out.Members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out.Members {
		if out.Members[i].Permission, err = permissionOf(c, id, a.head.ownerID, out.Members[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func activeTarget(c *Conn, team, target ID) (*User, error) {
	m, err := teamsMember(c, team, target)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, invalid("Choose an active member of this team.")
	}
	u, err := accountsUser(c, target)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, invalid("Choose an active member of this team.")
	}
	return u, nil
}

func teamServicesGrant(c *Conn, team, id ID, s *Session, target ID, permission Permission) error {
	return c.Tx(true, func() error {
		a, err := loadAccess(c, team, id, s, true)
		if err != nil {
			return err
		}
		if err := a.manage(); err != nil {
			return err
		}
		u, err := activeTarget(c, team, target)
		if err != nil {
			return err
		}
		if target == a.head.ownerID || permission == PermissionOwner {
			return invalid("Use Transfer ownership to change the owner.")
		}
		current, err := permissionOf(c, id, a.head.ownerID, target)
		if err != nil || current == permission {
			return err
		}
		if permission == PermissionView {
			_, err = c.Exec("DELETE FROM team_service_permissions WHERE service_id = ?1 AND user_id = ?2", id, target)
		} else {
			_, err = c.Exec(`INSERT INTO team_service_permissions(service_id, team_id, user_id, permission) VALUES(?1, ?2, ?3, ?4)
                     ON CONFLICT(service_id, user_id) DO UPDATE SET permission = excluded.permission`, id, team, target, permission.String())
		}
		if err != nil {
			return err
		}
		return audit(c, id, a.user, "Set "+u.Name+"’s permission to "+permission.label())
	})
}

// teamServicesTransfer gives the service to another member. The answer is the service, or
// nil when the caller can't see it (an admin on the Admin page).
func teamServicesTransfer(c *Conn, team, id ID, s *Session, target ID) (*Service, error) {
	var out *Service
	err := c.Tx(true, func() error {
		a, err := loadAccess(c, team, id, s, true)
		if err != nil {
			return err
		}
		if err := a.manage(); err != nil {
			return err
		}
		u, err := activeTarget(c, team, target)
		if err != nil {
			return err
		}
		if target != a.head.ownerID {
			if _, err := c.Exec("UPDATE team_services SET owner_id = ?2 WHERE id = ?1", id, target); err != nil {
				return err
			}
			if _, err := c.Exec("DELETE FROM team_service_permissions WHERE service_id = ?1 AND user_id = ?2", id, target); err != nil {
				return err
			}
			if err := audit(c, id, a.user, "Transferred ownership to "+u.Name); err != nil {
				return err
			}
		}
		if a.permission != nil {
			out, err = teamServicesGet(c, team, id, s)
		}
		return err
	})
	return out, err
}

type serviceEvent struct {
	ID          ID     `json:"id"`
	DisplayName string `json:"display_name"`
	Action      string `json:"action"`
	CreatedAt   int64  `json:"created_at"`
}

type Activity struct {
	Events []serviceEvent `json:"events"`
}

func teamServicesActivity(c *Conn, team, id ID, s *Session) (*Activity, error) {
	if _, err := loadAccess(c, team, id, s, true); err != nil {
		return nil, err
	}
	events, err := serviceActivity(c, id)
	if err != nil {
		return nil, err
	}
	return &Activity{Events: events}, nil
}

// serviceActivity is a service's activity, newest first.
func serviceActivity(c *Conn, id ID) ([]serviceEvent, error) {
	return queryAll(c, func(r scanner) (e serviceEvent, err error) {
		err = r.Scan(&e.ID, &e.DisplayName, &e.Action, &e.CreatedAt)
		return
	}, "SELECT id, display_name, action, created_at FROM team_service_events WHERE service_id = ?1 ORDER BY seq DESC", id)
}

func audit(c *Conn, service ID, user *User, action string) error {
	_, err := c.Exec("INSERT INTO team_service_events(service_id, id, display_name, action, created_at) VALUES(?1, ?2, ?3, ?4, ?5)", service, NewID(), user.Name, action, now())
	return err
}

// replay records a successful operation in the same transaction as its changes. On retry
// the caller gets the current service, with access checked again and no extra revision.
func replay(c *Conn, user, op ID, payload []byte) (bool, error) {
	digest := sha256.Sum256(payload)
	var old []byte
	err := c.QueryRow("SELECT digest FROM team_service_ops WHERE user_id = ?1 AND operation_id = ?2", user, op).Scan(&old)
	found, err := noRows(err)
	if err != nil {
		return false, err
	}
	if found {
		if !bytes.Equal(old, digest[:]) {
			return false, conflict("That operation ID has already been used for a different change.")
		}
		return true, nil
	}
	_, err = c.Exec("INSERT INTO team_service_ops(user_id, operation_id, digest, created_at) VALUES(?1, ?2, ?3, ?4)", user, op, digest[:], now())
	return false, err
}
