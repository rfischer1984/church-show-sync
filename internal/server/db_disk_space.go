package server

// lowSpaceTable is a Go-only table (goOnlyTables): when each disk was first found too full for
// the next backup (disk_space.go). The row goes when there's room again.
const lowSpaceTable = `CREATE TABLE IF NOT EXISTS low_space(place TEXT PRIMARY KEY, folder TEXT NOT NULL, since INTEGER NOT NULL, together INTEGER NOT NULL)`

// lowSpaceLoad is a place's saved record, or nil.
func lowSpaceLoad(c *Conn, place backupPlace) (*lowSpaceRecord, error) {
	var r lowSpaceRecord
	err := c.QueryRow("SELECT folder, since, together FROM low_space WHERE place = ?1", place).Scan(&r.folder, &r.since, &r.together)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &r, nil
}

// lowSpaceSave saves a place's record. nil removes it.
func lowSpaceSave(c *Conn, place backupPlace, r *lowSpaceRecord) error {
	if r == nil {
		_, err := c.Exec("DELETE FROM low_space WHERE place = ?1", place)
		return err
	}
	_, err := c.Exec(`INSERT INTO low_space(place, folder, since, together) VALUES(?1, ?2, ?3, ?4)
         ON CONFLICT(place) DO UPDATE SET folder = excluded.folder, since = excluded.since, together = excluded.together`,
		place, r.folder, r.since, r.together)
	return err
}

// backupContents is the live database's size and every uploaded file it records.
func backupContents(c *Conn) (size int64, files []storedFile, err error) {
	if err := c.QueryRow("SELECT page_count * page_size FROM pragma_page_count, pragma_page_size").Scan(&size); err != nil {
		return 0, nil, err
	}
	files, err = queryAll(c, func(r scanner) (f storedFile, err error) {
		err = r.Scan(&f.hash, &f.size)
		return
	}, "SELECT hash, size FROM blobs")
	return size, files, err
}
