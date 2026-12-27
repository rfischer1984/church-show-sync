package server

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// migratePlannerTemplates makes this part of the database.
func migratePlannerTemplates(c *Conn) error {
	return c.ExecBatch(`CREATE TABLE planner_templates (
            id TEXT PRIMARY KEY,
            team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
            owner_id TEXT NOT NULL REFERENCES users(id),
            name TEXT NOT NULL,
            sections TEXT NOT NULL,
            weekly_day INTEGER,
            weekly_time TEXT,
            CHECK((weekly_day IS NULL AND weekly_time IS NULL) OR
                  (weekly_day IS NOT NULL AND weekly_day BETWEEN 1 AND 7 AND weekly_time IS NOT NULL))
         );
         CREATE INDEX planner_templates_team ON planner_templates(team_id, name COLLATE NOCASE, id);
         -- Service IDs intentionally have no foreign key. Moving or deleting a service
         -- must not erase the fact that this scheduled date was already produced.
         CREATE TABLE planner_template_occurrences (
            template_id TEXT NOT NULL REFERENCES planner_templates(id) ON DELETE CASCADE,
            scheduled_date TEXT NOT NULL,
            service_id TEXT NOT NULL UNIQUE,
            PRIMARY KEY(template_id, scheduled_date)
         );
         -- Keep the original response even if the template is edited or deleted.
         CREATE TABLE planner_template_create_ops (
            team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
            user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
            operation_id TEXT NOT NULL,
            digest BLOB NOT NULL,
            response TEXT NOT NULL,
            PRIMARY KEY(team_id, user_id, operation_id)
         );`)
}

// ------------------------------------------------------------------ team templates

// Team-owned templates and the ledger of weekly services made from them (MaintainTemplates
// keeps every schedule filled). Saving a template makes its next eight weeks here.

const weeksAhead = 8
const templateColumns = "id, team_id, owner_id, name, sections, weekly_day, weekly_time"

// SectionKind is what a template section is for (checked on decode).
type SectionKind string

var sectionKinds = []string{"worship", "message", "announcements", "loop", "other"}

func init() {
	checkedTypes[reflect.TypeFor[SectionKind]()] = func(s string) error {
		if slices.Contains(sectionKinds, s) {
			return nil
		}
		return fmt.Errorf("unknown variant `%s`, expected one of `worship`, `message`, `announcements`, `loop`, `other`", s)
	}
}

type TemplateSection struct {
	Name string      `json:"name"`
	Kind SectionKind `json:"kind" serde:"default"`
}

// kind is the section's kind; one sent without a kind is "other".
func (s TemplateSection) kind() SectionKind {
	if s.Kind == "" {
		return "other"
	}
	return s.Kind
}

type Weekly struct {
	Weekday uint32 `json:"weekday"`
	Time    string `json:"time"`
}

type Draft struct {
	Name     string            `json:"name"`
	Sections []TemplateSection `json:"sections"`
	Weekly   *Weekly           `json:"weekly"`
}

func (d Draft) fields() []kv {
	sections := make([]json.RawMessage, len(d.Sections))
	for i, s := range d.Sections {
		b, _ := marshalOrdered([]kv{{"name", s.Name}, {"kind", s.kind()}})
		sections[i] = b
	}
	var weekly any
	if d.Weekly != nil {
		b, _ := marshalOrdered([]kv{{"weekday", d.Weekly.Weekday}, {"time", d.Weekly.Time}})
		weekly = json.RawMessage(b)
	}
	return []kv{{"name", d.Name}, {"sections", sections}, {"weekly", weekly}}
}

// JSON is serde_json::to_vec(&Draft).
func (d Draft) JSON() []byte {
	b, _ := marshalOrdered(d.fields())
	return b
}

func validTemplateName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 80 && !strings.ContainsFunc(name, unicode.IsControl)
}

