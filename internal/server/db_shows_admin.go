package server

// What the admin page's Shows page reads: Church Show's services in Team Libraries, with their
// saved versions and attached files. Read only. Personal libraries aren't part of it.

import "database/sql"

// AdminShow is one team service as the Shows page lists it. Files and Size are the current
// version's attached files.
type AdminShow struct {
	ID        ID      `json:"id"`
	Name      string  `json:"name"`
	Date      *string `json:"date,omitempty"`
	Time      *string `json:"time,omitempty"`
	TeamID    ID      `json:"team_id"`
	TeamName  string  `json:"team_name"`
	OwnerID   ID      `json:"owner_id"`
	OwnerName string  `json:"owner_name"`
	Revision  int64   `json:"revision"`
	UpdatedAt int64   `json:"updated_at"`
	UpdatedBy string  `json:"updated_by"`
	Versions  int64   `json:"versions"`
	Files     int64   `json:"files"`
	Size      int64   `json:"size"`
}

type AdminShows struct {
	Shows []AdminShow `json:"shows"`
}

// ShowFile is a file attached to a show's current version. Size is 0 when the server doesn't
// have the file.
type ShowFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// AdminShowDetails is one show with its saved versions (newest first), attached files and
// activity (newest first).
type AdminShowDetails struct {
	AdminShow
	History     []versionSummary `json:"history"`
	Attachments []ShowFile       `json:"attachments"`
	Activity    []serviceEvent   `json:"activity"`
}

// serviceNameSQL is a service's name from its version v's saved list, NULL when the list doesn't
// have it as text.
var serviceNameSQL = jsonText("v.body", "'$.list.name'")

// serviceListSQL lists team services with what the Shows page and /v1/admin/team-services
// show; scanAdminShow reads a row. The name, date and time are NULL when the saved list
// doesn't have them as text.
func serviceListSQL(where, order string) string {
	return `SELECT s.id, ` + serviceNameSQL + ` AS service_name,
                ` + jsonText("v.body", "'$.list.date'") + ` AS service_date,
                ` + jsonText("v.body", "'$.list.time'") + ` AS service_time,
                t.id, t.name AS team_name, u.id, u.name, s.revision, v.updated_at, v.updated_by,
                (SELECT COUNT(*) FROM team_service_versions x WHERE x.service_id = s.id),
                (SELECT COUNT(*) FROM team_service_refs r WHERE r.service_id = s.id AND r.revision = s.revision),
                (SELECT COALESCE(SUM(b.size), 0) FROM team_service_refs r JOIN blobs b ON b.hash = r.hash
                  WHERE r.service_id = s.id AND r.revision = s.revision)
         FROM team_services s
         JOIN team_service_versions v ON v.service_id = s.id AND v.revision = s.revision
         JOIN teams t ON t.id = s.team_id
         JOIN users u ON u.id = s.owner_id
         ` + where + ` ORDER BY ` + order
}

func scanAdminShow(r scanner) (AdminShow, error) {
	var s AdminShow
	var name sql.NullString
	err := r.Scan(&s.ID, &name, &s.Date, &s.Time, &s.TeamID, &s.TeamName, &s.OwnerID, &s.OwnerName,
		&s.Revision, &s.UpdatedAt, &s.UpdatedBy, &s.Versions, &s.Files, &s.Size)
	s.Name = name.String
	return s, err
}

func showsAdminList(c *Conn) (*AdminShows, error) {
	list, err := queryAll(c, scanAdminShow, serviceListSQL("",
		"service_date, service_time, service_name COLLATE NOCASE, team_name COLLATE NOCASE, s.id"))
	if err != nil {
		return nil, err
	}
	return &AdminShows{Shows: list}, nil
}

// showsAdminDetails is one show. errNotFound when the team has no service with this id.
func showsAdminDetails(c *Conn, team, id ID) (*AdminShowDetails, error) {
	var out *AdminShowDetails
	err := c.Tx(true, func() error {
		s, err := serviceShow(c, showRef{team, id})
		if err != nil {
			return err
		}
		if s == nil {
			return errNotFound
		}
		out = &AdminShowDetails{AdminShow: *s}
		if out.History, err = serviceVersions(c, id); err != nil {
			return err
		}
		out.Versions = int64(len(out.History))
		out.Attachments, err = queryAll(c, func(r scanner) (f ShowFile, err error) {
			err = r.Scan(&f.Name, &f.Size)
			return
		}, `SELECT COALESCE(`+jsonText("v.body", `'$.files."' || r.hash || '".name'`)+`, '') AS file_name, COALESCE(b.size, 0)
         FROM team_service_refs r
         JOIN team_service_versions v ON v.service_id = r.service_id AND v.revision = r.revision
         LEFT JOIN blobs b ON b.hash = r.hash
         WHERE r.service_id = ?1 AND r.revision = ?2
         ORDER BY file_name COLLATE NOCASE, r.hash`, id, s.Revision)
		if err != nil {
			return err
		}
		out.Activity, err = serviceActivity(c, id)
		return err
	})
	return out, err
}
