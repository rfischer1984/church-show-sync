package server

// What an admin knows an uploaded file by, for the lists of Lost Files.

import (
	"cmp"
	"database/sql"
)

// fileKnownAs fills in f's name and where it's used: a release, a show in a Team Library, or a
// library. Personal libraries stay private, as in Sync Activity: the account and the generic
// kind of item, never an item's or a file's name. A file nothing uses says who uploaded it.
func fileKnownAs(c *Conn, f *TroubledFile) error {
	var app Name
	var version string
	err := c.QueryRow("SELECT file_name, app, version FROM releases WHERE file = ?1 ORDER BY published DESC LIMIT 1", f.Hash).Scan(&f.Name, &app, &version)
	if ok, err := noRows(err); err != nil {
		return err
	} else if ok {
		f.Where = appName(app) + " " + version + " (release)"
		return nil
	}

	var name, show sql.NullString
	var team string
	err = c.QueryRow(`SELECT `+jsonText("v.body", `'$.files."' || r.hash || '".name'`)+`, `+serviceNameSQL+`, t.name
         FROM team_service_refs r
         JOIN team_service_versions v ON v.service_id = r.service_id AND v.revision = r.revision
         JOIN team_services s ON s.id = r.service_id
         JOIN teams t ON t.id = s.team_id
         WHERE r.hash = ?1 ORDER BY r.revision = s.revision DESC, v.updated_at DESC LIMIT 1`, f.Hash).Scan(&name, &show, &team)
	if ok, err := noRows(err); err != nil {
		return err
	} else if ok {
		f.Name = name.String
		f.Where = cmp.Or(show.String, "Untitled service") + " (" + team + ")"
		return nil
	}

	var kind, owner string
	var folder sql.NullString
	err = c.QueryRow(`SELECT r.kind, o.name, CASE WHEN r.kind = ?2 AND EXISTS(SELECT 1 FROM share_spaces ss WHERE ss.space_id = r.space_id) THEN `+folderName+` END AS folder_name
         FROM record_refs f
         JOIN records r ON r.app = f.app AND r.space_id = f.space_id AND r.id = f.record_id
         JOIN spaces sp ON sp.id = r.space_id
         JOIN users o ON o.id = sp.owner_id
         WHERE f.hash = ?1 ORDER BY folder_name IS NULL, o.name COLLATE NOCASE, r.id LIMIT 1`, f.Hash, sharesKind).Scan(&kind, &owner, &folder)
	if ok, err := noRows(err); err != nil {
		return err
	} else if ok {
		if folder.Valid {
			f.Where = "Shared folder " + folder.String + " (" + owner + ")"
		} else {
			f.Where = kindWord(kind) + " in " + owner + "'s library"
		}
		return nil
	}

	err = c.QueryRow(`SELECT u.name FROM blob_grants g JOIN users u ON u.id = g.user_id
         WHERE g.hash = ?1 ORDER BY u.name COLLATE NOCASE LIMIT 1`, f.Hash).Scan(&owner)
	if ok, err := noRows(err); !ok {
		return err
	}
	f.Where = "Not in use now. Uploaded by " + owner
	return nil
}
