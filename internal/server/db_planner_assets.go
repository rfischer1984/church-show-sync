package server

// migratePlannerAssets makes this part of the database.
func migratePlannerAssets(c *Conn) error {
	return c.ExecBatch(`CREATE TABLE planner_team_assets (
            team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
            hash TEXT NOT NULL REFERENCES blobs(hash),
            name TEXT NOT NULL,
            PRIMARY KEY(team_id, hash)
         );
         CREATE INDEX planner_team_assets_hash ON planner_team_assets(hash);`)
}

// migratePlannerAssetsFolders makes this part of the database.
func migratePlannerAssetsFolders(c *Conn) error {
	return c.ExecBatch(`CREATE TABLE planner_team_media_folders (
            team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
            id TEXT NOT NULL, rev INTEGER NOT NULL, name TEXT NOT NULL COLLATE NOCASE,
            body TEXT NOT NULL, PRIMARY KEY(team_id, id), UNIQUE(team_id, name)
         );
         WITH uploads AS (
            SELECT team_id, hash, name, CASE
                WHEN lower(name) GLOB '*.aac' OR lower(name) GLOB '*.aif' OR lower(name) GLOB '*.aiff'
                  OR lower(name) GLOB '*.caf' OR lower(name) GLOB '*.flac' OR lower(name) GLOB '*.m4a'
                  OR lower(name) GLOB '*.mp3' OR lower(name) GLOB '*.wav'
                THEN 'Audio' ELSE 'Media' END AS shelf
            FROM planner_team_assets
         )
         INSERT INTO planner_team_media_folders(team_id, id, rev, name, body)
         SELECT team_id, lower(shelf), 1, shelf,
                json_object('name', shelf, 'items', json_group_array(hash), 'files', json_group_object(hash, name))
         FROM uploads GROUP BY team_id, shelf;`)
}

// plannerAssetsReadable: a file in a Team Library the user is an active member of.
func plannerAssetsReadable(c *Conn, user ID, hash BlobHash) (bool, error) {
	var ok bool
	err := c.QueryRow(`SELECT EXISTS(SELECT 1 FROM planner_team_assets a
         JOIN team_members m ON m.team_id = a.team_id AND m.user_id = ?2
         JOIN users u ON u.id = m.user_id AND u.disabled = 0
         WHERE a.hash = ?1)`, hash, user).Scan(&ok)
	return ok, err
}

func queryIDs(c *Conn, q string, args ...any) ([]ID, error) {
	rows, err := c.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ID{}
	for rows.Next() {
		var id ID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