func (d Draft) validated() (Draft, error) {
	d.Name = strings.TrimSpace(d.Name)
	if !validTemplateName(d.Name) {
		return d, invalid("Enter a template name of up to 80 characters.")
	}
	if len(d.Sections) > 200 {
		return d, invalid("A template can have up to 200 sections.")
	}
	sections := make([]TemplateSection, len(d.Sections))
	for i, s := range d.Sections {
		s.Name = strings.TrimSpace(s.Name)
		if !validTemplateName(s.Name) {
			return d, invalid("Enter a name of up to 80 characters for each section.")
		}
		s.Kind = s.kind()
		sections[i] = s
	}
	d.Sections = sections
	if w := d.Weekly; w != nil {
		if w.Weekday < 1 || w.Weekday > 7 {
			return d, invalid("Choose a weekday from Monday (1) to Sunday (7).")
		}
		if !validTime(w.Time) {
			return d, invalid("Enter a weekly time in 24-hour HH:MM format.")
		}
	}
	return d, nil
}

type Template struct {
	ID      ID
	TeamID  ID
	OwnerID ID
	Draft   Draft
}

func (t *Template) MarshalJSON() ([]byte, error) {
	return marshalOrdered(append([]kv{{"id", t.ID}, {"team_id", t.TeamID}, {"owner_id", t.OwnerID}}, t.Draft.fields()...))
}

type Templates struct {
	Templates []*Template `json:"templates"`
	CanManage bool        `json:"can_manage"`
}

func scanTemplate(r scanner) (*Template, error) {
	var t Template
	var sections string
	var day sql.NullInt64
	var at sql.NullString
	if err := r.Scan(&t.ID, &t.TeamID, &t.OwnerID, &t.Draft.Name, &sections, &day, &at); err != nil {
		return nil, err
	}
	tree, err := parseJSONTree([]byte(sections))
	if err != nil {
		return nil, err
	}
	if err := fromValue(tree, &t.Draft.Sections); err != nil {
		return nil, err
	}
	if day.Valid {
		t.Draft.Weekly = &Weekly{Weekday: uint32(day.Int64), Time: at.String}
	}
	return &t, nil
}

func loadTemplate(c *Conn, team, id ID) (*Template, error) {
	t, err := scanTemplate(c.QueryRow("SELECT "+templateColumns+" FROM planner_templates WHERE team_id = ?1 AND id = ?2", team, id))
	if ok, err := noRows(err); !ok {
		if err != nil {
			return nil, err
		}
		return nil, errNotFound
	}
	return t, nil
}

func templateAccess(c *Conn, s *Session, team ID) (*User, bool, error) {
	if s.App != "churchshow" {
		return nil, false, errForbidden
	}
	u, err := accountsUser(c, s.User.ID)
	if err != nil {
		return nil, false, err
	}
	if u == nil || u.Disabled {
		return nil, false, errForbidden
	}
	lead, err := teamsMember(c, team, u.ID)
	if err != nil {
		return nil, false, err
	}
	if lead == nil {
		return nil, false, errForbidden
	}
	return u, u.Admin || *lead, nil
}

func templateManager(c *Conn, s *Session, team ID) (*User, error) {
	u, can, err := templateAccess(c, s, team)
	if err != nil {
		return nil, err
	}
	if !can {
		return nil, errForbidden
	}
	return u, nil
}

func templatesList(c *Conn, s *Session, team ID) (*Templates, error) {
	_, can, err := templateAccess(c, s, team)
	if err != nil {
		return nil, err
	}
	rows, err := c.Query("SELECT "+templateColumns+" FROM planner_templates WHERE team_id = ?1 ORDER BY name COLLATE NOCASE, id", team)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &Templates{Templates: []*Template{}, CanManage: can}
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out.Templates = append(out.Templates, t)
	}
	return out, rows.Err()
}

func templatesGet(c *Conn, s *Session, team, id ID) (*Template, error) {
	if _, _, err := templateAccess(c, s, team); err != nil {
		return nil, err
	}
	return loadTemplate(c, team, id)
}

