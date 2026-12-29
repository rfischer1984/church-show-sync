package server

import (
	"database/sql"
	"errors"
	"net/url"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// lastVersionTable is a Go-only table (goOnlyTables): the server version that last opened this
// database successfully (safety_copy.go). 0.24.0a and older don't have it.
const lastVersionTable = `CREATE TABLE IF NOT EXISTS last_version(id INTEGER PRIMARY KEY CHECK(id = 1), version TEXT NOT NULL)`

// lastVersion is the version that last opened the database, or "" when that isn't recorded.
func lastVersion(c *Conn) (version string, err error) {
	has, err := hasTable(c, "last_version")
	if err != nil || !has {
		return "", err
	}
	_, err = noRows(c.QueryRow("SELECT version FROM last_version").Scan(&version))
	return version, err
}

func hasTable(c *Conn, name string) (bool, error) {
	var n int
	err := c.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?1", name).Scan(&n)
	return n > 0, err
}

// lastVersionRecord notes that this version opened the database.
func lastVersionRecord(c *Conn) error {
	if was, err := lastVersion(c); err != nil || was == VersionString {
		return err
	}
	_, err := c.Exec("INSERT INTO last_version(id, version) VALUES(1, ?1) ON CONFLICT(id) DO UPDATE SET version = excluded.version", VersionString)
	return err
}

// readOnly is a database's address for reading it. Closing such a connection leaves a crash's
// unfinished WAL file as it is, where any other one would write it into the database.
func readOnly(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(10000)"
}

// readLive runs f on the live database without changing it.
func readLive(path string, f func(c *Conn) error) error {
	try := func() error {
		d, err := sql.Open("sqlite", readOnly(path))
		if err != nil {
			return err
		}
		defer d.Close()
		return withConn(d, f)
	}
	err := try()
	if e := (*sqlite.Error)(nil); !errors.As(err, &e) || e.Code() != sqlite3.SQLITE_READONLY_ROLLBACK {
		return err
	}
	// A crash in the middle of a save, before the database used a WAL file (just after a
	// restore). SQLite has to undo that half save before anyone can read the database.
	d, err := connect(path)
	if err != nil {
		return err
	}
	if _, err := d.Exec("SELECT COUNT(*) FROM sqlite_master"); err != nil {
		d.Close()
		return err
	}
	if err := d.Close(); err != nil {
		return err
	}
	return try()
}

// dbCopyUnchanged is dbCopyLive without changing the live database: it leaves a crash's unfinished
// WAL file as it is. The copy may be an empty file already.
func dbCopyUnchanged(live, dest string) error {
	return readLive(live, func(c *Conn) error { _, err := c.Exec("VACUUM INTO ?1", dest); return err })
}

// errDamagedCopy is a database copy that didn't pass SQLite's check.
var errDamagedCopy = errors.New("the copy didn't pass its check")

// isDamaged: SQLite found the database itself damaged, or a copy of it was.
func isDamaged(err error) bool {
	if errors.Is(err, errDamagedCopy) {
		return true
	}
	var e *sqlite.Error
	return errors.As(err, &e) && (e.Code()&0xff == sqlite3.SQLITE_CORRUPT || e.Code()&0xff == sqlite3.SQLITE_NOTADB)
}

// databaseUse is what the Safety Copy needs to know about the live database.
type databaseUse struct {
	version string // lastVersion
	schema  int
	size    int64
	empty   bool // no tables yet
}

func databaseUseOf(c *Conn) (u databaseUse, err error) {
	if err = c.QueryRow("SELECT COUNT(*) = 0 FROM sqlite_master").Scan(&u.empty); err != nil || u.empty {
		return u, err
	}
	if u.schema, err = userVersion(c); err != nil {
		return u, err
	}
	if err = c.QueryRow("SELECT page_count * page_size FROM pragma_page_count, pragma_page_size").Scan(&u.size); err != nil {
		return u, err
	}
	u.version, err = lastVersion(c)
	return u, err
}

// dbUsedSince: somebody used this database after the Safety Copy was made. Every save by an
// account or a computer changes one of these tables. A start that failed changes none of them.
func dbUsedSince(c *Conn, safetyCopy string) (used bool, err error) {
	if _, err := c.Exec("ATTACH DATABASE ?1 AS safety", backupAddress(safetyCopy)); err != nil {
		return false, err
	}
	defer func() {
		_, derr := c.Exec("DETACH DATABASE safety")
		err = errors.Join(err, derr)
	}()
	for _, t := range []string{"meta", "users", "devices"} {
		if err := c.QueryRow("SELECT EXISTS(SELECT * FROM main." + t + " EXCEPT SELECT * FROM safety." + t + ") OR EXISTS(SELECT * FROM safety." + t + " EXCEPT SELECT * FROM main." + t + ")").Scan(&used); err != nil || used {
			return used, err
		}
	}
	return false, nil
}
