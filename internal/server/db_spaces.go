package server

// Spaces (personal and shared folders) and their members.

import (
	"maps"
	"slices"
)

// spacesSpaces is the user's spaces: personal first, then shared ones by name.
func spacesSpaces(c *Conn, userID ID) ([]Space, error) {
	rows, err := c.Query(`SELECT s.id, s.name, s.kind, m.role, u.id, u.name FROM members m JOIN spaces s ON s.id = m.space_id JOIN users u ON u.id = s.owner_id
         WHERE m.user_id = ?1 ORDER BY CASE s.kind WHEN 'personal' THEN 0 ELSE 1 END, s.name, s.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Space{}
	for rows.Next() {
		var s Space
		if err := rows.Scan(&s.ID, &s.Name, &s.Kind, &s.Role, &s.Owner.ID, &s.Owner.Name); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// spacesPeople is everyone who can see any of these spaces.
func spacesPeople(c *Conn, spaces []ID) ([]ID, error) {
	return peopleIn(c, "SELECT user_id FROM members WHERE space_id = ?1", spaces)
}

// peopleIn runs a query for people's ids once for each group, and gives each person once.
func peopleIn(c *Conn, q string, groups []ID) ([]ID, error) {
	people := map[ID]bool{}
	for _, group := range groups {
		ids, err := queryAll(c, scanID, q, group)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			people[id] = true
		}
	}
	return slices.Collect(maps.Keys(people)), nil
}

func spacesRole(c *Conn, userID, spaceID ID) (*Role, error) {
	var r Role
	err := c.QueryRow("SELECT role FROM members WHERE user_id = ?1 AND space_id = ?2", userID, spaceID).Scan(&r)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &r, nil
}

// spacesCreateShared makes a new shared space, owned by owner.
func spacesCreateShared(c *Conn, owner ID, name string) (ID, error) {
	var id ID
	err := c.Tx(false, func() error {
		var err error
		id, err = spacesInsertShared(c, owner, name)
		return err
	})
	return id, err
}

// spacesInsertShared is the same, inside a transaction the caller commits.
func spacesInsertShared(c *Conn, owner ID, name string) (ID, error) {
	id := NewID()
	if _, err := c.Exec("INSERT INTO spaces(id, name, kind, owner_id, created) VALUES(?1, ?2, ?3, ?4, ?5)", id, name, SpaceShared, owner, now()); err != nil {
		return "", err
	}
	if _, err := c.Exec("INSERT INTO members(space_id, user_id, role) VALUES(?1, ?2, ?3)", id, owner, RoleOwner); err != nil {
		return "", err
	}
	return id, nil
}

func spacesSetMember(c *Conn, space, user ID, role Role) error {
	_, err := c.Exec("INSERT INTO members(space_id, user_id, role) VALUES(?1, ?2, ?3) ON CONFLICT(space_id, user_id) DO UPDATE SET role = ?3", space, user, role)
	return err
}