// templatesCreate answers with the new template as serde_json::Value prints it (keys
// sorted), which is also what a retry with the same operation id gets back.
func templatesCreate(c *Conn, s *Session, team, op ID, draft Draft) (string, error) {
	var out string
	err := c.Tx(true, func() error {
		u, err := templateManager(c, s, team)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(draft.JSON())
		var previous []byte
		var response string
		err = c.QueryRow(`SELECT digest, response FROM planner_template_create_ops
         WHERE team_id = ?1 AND user_id = ?2 AND operation_id = ?3`, team, u.ID, op).Scan(&previous, &response)
		found, err := noRows(err)
		if err != nil {
			return err
		}
		if found {
			if !bytes.Equal(previous, digest[:]) {
				return conflict("That operation ID was already used to create a template with different values.")
			}
			tree, err := parseJSONTree([]byte(response))
			if err != nil {
				return err
			}
			out = canonicalJSON(tree)
			return errRollback
		}
		valid, err := draft.validated()
		if err != nil {
			return err
		}
		t := &Template{ID: NewID(), TeamID: team, OwnerID: u.ID, Draft: valid}
		if err := saveTemplate(c, t, true); err != nil {
			return err
		}
		b, err := t.MarshalJSON()
		if err != nil {
			return err
		}
		tree, err := parseJSONTree(b)
		if err != nil {
			return err
		}
		out = canonicalJSON(tree)
		_, err = c.Exec(`INSERT INTO planner_template_create_ops(team_id, user_id, operation_id, digest, response)
         VALUES(?1, ?2, ?3, ?4, ?5)`, t.TeamID, t.OwnerID, op, digest[:], out)
		return err
	})
	return out, err
}

func templatesUpdate(c *Conn, s *Session, team, id ID, draft Draft) (*Template, error) {
	var out *Template
	err := c.Tx(true, func() error {
		u, err := templateManager(c, s, team)
		if err != nil {
			return err
		}
		valid, err := draft.validated()
		if err != nil {
			return err
		}
		current, err := loadTemplate(c, team, id)
		if err != nil {
			return err
		}
		owner := u.ID
		m, err := teamsMember(c, team, current.OwnerID)
		if err != nil {
			return err
		}
		if m != nil {
			owner = current.OwnerID
		}
		out = &Template{ID: id, TeamID: team, OwnerID: owner, Draft: valid}
		return saveTemplate(c, out, false)
	})
	return out, err
}

func saveTemplate(c *Conn, t *Template, isNew bool) error {
	sections := make([]json.RawMessage, len(t.Draft.Sections))
	for i, s := range t.Draft.Sections {
		sections[i], _ = marshalOrdered([]kv{{"name", s.Name}, {"kind", s.kind()}})
	}
	sj, err := marshalJSON(sections)
	if err != nil {
		return err
	}
	var day, at any
	if w := t.Draft.Weekly; w != nil {
		day, at = int64(w.Weekday), w.Time
	}
	q := `UPDATE planner_templates SET owner_id = ?3, name = ?4, sections = ?5,
            weekly_day = ?6, weekly_time = ?7 WHERE id = ?1 AND team_id = ?2`
	if isNew {
		q = `INSERT INTO planner_templates(id, team_id, owner_id, name, sections, weekly_day, weekly_time)
         VALUES(?1, ?2, ?3, ?4, ?5, ?6, ?7)`
	}
	if _, err := c.Exec(q, t.ID, t.TeamID, t.OwnerID, t.Draft.Name, string(sj), day, at); err != nil {
		return err
	}
	_, err = produceTemplate(c, t, time.Now().UTC())
	return err
}

