package server

import "encoding/json"

// backupStatusTable is a Go-only table (goOnlyTables): one row for each place backups are
// kept. status is JSON, see BackupStatus (backup_status.go).
const backupStatusTable = `CREATE TABLE IF NOT EXISTS backup_status(place TEXT PRIMARY KEY, status TEXT NOT NULL)`

// backupStatusLoad is a place's saved status, empty when it has none.
func backupStatusLoad(c *Conn, place backupPlace) (BackupStatus, error) {
	var s BackupStatus
	var text string
	err := c.QueryRow("SELECT status FROM backup_status WHERE place = ?1", place).Scan(&text)
	if ok, err := noRows(err); !ok {
		return s, err
	}
	err = json.Unmarshal([]byte(text), &s)
	return s, err
}

// backupStatusSave saves a place's status at time t. The activity gets one line when backups
// start failing and one when they work again (file is the backup that did, "" after a repair), not one a try.
func backupStatusSave(c *Conn, t int64, place backupPlace, next BackupStatus, file string) error {
	text, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return c.Tx(true, func() error {
		before, err := backupStatusLoad(c, place)
		if err != nil {
			return err
		}
		if _, err := c.Exec(`INSERT INTO backup_status(place, status) VALUES(?1, ?2)
             ON CONFLICT(place) DO UPDATE SET status = excluded.status`, place, string(text)); err != nil {
			return err
		}
		switch was, is := before.trouble(), next.trouble(); {
		case was == nil && is != nil:
			return activityRecord(c, is.Since, storedBackupFailed, "", activityDetail{Place: place, Reason: is.Reason})
		case was != nil && is == nil:
			return activityRecord(c, t, storedBackupRecovered, "", activityDetail{Place: place, File: file})
		}
		return nil
	})
}
