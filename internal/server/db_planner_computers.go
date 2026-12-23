package server

// migratePlannerComputers makes this part of the database.
func migratePlannerComputers(c *Conn) error {
	return c.ExecBatch(`CREATE TABLE planner_computers (
             device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
             screens TEXT NOT NULL
         );
         CREATE TABLE planner_computer_teams (
             device_id TEXT NOT NULL REFERENCES planner_computers(device_id) ON DELETE CASCADE,
             team_id TEXT NOT NULL,
             user_id TEXT NOT NULL,
             PRIMARY KEY(device_id, team_id),
             FOREIGN KEY(team_id, user_id) REFERENCES team_members(team_id, user_id) ON DELETE CASCADE
         );
         CREATE INDEX planner_computer_teams_member ON planner_computer_teams(team_id, user_id);
         CREATE TABLE planner_computer_ready (
             device_id TEXT NOT NULL REFERENCES planner_computers(device_id) ON DELETE CASCADE,
             team_id TEXT,
             service_id TEXT NOT NULL,
             revision INTEGER NOT NULL,
             epoch TEXT NOT NULL,
             presentations TEXT NOT NULL,
             FOREIGN KEY(device_id, team_id) REFERENCES planner_computer_teams(device_id, team_id) ON DELETE CASCADE
         );
         CREATE UNIQUE INDEX planner_computer_ready_scope
             ON planner_computer_ready(device_id, coalesce(team_id, ''), service_id);
         CREATE INDEX planner_computer_ready_team_service ON planner_computer_ready(team_id, service_id);
         CREATE TRIGGER planner_computer_ready_service_moved
             AFTER UPDATE OF team_id ON team_services WHEN OLD.team_id <> NEW.team_id
         BEGIN
             DELETE FROM planner_computer_ready WHERE team_id = OLD.team_id AND service_id = OLD.id;
         END;
         CREATE TRIGGER planner_computer_ready_service_deleted
             AFTER DELETE ON team_services
         BEGIN
             DELETE FROM planner_computer_ready WHERE team_id = OLD.team_id AND service_id = OLD.id;
         END;`)
}

// migratePlannerComputersLanes makes this part of the database.
func migratePlannerComputersLanes(c *Conn) error {
	return c.ExecBatch(`ALTER TABLE planner_computers ADD COLUMN main_lane TEXT NOT NULL DEFAULT '';`)
}