func templatesDelete(c *Conn, s *Session, team, id ID) error {
	return c.Tx(true, func() error {
		if _, err := templateManager(c, s, team); err != nil {
			return err
		}
		n, err := c.Changed("DELETE FROM planner_templates WHERE team_id = ?1 AND id = ?2", team, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return nil
	})
}

// produceTemplate makes the weekly services of the next eight weeks that haven't been made.
func produceTemplate(c *Conn, t *Template, today time.Time) (int, error) {
	w := t.Draft.Weekly
	if w == nil {
		return 0, nil
	}
	ownerID, err := activeTemplateOwner(c, t)
	if err != nil {
		return 0, err
	}
	if ownerID == nil {
		slog.Warn("Weekly template " + string(t.ID) + " has no active owner or team lead; no new services were made")
		return 0, nil
	}
	owner, err := accountsUser(c, *ownerID)
	if err != nil || owner == nil {
		return 0, err
	}
	fromMonday := (int(today.Weekday())+6)%7 + 1
	offset := (7 + int(w.Weekday) - fromMonday) % 7
	created := 0
	for week := range weeksAhead {
		date := today.AddDate(0, 0, offset+7*week).Format("2006-01-02")
		serviceID := NewID()
		claimed, err := c.Changed(`INSERT INTO planner_template_occurrences(template_id, scheduled_date, service_id) VALUES(?1, ?2, ?3)
             ON CONFLICT(template_id, scheduled_date) DO NOTHING`, t.ID, date, serviceID)
		if err != nil {
			return 0, err
		}
		if claimed == 1 {
			if err := insertService(c, t.TeamID, serviceID, owner, templateService(t, w, serviceID, date), hashSet{}); err != nil {
				return 0, err
			}
			created++
		}
	}
	return created, nil
}

// activeTemplateOwner is the template's owner while they are an active member, otherwise an
// active lead or member admin of the team, who then takes the template over so the weekly
// services keep coming.
func activeTemplateOwner(c *Conn, t *Template) (*ID, error) {
	m, err := teamsMember(c, t.TeamID, t.OwnerID)
	if err != nil {
		return nil, err
	}
	if m != nil {
		return &t.OwnerID, nil
	}
	var manager ID
	err = c.QueryRow(`SELECT u.id FROM team_members m JOIN users u ON u.id = m.user_id
             WHERE m.team_id = ?1 AND u.disabled = 0 AND (m.lead = 1 OR u.admin = 1)
             ORDER BY m.lead DESC, u.name, u.id LIMIT 1`, t.TeamID).Scan(&manager)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	if _, err := c.Exec("UPDATE planner_templates SET owner_id = ?1 WHERE id = ?2", manager, t.ID); err != nil {
		return nil, err
	}
	return &manager, nil
}

func templateService(t *Template, w *Weekly, id ID, date string) Portable {
	items := make([]any, len(t.Draft.Sections))
	for i, s := range t.Draft.Sections {
		items[i] = object{"name": s.Name, "src": "section:" + s.Name, "kind": string(s.kind()), "sid": string(NewID())}
	}
	return Portable{
		List:  object{"id": string(id), "name": t.Draft.Name, "date": date, "time": w.Time, "items": items},
		Files: map[BlobHash]object{},
	}
}

// produceTemplates makes any missing weekly services of every weekly template, so the next
// eight weeks stay filled as time passes. It returns how many it made for each team that got any.
func produceTemplates(c *Conn) (map[ID]int, error) {
	today := time.Now().UTC()
	created := map[ID]int{}
	err := c.Tx(true, func() error {
		rows, err := c.Query("SELECT " + templateColumns + " FROM planner_templates WHERE weekly_day IS NOT NULL")
		if err != nil {
			return err
		}
		var templates []*Template
		for rows.Next() {
			t, err := scanTemplate(rows)
			if err != nil {
				rows.Close()
				return err
			}
			templates = append(templates, t)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, t := range templates {
			n, err := produceTemplate(c, t, today)
			if err != nil {
				return err
			}
			if n > 0 {
				created[t.TeamID] += n
			}
		}
		return nil
	})
	return created, err
}

// MaintainTemplates extends weekly template schedules at start and every 15 minutes after,
// until stop closes.
func MaintainTemplates(a *App, stop <-chan struct{}) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for first := true; ; first = false {
		if !first {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
		guarded("template upkeep", func() {
			var created map[ID]int
			err := a.DB.Run(func(c *Conn) (err error) { created, err = produceTemplates(c); return })
			if err != nil {
				slog.Error("Could not extend Planner schedules: " + err.Error())
			} else if len(created) > 0 {
				total := 0
				for _, n := range created {
					total += n
				}
				slog.Info(fmt.Sprintf("Created %d scheduled Planner services", total))
				a.signalTeams("", slices.Collect(maps.Keys(created)))
			}
		})
	}
}
