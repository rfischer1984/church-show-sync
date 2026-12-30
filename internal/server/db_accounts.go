package server

// Users, devices and sign-in sessions.

import "fmt"

const userCols = "u.id, u.email, u.name, u.admin, u.disabled"

type scanner interface{ Scan(dest ...any) error }

func scanUser(r scanner, extra ...any) (User, error) {
	var u User
	dest := append([]any{&u.ID, &u.Email, &u.Name, &u.Admin, &u.Disabled}, extra...)
	err := r.Scan(dest...)
	return u, err
}

// accountsCreateUser adds a user and their personal space. email must already be normalized.
func accountsCreateUser(c *Conn, email, name, passwordHash string, admin bool) (User, error) {
	var u User
	// Immediate: it reads first, and SQLite doesn't wait for another process when a read turns
	// into a write.
	err := c.Tx(true, func() error {
		var exists bool
		if err := c.QueryRow("SELECT EXISTS(SELECT 1 FROM users WHERE email = ?1)", email).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%s already has an account", email)
		}
		var err error
		u, err = accountsInsertUser(c, email, name, passwordHash, admin)
		return err
	})
	return u, err
}

// accountsInsertUser writes a user and their personal space, inside the caller's transaction.
func accountsInsertUser(c *Conn, email, name, passwordHash string, admin bool) (User, error) {
	id := NewID()
	t := now()
	if _, err := c.Exec("INSERT INTO users(id, email, name, password, admin, created) VALUES(?1,?2,?3,?4,?5,?6)", id, email, name, passwordHash, sqlBool(admin), t); err != nil {
		return User{}, err
	}
	space := NewID()
	if _, err := c.Exec("INSERT INTO spaces(id, name, kind, owner_id, created) VALUES(?1, 'Personal', 'personal', ?2, ?3)", space, id, t); err != nil {
		return User{}, err
	}
	if _, err := c.Exec("INSERT INTO members(space_id, user_id, role) VALUES(?1, ?2, 'owner')", space, id); err != nil {
		return User{}, err
	}
	return User{ID: id, Email: email, Name: name, Admin: admin}, nil
}

// accountsAny is whether there's any account at all. One that's turned off counts.
func accountsAny(c *Conn) (bool, error) {
	var any bool
	err := c.QueryRow("SELECT EXISTS(SELECT 1 FROM users)").Scan(&any)
	return any, err
}

