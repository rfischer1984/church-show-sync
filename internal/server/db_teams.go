package server

import "database/sql"

// migrateTeams makes this part of the database.
func migrateTeams(c *Conn) error {
	return c.ExecBatch(`CREATE TABLE teams (
            id TEXT PRIMARY KEY, name TEXT NOT NULL
         );
         CREATE TABLE team_members (
            team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
            user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
            lead INTEGER NOT NULL DEFAULT 0 CHECK(lead IN (0, 1)),
            PRIMARY KEY(team_id, user_id)
         );
         CREATE INDEX team_members_user ON team_members(user_id);`)
}

// teamsPeople is everyone in any of these teams.
func teamsPeople(c *Conn, teams []ID) ([]ID, error) {
	return peopleIn(c, "SELECT user_id FROM team_members WHERE team_id = ?1", teams)
}

// teamsMember is active membership only: whether the user leads the team, or nil when they
// aren't an active member. A server admin may manage teams without being a member.
func teamsMember(c *Conn, team, user ID) (*bool, error) {
	var lead bool
	err := c.QueryRow(`SELECT m.lead FROM team_members m JOIN users u ON u.id = m.user_id
         WHERE m.team_id = ?1 AND m.user_id = ?2 AND u.disabled = 0`, team, user).Scan(&lead)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &lead, nil
}

// teamsAccess is who is asking: Church Show (teams the user belongs to) or the Admin page
// (every team, admins only).
type teamsAccess int

const (
	accessChurchShow teamsAccess = iota
	accessAdminPage
)

func (a teamsAccess) allTeams() bool { return a == accessAdminPage }

// Why a team change is refused as the answer the route gives.
var (
	deniedAccountInactive  = apiErr(401, "This device was signed out. Sign in again.")
	deniedAdminOnly        = apiErr(403, "Only a server admin can do that.")
	deniedTeamMissing      = apiErr(404, "There's no such team.")
	deniedMembersOnly      = apiErr(403, "You aren't a member of that team.")
	deniedManagersOnly     = apiErr(403, "Only a server admin or Team Lead can manage this team's members.")
	deniedLeadsAdminOnly   = apiErr(403, "Only a server admin can change a Team Lead's membership or appoint a Team Lead.")
	deniedCandidateMissing = apiErr(404, "There's no active account for that person.")
)

type Team struct {
	ID   ID     `json:"id"`
	Name string `json:"name"`
	Lead bool   `json:"lead"`
}

type Teams struct {
	Teams  []Team `json:"teams"`
	UserID ID     `json:"user_id"`
	Admin  bool   `json:"admin"`
	Epoch  string `json:"epoch"`
}

type TeamMember struct {
	ID       ID      `json:"id"`
	Name     string  `json:"name"`
	Lead     bool    `json:"lead"`
	Email    *string `json:"email,omitempty"`
	Disabled *bool   `json:"disabled,omitempty"`
}

type TeamMembers struct {
	Members []TeamMember `json:"members"`
}

// teamsActor is whether the user is an admin, or why they can't go on.
func teamsActor(c *Conn, user ID, access teamsAccess) (bool, error) {
	u, err := accountsUser(c, user)
	if err != nil {
		return false, err
	}
	switch {
	case u == nil || u.Disabled:
		return false, deniedAccountInactive
	case access.allTeams() && !u.Admin:
		return false, deniedAdminOnly
	}
	return u.Admin, nil
}

