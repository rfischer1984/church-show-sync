package server

import "encoding/json"

// backupEmailsTable is a Go-only one-row table (goOnlyTables). state is JSON, see emailState
// (backup_emails.go).
const backupEmailsTable = `CREATE TABLE IF NOT EXISTS backup_emails(id INTEGER PRIMARY KEY CHECK(id = 1), state TEXT NOT NULL)`

// emailStateLoad is what admins were emailed, empty when nothing is saved.
func emailStateLoad(c *Conn) (*emailState, error) {
	var s emailState
	var text string
	err := c.QueryRow("SELECT state FROM backup_emails").Scan(&text)
	if ok, err := noRows(err); !ok {
		return &s, err
	}
	return &s, json.Unmarshal([]byte(text), &s)
}

func emailStateSave(c *Conn, text string) error {
	_, err := c.Exec("INSERT OR REPLACE INTO backup_emails(id, state) VALUES(1, ?1)", text)
	return err
}