// accountsCreateFirstAdmin adds the first account, an admin, signed in on the admin page. nil
// when there's already an account: looking and adding are one transaction, so neither another
// request nor the `user add` command can get in between.
func accountsCreateFirstAdmin(c *Conn, email, name, passwordHash, tokenHash string) (*LoginResponse, error) {
	var made *LoginResponse
	err := c.Tx(true, func() error {
		if any, err := accountsAny(c); err != nil || any {
			return err
		}
		u, err := accountsInsertUser(c, email, name, passwordHash, true)
		if err != nil {
			return err
		}
		device, err := accountsCreateDevice(c, u.ID, "suite-admin", "Admin page", tokenHash)
		if err != nil {
			return err
		}
		made = &LoginResponse{DeviceID: device, User: u}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return made, nil
}

func accountsUsers(c *Conn) ([]User, error) {
	rows, err := c.Query("SELECT " + userCols + " FROM users u ORDER BY u.email")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func accountsUser(c *Conn, id ID) (*User, error) {
	u, err := scanUser(c.QueryRow("SELECT "+userCols+" FROM users u WHERE u.id = ?1", id))
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &u, nil
}

// storageJoins add each account's storage to users u as used (blobsStorageUsed for every
// account at once): the files granted to it and its spaces' item bodies.
const storageJoins = `LEFT JOIN (SELECT g.user_id, SUM(bl.size) AS n FROM (SELECT DISTINCT user_id, hash FROM blob_grants) g
                    JOIN blobs bl ON bl.hash = g.hash GROUP BY g.user_id) f ON f.user_id = u.id
         LEFT JOIN (SELECT s.owner_id, SUM(LENGTH(CAST(r.body AS BLOB))) AS n FROM records r
                    JOIN spaces s ON s.id = r.space_id WHERE r.deleted = 0 GROUP BY s.owner_id) b ON b.owner_id = u.id`

const storageUsed = "MAX(COALESCE(f.n, 0) + COALESCE(b.n, 0), 0)"

// accountsAccounts is every account with its device count, storage and creation time, for
// the admin.
func accountsAccounts(c *Conn) ([]AccountInfo, error) {
	rows, err := c.Query("SELECT " + userCols + `, u.created, (SELECT COUNT(*) FROM devices d WHERE d.user_id = u.id), ` + storageUsed + `
         FROM users u ` + storageJoins + `
         ORDER BY u.name COLLATE NOCASE, u.email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountInfo{}
	for rows.Next() {
		var created, devices, used int64
		u, err := scanUser(rows, &created, &devices, &used)
		if err != nil {
			return nil, err
		}
		out = append(out, AccountInfo{User: u, Devices: uint64(devices), StorageUsed: uint64(used), Created: created})
	}
	return out, rows.Err()
}

// accountsStorageTotals is every account's storage added up, the most one account without
// admin rights uses, and how many accounts there are.
func accountsStorageTotals(c *Conn) (StorageTotals, error) {
	var t StorageTotals
	err := c.QueryRow(`SELECT COALESCE(SUM(used), 0), COALESCE(MAX(CASE WHEN admin = 0 THEN used END), 0), COUNT(*)
         FROM (SELECT u.admin, `+storageUsed+` AS used FROM users u `+storageJoins+`)`).Scan(&t.Used, &t.Largest, &t.Accounts)
	return t, err
}

func accountsSetAdmin(c *Conn, userID ID, admin bool) error {
	_, err := c.Exec("UPDATE users SET admin = ?1 WHERE id = ?2", sqlBool(admin), userID)
	return err
}

func accountsSetName(c *Conn, userID ID, name string) error {
	_, err := c.Exec("UPDATE users SET name = ?1 WHERE id = ?2", name, userID)
	return err
}

// accountsActiveAdmins counts admins whose accounts are turned on.
func accountsActiveAdmins(c *Conn) (int64, error) {
	var n int64
	err := c.QueryRow("SELECT COUNT(*) FROM users WHERE admin = 1 AND disabled = 0").Scan(&n)
	return n, err
}

// accountsUserByEmail is the user and their password hash.
func accountsUserByEmail(c *Conn, email string) (*User, string, error) {
	var hash string
	u, err := scanUser(c.QueryRow("SELECT "+userCols+", u.password FROM users u WHERE u.email = ?1", email), &hash)
	if ok, err := noRows(err); !ok {
		return nil, "", err
	}
	return &u, hash, nil
}

func accountsUserPassword(c *Conn, userID ID) (string, error) {
	var h string
	err := c.QueryRow("SELECT password FROM users WHERE id = ?1", userID).Scan(&h)
	return h, err
}

// accountsSetPassword sets a new password and signs out every device except keep.
func accountsSetPassword(c *Conn, userID ID, passwordHash string, keep *ID) error {
	return c.Tx(false, func() error {
		if _, err := c.Exec("UPDATE users SET password = ?1 WHERE id = ?2", passwordHash, userID); err != nil {
			return err
		}
		if err := deviceInfoForgetUser(c, userID, keep); err != nil {
			return err
		}
		if _, err := c.Exec("DELETE FROM devices WHERE user_id = ?1 AND id IS NOT ?2", userID, nullable(keep)); err != nil {
			return err
		}
		return plannerRevokeFeed(c, userID)
	})
}

// accountsSetDisabled turns an account off (which also signs out all its devices) or on.
func accountsSetDisabled(c *Conn, userID ID, disabled bool) error {
	return c.Tx(false, func() error {
		if _, err := c.Exec("UPDATE users SET disabled = ?1 WHERE id = ?2", sqlBool(disabled), userID); err != nil {
			return err
		}
		if disabled {
			if err := deviceInfoForgetUser(c, userID, nil); err != nil {
				return err
			}
			if _, err := c.Exec("DELETE FROM devices WHERE user_id = ?1", userID); err != nil {
				return err
			}
			return plannerRevokeFeed(c, userID)
		}
		return nil
	})
}

// Session is who a request is from, found by its token.
type Session struct {
	User       User
	DeviceID   ID
	DeviceName string
	App        Name
}

func accountsCreateDevice(c *Conn, userID ID, app Name, name, tokenHash string) (ID, error) {
	id := NewID()
	_, err := c.Exec("INSERT INTO devices(id, user_id, app, name, token_hash, created, last_seen) VALUES(?1,?2,?3,?4,?5,?6,?6)", id, userID, app, name, tokenHash, now())
	return id, err
}

// accountsAuthenticate finds the signed-in device with this token, if its account is turned
// on. Notes when the device was last seen (at most once a minute) and what the request says
// about it (deviceInfoNext), or nothing when seen is nil: its device_info row comes with the device, and
// when either is due both are written in one transaction.
func accountsAuthenticate(c *Conn, tokenHash string, seen *deviceSeen) (*Session, error) {
	var s Session
	var lastSeen int64
	info, stored := deviceInfoDest()
	u, err := scanUser(c.QueryRow("SELECT "+userCols+", d.id, d.name, d.app, d.last_seen, "+deviceInfoCols+`
         FROM devices d JOIN users u ON u.id = d.user_id LEFT JOIN device_info i ON i.device_id = d.id
         WHERE d.token_hash = ?1 AND u.disabled = 0`, tokenHash), append([]any{&s.DeviceID, &s.DeviceName, &s.App, &lastSeen}, info...)...)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	s.User = u
	if seen == nil {
		return &s, nil
	}
	t := now()
	seenDue := t-lastSeen > 60
	next, infoDue := deviceInfoNext(stored(), seen, t)
	if !seenDue && !infoDue {
		return &s, nil
	}
	err = c.Tx(true, func() error {
		if seenDue {
			if _, err := c.Exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", t, s.DeviceID); err != nil {
				return err
			}
		}
		if infoDue {
			return deviceInfoWrite(c, s.DeviceID, &next)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// accountsSignedIn is every computer that's signed in, by its device ID.
func accountsSignedIn(c *Conn) (map[ID]bool, error) {
	ids, err := queryAll(c, func(r scanner) (id ID, err error) { err = r.Scan(&id); return },
		"SELECT d.id FROM devices d JOIN users u ON u.id = d.user_id WHERE u.disabled = 0")
	out := make(map[ID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

func accountsDevices(c *Conn, userID ID) ([]Device, error) {
	rows, err := c.Query("SELECT id, app, name, created, last_seen FROM devices WHERE user_id = ?1 ORDER BY last_seen DESC", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.App, &d.Name, &d.Created, &d.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// accountsDeleteDevice signs out one of the user's own devices. False when there's no such
// device.
func accountsDeleteDevice(c *Conn, userID, deviceID ID) (bool, error) {
	n, err := c.Changed("DELETE FROM devices WHERE id = ?1 AND user_id = ?2", deviceID, userID)
	if err != nil || n == 0 {
		return false, err
	}
	return true, deviceInfoForgetDevice(c, deviceID)
}
