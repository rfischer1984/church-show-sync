package server

// Everything stored in SQLite. SQL lives only in the db_*.go files. Other
// files call one named function per DB.Run, with no logic of their own inside the closure.
//
// One connection, behind one lock: writes and reads never overlap, so a change's seq is
// always its commit order and a page of changes is always a consistent snapshot.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Schema is the database's user_version.
const Schema = 7

// DB is the server's one SQLite connection.
type DB struct {
	sql *sql.DB
	mu  sync.Mutex
}

// Conn is the connection while a DB.Run holds it. Transactions are plain BEGIN/COMMIT on it,
// so a function can be called inside a caller's transaction or on its own.
type Conn struct {
	ctx context.Context
	c   *sql.Conn
}

func dsn(path string) string {
	// FULL: a commit the server answered "ok" for survives a power cut, so seq numbers a
	// device has seen are never handed out twice.
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(FULL)")
	q.Add("_pragma", "busy_timeout(10000)")
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?" + q.Encode()
}

// connect opens a database file with the server's settings; one connection.
func connect(path string) (*sql.DB, error) {
	d, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, fmt.Errorf("can't open the database at %s: %w", path, err)
	}
	d.SetMaxOpenConns(1)
	d.SetMaxIdleConns(1)
	d.SetConnMaxLifetime(0)
	if err := d.Ping(); err != nil {
		d.Close()
		return nil, fmt.Errorf("can't open the database at %s: %w", path, err)
	}
	return d, nil
}

// goOnlyTables are tables and indexes only the Go server uses. They're made with CREATE … IF
// NOT EXISTS when the database opens, outside the numbered migrations: user_version stays 7,
// because the Rust server refuses a database with a newer user_version, and it ignores tables
// and indexes it doesn't know (SQLite keeps the indexes up to date for it), so switching back
// still works.
var goOnlyTables = []string{serviceModeTable, activityTable, activityIndexes, settingsTable, deviceInfoTable, mailTable, backupStatusTable, secondCopyTables, lowSpaceTable, backupEmailsTable, updateCheckTable, localTable, lastVersionTable}

// errNewerDatabase: the database's schema is newer than this server knows.
var errNewerDatabase = errors.New("this database was made by a newer version of Church Show Sync")

// OpenDB opens (and if needed creates and migrates) the database. If another version used it
// last, a Safety Copy comes first (safety_copy.go).
func OpenDB(path string) (*DB, error) {
	if err := ensureSafetyCopy(path); err != nil {
		return nil, err
	}
	d, err := connect(path)
	if err != nil {
		return nil, err
	}
	db := &DB{sql: d}
	err = db.Run(func(c *Conn) error {
		if _, err := c.Exec("PRAGMA journal_mode=WAL;"); err != nil {
			return err
		}
		if err := migrate(c); err != nil {
			return err
		}
		for _, table := range goOnlyTables {
			if err := c.ExecBatch(table); err != nil {
				return err
			}
		}
		// Computers the Rust server signed out while it ran.
		if err := deviceInfoForget(c); err != nil {
			return err
		}
		return lastVersionRecord(c)
	})
	if err != nil {
		d.Close()
		return nil, err
	}
	return db, nil
}

// Close closes the connection.
func (db *DB) Close() error { return db.sql.Close() }

// Run runs f with the connection, one caller at a time.
func (db *DB) Run(f func(c *Conn) error) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	ctx := context.Background()
	conn, err := db.sql.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return f(&Conn{ctx: ctx, c: conn})
}

func withConn(d *sql.DB, f func(c *Conn) error) error {
	ctx := context.Background()
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return f(&Conn{ctx: ctx, c: conn})
}

func (c *Conn) Exec(q string, args ...any) (sql.Result, error) {
	return c.c.ExecContext(c.ctx, q, args...)
}

// ExecBatch runs several statements, like rusqlite's execute_batch.
func (c *Conn) ExecBatch(q string) error {
	_, err := c.c.ExecContext(c.ctx, q)
	return err
}