func teamsList(c *Conn, user ID, access teamsAccess) (*Teams, error) {
	admin, err := teamsActor(c, user, access)
	if err != nil {
		return nil, err
	}
	rows, err := c.Query(`SELECT t.id, t.name, COALESCE(m.lead, 0)
         FROM teams t LEFT JOIN team_members m ON m.team_id = t.id AND m.user_id = ?1
         WHERE ?2 OR m.user_id IS NOT NULL
         ORDER BY t.name COLLATE NOCASE, t.id`, user, sqlBool(access.allTeams()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &Teams{Teams: []Team{}, UserID: user, Admin: admin}
	for rows.Next() {
		var t Team
		if err := rows.Scan(&t.ID, &t.Name, &t.Lead); err != nil {
			return nil, err
		}
		out.Teams = append(out.Teams, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out.Epoch, err = dbEpoch(c)
	return out, err
}

func teamsCreate(c *Conn, user ID, access teamsAccess, name string) (*Team, error) {
	var team *Team
	err := c.Tx(true, func() error {
		admin, err := teamsActor(c, user, access)
		if err != nil {
			return err
		}
		if !admin {
			return deniedAdminOnly
		}
		id := NewID()
		if _, err := c.Exec("INSERT INTO teams(id, name) VALUES(?1, ?2)", id, name); err != nil {
			return err
		}
		team = &Team{ID: id, Name: name}
		return nil
	})
	return team, err
}

// teamAccess is whether the user is an admin (who may act on any team that exists), or why
// they can't read (members) or manage (leads) this team.
func teamAccess(c *Conn, team, user ID, access teamsAccess, manage bool) (bool, error) {
	admin, err := teamsActor(c, user, access)
	if err != nil {
		return false, err
	}
	if admin {
		var exists bool
		if err := c.QueryRow("SELECT EXISTS(SELECT 1 FROM teams WHERE id = ?1)", team).Scan(&exists); err != nil {
			return false, err
		}
		if !exists {
			return false, deniedTeamMissing
		}
		return true, nil
	}
	lead, err := teamsMember(c, team, user)
	if err != nil {
		return false, err
	}
	switch {
	case !manage && lead != nil, manage && lead != nil && *lead:
		return false, nil
	case !manage:
		return false, deniedMembersOnly
	}
	return false, deniedManagersOnly
}

func teamsRoster(c *Conn, team, user ID, access teamsAccess, candidates bool) (*TeamMembers, error) {
	if _, err := teamAccess(c, team, user, access, candidates); err != nil {
		return nil, err
	}
	all := sqlBool(access.allTeams())
	rows, err := c.Query(`SELECT u.id, u.name, COALESCE(m.lead, 0), CASE WHEN ?3 THEN u.email END,
                CASE WHEN ?3 THEN u.disabled END
         FROM users u LEFT JOIN team_members m ON m.user_id = u.id AND m.team_id = ?1
         WHERE (NOT ?2 AND m.user_id IS NOT NULL AND (u.disabled = 0 OR ?3))
            OR (?2 AND m.user_id IS NULL AND u.disabled = 0)
         ORDER BY u.name COLLATE NOCASE, u.id`, team, sqlBool(candidates), all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &TeamMembers{Members: []TeamMember{}}
	for rows.Next() {
		var m TeamMember
		var email sql.NullString
		var disabled sql.NullBool
		if err := rows.Scan(&m.ID, &m.Name, &m.Lead, &email, &disabled); err != nil {
			return nil, err
		}
		if email.Valid {
			m.Email = &email.String
		}
		if disabled.Valid {
			m.Disabled = &disabled.Bool
		}
		out.Members = append(out.Members, m)
	}
	return out, rows.Err()
}

// teamsChangeMember adds or changes the role (role != nil: lead or not) or removes the
// membership (role == nil).
func teamsChangeMember(c *Conn, team, actor ID, access teamsAccess, user ID, role *bool) error {
	return c.Tx(true, func() error {
		admin, err := teamAccess(c, team, actor, access, true)
		if err != nil {
			return err
		}
		if !admin {
			// Check the stored role even for disabled accounts.
			var stored bool
			err := c.QueryRow("SELECT lead FROM team_members WHERE team_id = ?1 AND user_id = ?2", team, user).Scan(&stored)
			found, err := noRows(err)
			if err != nil {
				return err
			}
			if (role != nil && *role) || (found && stored) {
				return deniedLeadsAdminOnly
			}
		}
		if role == nil {
			_, err := c.Exec("DELETE FROM team_members WHERE team_id = ?1 AND user_id = ?2", team, user)
			return err
		}
		u, err := accountsUser(c, user)
		if err != nil {
			return err
		}
		if u == nil || u.Disabled {
			return deniedCandidateMissing
		}
		_, err = c.Exec(`INSERT INTO team_members(team_id, user_id, lead) VALUES(?1, ?2, ?3)
                 ON CONFLICT(team_id, user_id) DO UPDATE SET lead = excluded.lead`, team, user, sqlBool(*role))
		return err
	})
}
