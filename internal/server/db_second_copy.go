package server

import (
	"database/sql"
	"errors"
	"os"
)

// secondCopyTables are Go-only tables (goOnlyTables) for the Second Copy (second_copy.go).
//
// server_id is this server's own ID, made once. It's in every backup, so a server restored from
// one is the same server to the folder that holds its Second Copy.
//
// second_copy is one row: folder is what an admin saved ("" for off, null when nothing is
// saved), and status_for is the folder the saved backup status is about.
//
// second_copy_marked is every folder this server has put its marker in.
const secondCopyTables = serverIDTables + `
             INSERT OR IGNORE INTO server_id(id, server) VALUES(1, lower(hex(randomblob(16))));` + secondCopyTable

const secondCopyTable = `
             CREATE TABLE IF NOT EXISTS second_copy(
                id INTEGER PRIMARY KEY CHECK(id = 1), folder TEXT, updated INTEGER NOT NULL DEFAULT 0,
                updated_by TEXT NOT NULL DEFAULT '', status_for TEXT NOT NULL DEFAULT '');`

const serverIDTables = `CREATE TABLE IF NOT EXISTS server_id(id INTEGER PRIMARY KEY CHECK(id = 1), server TEXT NOT NULL);
             CREATE TABLE IF NOT EXISTS second_copy_marked(folder TEXT PRIMARY KEY);`

func serverID(c *Conn) (string, error) {
	var id string
	err := c.QueryRow("SELECT server FROM server_id").Scan(&id)
	return id, err
}

// secondCopyLoad is the Second Copy's setting: the saved one, or else the setup file's.
func secondCopyLoad(c *Conn, cfg *Config) (secondCopySetting, error) {
	set := secondCopyFromSetup(cfg)
	var folder sql.NullString
	var updated int64
	var by string
	err := c.QueryRow("SELECT folder, updated, updated_by FROM second_copy").Scan(&folder, &updated, &by)
	if ok, err := noRows(err); !ok || !folder.Valid {
		return set, err
	}
	return secondCopySetting{Folder: folder.String, Source: "saved", Updated: &updated, UpdatedBy: by}, nil
}

// secondCopySave saves an admin's choice (null: back to the setup file's) and records it.
// marked says this server's marker is in the folder now.
func secondCopySave(c *Conn, cfg *Config, folder *string, marked bool, by *User, t int64) error {
	return c.Tx(true, func() error {
		before, err := secondCopyLoad(c, cfg)
		if err != nil {
			return err
		}
		if _, err := c.Exec(`INSERT INTO second_copy(id, folder, updated, updated_by) VALUES(1, ?1, ?2, ?3)
             ON CONFLICT(id) DO UPDATE SET folder = excluded.folder, updated = excluded.updated, updated_by = excluded.updated_by`,
			folder, t, by.Name); err != nil {
			return err
		}
		if marked {
			if err := secondCopyMark(c, *folder); err != nil {
				return err
			}
		}
		after, err := secondCopyLoad(c, cfg)
		if err != nil {
			return err
		}
		if err := secondCopyFollow(c, after.Folder); err != nil || before.Folder == after.Folder {
			return err
		}
		return activityRecord(c, t, storedSettingChanged, by.ID, activityDetail{By: by.Name, Setting: "the Second Copy folder",
			From: folderWords(before.Folder), To: folderWords(after.Folder)})
	})
}

func folderWords(folder string) string {
	if folder == "" {
		return "off"
	}
	return folder
}

// secondCopyFollow forgets the saved backup status when it's about another folder than this one.
func secondCopyFollow(c *Conn, folder string) error {
	var about string
	err := c.QueryRow("SELECT status_for FROM second_copy").Scan(&about)
	if _, err := noRows(err); err != nil || about == folder {
		return err
	}
	if _, err := c.Exec(`INSERT INTO second_copy(id, status_for) VALUES(1, ?1)
         ON CONFLICT(id) DO UPDATE SET status_for = excluded.status_for`, folder); err != nil {
		return err
	}
	_, err = c.Exec("DELETE FROM backup_status WHERE place = ?1", secondCopyBackups)
	return err
}

func secondCopyMark(c *Conn, folder string) error {
	_, err := c.Exec("INSERT OR IGNORE INTO second_copy_marked(folder) VALUES(?1)", folder)
	return err
}

func secondCopyMarked(c *Conn, folder string) (bool, error) {
	var n int
	err := c.QueryRow("SELECT COUNT(*) FROM second_copy_marked WHERE folder = ?1", folder).Scan(&n)
	return n > 0, err
}

// dbKeepBackupSettings runs before a staged restore goes in place, for what a backup from before
// 0.24 doesn't have. It gets the live database's server ID, so the Second Copy goes on after the
// restore, and its Second Copy folder and email settings, which would otherwise be off without
// anyone noticing. A backup that has them keeps its own. The folders that were marked are added
// either way, so an unplugged drive is still noticed. In the same way, an update check that was
// turned off (update_check.go) stays off after a backup from before 0.25, and Local Connections stay as they are after one from
// before 0.26.
func dbKeepBackupSettings(staged, live string) error {
	if _, err := os.Stat(live); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	d, err := connect(staged)
	if err != nil {
		return err
	}
	err = withConn(d, func(c *Conn) error {
		if _, err := c.Exec("ATTACH DATABASE ?1 AS live", live); err != nil {
			return err
		}
		has := func(master, table string) (bool, error) {
			var n int
			err := c.QueryRow("SELECT COUNT(*) FROM "+master+" WHERE type = 'table' AND name = ?1", table).Scan(&n)
			return n > 0, err
		}
		if err := c.Tx(false, func() error {
			for _, t := range []struct {
				name    string
				anyway  bool // also when the backup has the table
				addRows string
			}{
				{"server_id", true, serverIDTables + "INSERT OR IGNORE INTO main.server_id SELECT * FROM live.server_id"},
				{"second_copy_marked", true, serverIDTables + "INSERT OR IGNORE INTO main.second_copy_marked SELECT * FROM live.second_copy_marked"},
				{"second_copy", false, secondCopyTable + "INSERT INTO main.second_copy(id, folder, updated, updated_by) SELECT id, folder, updated, updated_by FROM live.second_copy"},
				{"mail_settings", false, mailTable + "; INSERT INTO main.mail_settings SELECT * FROM live.mail_settings"},
				// Whether the update check is on, for a backup from before there was one. Then its last
				// check, so a restore doesn't ask again the same day.
				{"update_check", false, settingsTable + "; INSERT OR IGNORE INTO main.server_settings SELECT * FROM live.server_settings WHERE key = 'update_check'"},
				{"update_check", true, updateCheckTable + "; INSERT OR REPLACE INTO main.update_check SELECT * FROM live.update_check"},
				{"local_settings", false, localTable + "; INSERT INTO main.local_settings SELECT * FROM live.local_settings"},
			} {
				inLive, err := has("live.sqlite_master", t.name)
				if err != nil {
					return err
				}
				inBackup, err := has("main.sqlite_master", t.name)
				if err != nil {
					return err
				}
				if !inLive || inBackup && !t.anyway {
					continue
				}
				if err := c.ExecBatch(t.addRows); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		return c.ExecBatch("DETACH DATABASE live;")
	})
	d.Close()
	if err != nil {
		return err
	}
	return syncFile(staged)
}
