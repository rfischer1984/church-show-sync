package server

// updateCheckTable is a Go-only one-row table (goOnlyTables) for the check for a newer Server
// Version (update_check.go): when it was last tried and last worked, and the version it found
// ready then ("" for none).
const updateCheckTable = `CREATE TABLE IF NOT EXISTS update_check(
             id INTEGER PRIMARY KEY CHECK(id = 1), tried INTEGER NOT NULL, worked INTEGER NOT NULL DEFAULT 0, version TEXT NOT NULL DEFAULT '')`

// updateCheckRow is the row, all empty before the first check.
type updateCheckRow struct {
	tried, worked int64
	version       Version
}

func updateCheckLoad(c *Conn) (r updateCheckRow, err error) {
	_, err = noRows(c.QueryRow("SELECT tried, worked, version FROM update_check").Scan(&r.tried, &r.worked, &r.version))
	return r, err
}

// updateCheckTry records a check at time t and reports true, unless one was tried in the day
// before. A last try in the future is a clock that was wrong, and doesn't count.
func updateCheckTry(c *Conn, t int64) (bool, error) {
	n, err := c.Changed(`INSERT INTO update_check(id, tried) VALUES(1, ?1)
         ON CONFLICT(id) DO UPDATE SET tried = excluded.tried WHERE tried <= excluded.tried - ?2 OR tried > excluded.tried`, t, day)
	return n > 0, err
}

func updateCheckWorked(c *Conn, t int64, ready Version) error {
	_, err := c.Exec("UPDATE update_check SET worked = ?1, version = ?2", t, ready)
	return err
}