// Changed runs a statement and gives the number of rows it changed.
func (c *Conn) Changed(q string, args ...any) (int64, error) {
	r, err := c.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (c *Conn) Query(q string, args ...any) (*sql.Rows, error) {
	return c.c.QueryContext(c.ctx, q, args...)
}

func (c *Conn) QueryRow(q string, args ...any) *sql.Row {
	return c.c.QueryRowContext(c.ctx, q, args...)
}

// errRollback ends a Tx without committing and without an error (Rust's dropped Transaction).
var errRollback = errors.New("rollback")

// Tx runs f in a transaction (BEGIN IMMEDIATE when immediate, else a deferred BEGIN),
// committing when f returns nil and rolling back otherwise. f returning errRollback rolls
// back and makes Tx return nil.
func (c *Conn) Tx(immediate bool, f func() error) (err error) {
	begin := "BEGIN"
	if immediate {
		begin = "BEGIN IMMEDIATE"
	}
	if _, err := c.Exec(begin); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_, _ = c.Exec("ROLLBACK")
		}
	}()
	if err := f(); err != nil {
		done = true
		_, _ = c.Exec("ROLLBACK")
		if errors.Is(err, errRollback) {
			return nil
		}
		return err
	}
	if _, err := c.Exec("COMMIT"); err != nil {
		return err
	}
	done = true
	return nil
}

