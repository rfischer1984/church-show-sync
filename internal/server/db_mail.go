package server

// The admin page's email settings (mail_settings.go has what they mean), all but the password:
// that's in its own file, so a backup of the database doesn't have it.
//
// They're kept in a Go-only one-row table (goOnlyTables in db.go). The Rust server doesn't know
// the table and sends no email.

const mailTable = `CREATE TABLE IF NOT EXISTS mail_settings(
             id INTEGER PRIMARY KEY CHECK(id = 1), host TEXT NOT NULL, port INTEGER NOT NULL, security TEXT NOT NULL,
             user TEXT NOT NULL, sender TEXT NOT NULL, updated INTEGER NOT NULL, updated_by TEXT NOT NULL)`

// mailRow is the saved email settings, or nil when email isn't set up.
func mailRow(c *Conn) (*mailSettings, error) {
	var m mailSettings
	err := c.QueryRow("SELECT host, port, security, user, sender, updated, updated_by FROM mail_settings").
		Scan(&m.Host, &m.Port, &m.Security, &m.User, &m.From, &m.Updated, &m.UpdatedBy)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &m, nil
}

func mailPut(c *Conn, m *mailSettings) error {
	_, err := c.Exec(`INSERT OR REPLACE INTO mail_settings(id, host, port, security, user, sender, updated, updated_by)
         VALUES(1, ?1, ?2, ?3, ?4, ?5, ?6, ?7)`, m.Host, m.Port, m.Security, m.User, m.From, m.Updated, m.UpdatedBy)
	return err
}

func mailClear(c *Conn) error {
	_, err := c.Exec("DELETE FROM mail_settings")
	return err
}
