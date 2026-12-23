package server

// migratePlanner makes this part of the database.
func migratePlanner(c *Conn) error {
	return c.ExecBatch(`CREATE TABLE planner_feeds (
            user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
            token_hash TEXT UNIQUE,
            revision TEXT NOT NULL
         );`)
}

// plannerRevokeFeed ends the account's Planner calendar subscription link (on a password
// change or when the account is turned off). Retain a revision after revocation so a delayed
// request cannot bring back a link.
func plannerRevokeFeed(c *Conn, user ID) error {
	_, err := c.Exec(`INSERT INTO planner_feeds (user_id, token_hash, revision) VALUES(?1, NULL, ?2)
         ON CONFLICT(user_id) DO UPDATE SET token_hash=NULL, revision=excluded.revision`, user, NewID())
	return err
}