// noRows turns sql.ErrNoRows into found=false (rusqlite's `.optional()`).
func noRows(err error) (bool, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func userVersion(c *Conn) (int, error) {
	var v int
	err := c.QueryRow("PRAGMA user_version").Scan(&v)
	return v, err
}

func migrate(c *Conn) error {
	version, err := userVersion(c)
	if err != nil {
		return err
	}
	if version == Schema {
		return nil
	}
	// Read again after taking the write lock in case another process migrated first.
	return c.Tx(true, func() error {
		v, err := userVersion(c)
		if err != nil {
			return err
		}
		if v > Schema {
			return errNewerDatabase
		}
		if v < 1 {
			if err := c.ExecBatch(schemaV1); err != nil {
				return err
			}
			if _, err := c.Exec("INSERT INTO meta(id, seq, epoch) VALUES(1, 0, ?1)", newUUID()); err != nil {
				return err
			}
		}
		steps := []struct {
			to  int
			run []func(*Conn) error
		}{
			{2, []func(*Conn) error{migrateTeams, migrateTeamServices}},
			{3, []func(*Conn) error{migratePlanner, migratePlannerAssets, migratePlannerTemplates}},
			{4, []func(*Conn) error{migratePlannerComputers}},
			{5, []func(*Conn) error{migratePlannerAssetsFolders}},
			{6, []func(*Conn) error{migratePlannerComputersLanes}},
			{7, []func(*Conn) error{migrateShares}},
		}
		for _, s := range steps {
			if v >= s.to {
				continue
			}
			for _, f := range s.run {
				if err := f(c); err != nil {
					return err
				}
			}
			if _, err := c.Exec(fmt.Sprintf("PRAGMA user_version = %d", s.to)); err != nil {
				return err
			}
		}
		return nil
	})
}

const schemaV1 = `CREATE TABLE meta(id INTEGER PRIMARY KEY CHECK(id = 1), seq INTEGER NOT NULL, epoch TEXT NOT NULL);
             CREATE TABLE users(
                id TEXT PRIMARY KEY, email TEXT NOT NULL UNIQUE COLLATE NOCASE, name TEXT NOT NULL,
                password TEXT NOT NULL, admin INTEGER NOT NULL DEFAULT 0, disabled INTEGER NOT NULL DEFAULT 0,
                created INTEGER NOT NULL);
             CREATE TABLE devices(
                id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
                app TEXT NOT NULL, name TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE,
                created INTEGER NOT NULL, last_seen INTEGER NOT NULL);
             CREATE TABLE spaces(
                id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('personal','shared')),
                owner_id TEXT NOT NULL REFERENCES users(id), created INTEGER NOT NULL);
             CREATE TABLE members(
                space_id TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
                user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
                role TEXT NOT NULL CHECK(role IN ('owner','editor','viewer')),
                PRIMARY KEY(space_id, user_id));
             CREATE INDEX members_user ON members(user_id);
             CREATE TABLE records(
                app TEXT NOT NULL, space_id TEXT NOT NULL REFERENCES spaces(id), id TEXT NOT NULL,
                kind TEXT NOT NULL, rev INTEGER NOT NULL, seq INTEGER NOT NULL UNIQUE,
                deleted INTEGER NOT NULL DEFAULT 0, name TEXT NOT NULL DEFAULT '',
                body TEXT, blob TEXT, refs TEXT NOT NULL DEFAULT '[]',
                modified_by TEXT NOT NULL, modified_device TEXT NOT NULL, modified_at INTEGER NOT NULL,
                PRIMARY KEY(app, space_id, id),
                CHECK((deleted = 1 AND body IS NULL AND blob IS NULL AND refs = '[]')
                   OR (deleted = 0 AND ((body IS NULL) <> (blob IS NULL)))));
             CREATE INDEX records_space_seq ON records(app, space_id, seq);
             -- Files used by live records (rows are removed when the record is deleted).
             CREATE TABLE record_refs(app TEXT NOT NULL, space_id TEXT NOT NULL, record_id TEXT NOT NULL, hash TEXT NOT NULL,
                PRIMARY KEY(app, space_id, record_id, hash));
             CREATE INDEX record_refs_hash ON record_refs(hash, app, space_id);
             CREATE TABLE blobs(hash TEXT PRIMARY KEY, size INTEGER NOT NULL, created INTEGER NOT NULL);
             CREATE TABLE blob_grants(hash TEXT NOT NULL REFERENCES blobs(hash),
                user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, app TEXT NOT NULL,
                PRIMARY KEY(hash, user_id, app));
             CREATE INDEX blob_grants_user ON blob_grants(user_id);
             CREATE TABLE applied(user_id TEXT NOT NULL, app TEXT NOT NULL, op_id TEXT NOT NULL,
                digest TEXT NOT NULL, saved TEXT NOT NULL, created INTEGER NOT NULL,
                PRIMARY KEY(user_id, app, op_id));
             CREATE INDEX applied_created ON applied(created);
             CREATE TABLE releases(
                app TEXT NOT NULL, platform TEXT NOT NULL, version TEXT NOT NULL,
                notes TEXT NOT NULL, file TEXT NOT NULL REFERENCES blobs(hash), size INTEGER NOT NULL,
                file_name TEXT NOT NULL, signature TEXT NOT NULL, published INTEGER NOT NULL,
                PRIMARY KEY(app, platform, version));
             PRAGMA user_version = 1;`

// now is the time in Unix seconds.
func now() int64 { return time.Now().Unix() }

// dbEpoch changes when a backup is restored, so devices know their saved positions are no
// longer valid.
func dbEpoch(c *Conn) (string, error) {
	var e string
	err := c.QueryRow("SELECT epoch FROM meta").Scan(&e)
	return e, err
}

func currentSeq(c *Conn) (int64, error) {
	var s int64
	err := c.QueryRow("SELECT seq FROM meta").Scan(&s)
	return s, err
}

func nextSeq(c *Conn) (int64, error) {
	var s int64
	err := c.QueryRow("UPDATE meta SET seq = seq + 1 RETURNING seq").Scan(&s)
	return s, err
}

// dbPrune is the nightly housekeeping for personal sync, devices, and Team Library history.
// A computer not heard from for the Unused computers setting (180 days unless changed) is
// signed out: its device row goes, so its token stops working.
func dbPrune(c *Conn, set *Settings) error {
	if _, err := c.Exec("DELETE FROM applied WHERE created < ?1", now()-90*86400); err != nil {
		return err
	}
	if _, err := c.Exec("DELETE FROM devices WHERE last_seen < ?1", now()-set.DeviceSeconds()); err != nil {
		return err
	}
	if err := deviceInfoForget(c); err != nil {
		return err
	}
	if err := activityPrune(c, now(), set.ActivitySeconds()); err != nil {
		return err
	}
	return teamServicesPrune(c)
}

// ------------------------------------------------------------------ backups and restores

// dbCopyLive writes a consistent copy of the live database at dest (which must not exist
// yet). Uses its own connection, so the server keeps answering while it runs.
func dbCopyLive(live, dest string) error {
	d, err := connect(live)
	if err != nil {
		return err
	}
	defer d.Close()
	if _, err := d.Exec("VACUUM INTO ?1", dest); err != nil {
		return err
	}
	return syncFile(dest)
}

// storedFile is one uploaded file as a database records it.
type storedFile struct {
	hash BlobHash
	size int64
}

// backupAddress is a finished database copy's address, for reading it without a file beside it.
func backupAddress(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&immutable=1"
}

// openBackup runs f on a finished database copy, without changing it or writing beside it.
func openBackup(path string, f func(c *Conn) error) error {
	d, err := sql.Open("sqlite", backupAddress(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return withConn(d, f)
}

// dbStoredFiles is every uploaded file a database copy records.
func dbStoredFiles(path string) ([]storedFile, error) {
	var files []storedFile
	err := openBackup(path, func(c *Conn) (err error) {
		files, err = queryAll(c, func(r scanner) (f storedFile, err error) {
			err = r.Scan(&f.hash, &f.size)
			return
		}, "SELECT hash, size FROM blobs ORDER BY hash")
		return
	})
	return files, err
}

// dbCheckIntegrity is SQLite's own check of a database copy.
func dbCheckIntegrity(path string) error {
	return openBackup(path, func(c *Conn) error {
		var found string
		if err := c.QueryRow("PRAGMA integrity_check(1)").Scan(&found); err != nil {
			return err
		}
		if found != "ok" {
			return errors.New(found)
		}
		return nil
	})
}

func syncFile(path string) error {
	// Windows syncs only a file that's open for writing.
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// dbPrepareRestore readies a copy of a backup to replace the live database: checks it, gives
// it a new epoch, and leaves it as one self-contained file.
func dbPrepareRestore(copyPath string) error {
	const notBackup = "that file isn't a Church Show Sync backup"
	d, err := connect(copyPath)
	if err != nil {
		return fmt.Errorf("%s: %w", notBackup, err)
	}
	err = withConn(d, func(c *Conn) error {
		v, err := userVersion(c)
		if err != nil {
			return fmt.Errorf("%s: %w", notBackup, err)
		}
		if v <= 0 || v > Schema {
			return fmt.Errorf("that backup is from an unsupported version of Church Show Sync (schema %d, this server uses %d)", v, Schema)
		}
		if err := migrate(c); err != nil {
			return err
		}
		if _, err := c.Exec("UPDATE meta SET epoch = ?1", newUUID()); err != nil {
			return fmt.Errorf("%s: %w", notBackup, err)
		}
		_, err = c.Exec("PRAGMA journal_mode=DELETE;")
		return err
	})
	d.Close()
	if err != nil {
		return err
	}
	return syncFile(copyPath)
}

// dbKeepLiveReleases runs just before a staged restore goes in place (server not running
// yet): app releases are taken from the live database, not the backup, so a restore never
// brings back a build that was taken down. Returns the backup's releases that stay
// unpublished. Safe to run again if the server stops part-way.
func dbKeepLiveReleases(staged, live string) ([]string, error) {
	d, err := connect(staged)
	if err != nil {
		return nil, err
	}
	dropped := []string{}
	if _, err := os.Stat(live); err != nil {
		d.Close()
		return dropped, nil
	}
	err = withConn(d, func(c *Conn) error {
		if _, err := c.Exec("ATTACH DATABASE ?1 AS live", live); err != nil {
			return err
		}
		err := c.Tx(false, func() error {
			rows, err := c.Query("SELECT app || ' ' || version || ' (' || platform || ')' FROM main.releases WHERE (app, platform, version) NOT IN (SELECT app, platform, version FROM live.releases)")
			if err != nil {
				return err
			}
			for rows.Next() {
				var s string
				if err := rows.Scan(&s); err != nil {
					rows.Close()
					return err
				}
				dropped = append(dropped, s)
			}
			if err := rows.Close(); err != nil {
				return err
			}
			return c.ExecBatch(`INSERT OR IGNORE INTO main.blobs SELECT * FROM live.blobs WHERE hash IN (SELECT file FROM live.releases);
             DELETE FROM main.releases;
             INSERT INTO main.releases SELECT * FROM live.releases;`)
		})
		if err != nil {
			return err
		}
		return c.ExecBatch("DETACH DATABASE live;")
	})
	d.Close()
	if err != nil {
		return nil, err
	}
	return dropped, syncFile(staged)
}

// dbRetire moves the live database (and its WAL files) aside as `<prefix>.sqlite…`.
func dbRetire(live, prefix string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		from := live + suffix
		if _, err := os.Stat(from); err == nil {
			if err := renameFile(from, prefix+".sqlite"+suffix); err != nil {
				return err
			}
		}
	}
	return nil
}

// sqlBool stores a bool the way rusqlite does (0 or 1).
func sqlBool(b bool) int {
	if b {
		return 1
	}
	return 0
}

// nullable is a SQL NULL for an empty Option.
func nullable[T ~string](p *T) any {
	if p == nil {
		return nil
	}
	return string(*p)
}

// queryAll runs a query and scans every row with scan. No rows gives an empty slice, not nil,
// so it's written as [] in JSON.
func queryAll[T any](c *Conn, scan func(scanner) (T, error), q string, args ...any) ([]T, error) {
	rows, err := c.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// jsonText is SQL for the text at path in the JSON column doc, or NULL when it isn't text.
// path is a SQL expression, such as '$.list.name'.
func jsonText(doc, path string) string {
	return "CASE WHEN json_type(" + doc + ", " + path + ") = 'text' THEN json_extract(" + doc + ", " + path + ") END"
}
