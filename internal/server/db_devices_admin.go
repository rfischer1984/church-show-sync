package server

// What the admin page's Devices page reads: every signed-in computer, and what one computer's
// account syncs. Personal libraries stay private: only whether the account has one, when it
// last changed and how many changes this computer last sent are told, never what's in it.

// adminDevice is a signed-in computer: what the list and a computer's page both show.
type adminDevice struct {
	ID       ID     `json:"id"`
	Name     string `json:"name"`
	App      Name   `json:"app"`
	Account  Person `json:"account"`
	Created  int64  `json:"created"`
	LastSeen int64  `json:"last_seen"`
}

// AdminDevice is one signed-in computer as the admin page lists it. Version, OS and FreeBytes
// come from device_info (db_device_info.go); null when the computer never reported them.
type AdminDevice struct {
	adminDevice
	Version   *string `json:"version"`
	OS        *string `json:"os"`
	FreeBytes *int64  `json:"free_bytes"`
}

type AdminDevices struct {
	Devices []AdminDevice `json:"devices"`
}

// SyncStatus is whether a computer checked in after the latest change anyone made to a space
// or Team Library (seenSince, the rule Service Mode's Ready uses). Changed is when that change
// was, null when there's none.
type SyncStatus struct {
	UpToDate bool   `json:"up_to_date"`
	Changed  *int64 `json:"changed"`
}

func syncStatus(lastSeen int64, changed *int64) SyncStatus {
	return SyncStatus{UpToDate: changed == nil || seenSince(lastSeen, *changed), Changed: changed}
}

// seenSince: a computer last seen at lastSeen checked in after a change at changed. The server
// records a check-in at most once a minute (accountsAuthenticate), so a computer can take up
// to a minute or two after a change to count, even the computer that made it. "After", not
// "at or after": both are whole seconds, and a check-in in the same second as the change may
// have come just before it. The server can't tell more than that.
func seenSince(lastSeen, changed int64) bool { return lastSeen > changed }

// DeviceShare is a person's shared folders that a computer's account is a member of: the
// owner, the folder names and the status of the owner's shared space, which holds them all.
type DeviceShare struct {
	Owner   Person     `json:"owner"`
	Folders []string   `json:"folders"`
	Status  SyncStatus `json:"status"`
	space   ID
}

// DeviceTeam is a team the computer's account belongs to, with its Team Library's status.
type DeviceTeam struct {
	ID     ID         `json:"id"`
	Name   string     `json:"name"`
	Lead   bool       `json:"lead"`
	Status SyncStatus `json:"status"`
}

// LastSync is the newest batch of library changes the computer sent: the Sync Activity
// page's newest library line for it (activityLibrary).
type LastSync struct {
	At      int64 `json:"at"`
	Changes int64 `json:"changes"`
}

// AdminDeviceDetails is one computer, what it reported about itself (Info, the whole
// device_info row), and what its account syncs.
type AdminDeviceDetails struct {
	adminDevice
	Info            *DeviceInfo   `json:"info"`
	LastSync        *LastSync     `json:"last_sync"`
	PersonalLibrary bool          `json:"personal_library"`
	PersonalStatus  *SyncStatus   `json:"personal_status"`
	Shared          []DeviceShare `json:"shared"`
	Teams           []DeviceTeam  `json:"teams"`
}

const adminDeviceCols = `SELECT d.id, d.name, d.app, u.id, u.name, u.email, d.created, d.last_seen, i.version, i.os, i.free_bytes
         FROM devices d JOIN users u ON u.id = d.user_id LEFT JOIN device_info i ON i.device_id = d.id`

// adminDeviceOrder sorts computers by account, then by name.
const adminDeviceOrder = "u.name COLLATE NOCASE, u.email, d.name COLLATE NOCASE, d.id"

func scanAdminDevice(r scanner) (AdminDevice, error) {
	var d AdminDevice
	err := r.Scan(&d.ID, &d.Name, &d.App, &d.Account.ID, &d.Account.Name, &d.Account.Email, &d.Created, &d.LastSeen,
		&d.Version, &d.OS, &d.FreeBytes)
	return d, err
}

const adminDeviceDetailCols = `SELECT d.id, d.name, d.app, u.id, u.name, u.email, d.created, d.last_seen, i.device_id IS NOT NULL,
                i.version, i.os, i.arch, i.free_bytes, i.free_at, i.ip, i.ip_at
         FROM devices d JOIN users u ON u.id = d.user_id LEFT JOIN device_info i ON i.device_id = d.id
         WHERE d.id = ?1`

func devicesAdminList(c *Conn) (*AdminDevices, error) {
	list, err := queryAll(c, scanAdminDevice, adminDeviceCols+" ORDER BY "+adminDeviceOrder)
	if err != nil {
		return nil, err
	}
	return &AdminDevices{Devices: list}, nil
}

// devicesAdminDetails is one computer and what it syncs, from the server's own records: the
// admin page syncs nothing, and shared folders and Team Libraries are Church Show's only.
// errNotFound when no computer has this id.
func devicesAdminDetails(c *Conn, id ID) (*AdminDeviceDetails, error) {
	var d adminDevice
	var info DeviceInfo
	var reported bool
	err := c.QueryRow(adminDeviceDetailCols, id).Scan(&d.ID, &d.Name, &d.App, &d.Account.ID, &d.Account.Name, &d.Account.Email,
		&d.Created, &d.LastSeen, &reported, &info.Version, &info.OS, &info.Arch, &info.FreeBytes, &info.FreeAt, &info.IP, &info.IPAt)
	if ok, err := noRows(err); !ok {
		if err != nil {
			return nil, err
		}
		return nil, errNotFound
	}
	out := &AdminDeviceDetails{adminDevice: d, Shared: []DeviceShare{}, Teams: []DeviceTeam{}}
	if reported {
		out.Info = &info
	}
	if d.App == "suite-admin" {
		return out, nil
	}
	user := d.Account.ID
	if out.LastSync, err = deviceLastSync(c, &d); err != nil {
		return nil, err
	}
	var personal *ID
	err = c.QueryRow("SELECT id FROM spaces WHERE kind = 'personal' AND owner_id = ?1 ORDER BY created, id LIMIT 1", user).Scan(&personal)
	if _, err := noRows(err); err != nil {
		return nil, err
	}
	if personal != nil {
		out.PersonalLibrary = true
		changed, err := spaceChanged(c, d.App, *personal)
		if err != nil {
			return nil, err
		}
		status := syncStatus(d.LastSeen, changed)
		out.PersonalStatus = &status
	}
	if d.App != "churchshow" {
		return out, nil
	}
	if out.Shared, err = deviceShares(c, user); err != nil {
		return nil, err
	}
	for i := range out.Shared {
		changed, err := spaceChanged(c, sharesApp, out.Shared[i].space)
		if err != nil {
			return nil, err
		}
		out.Shared[i].Status = syncStatus(d.LastSeen, changed)
	}
	out.Teams, err = queryAll(c, func(r scanner) (t DeviceTeam, err error) {
		var changed *int64
		err = r.Scan(&t.ID, &t.Name, &t.Lead, &changed)
		t.Status = syncStatus(d.LastSeen, changed)
		return
	}, `SELECT t.id, t.name, m.lead,
                (SELECT MAX(v.updated_at) FROM team_service_versions v JOIN team_services s ON s.id = v.service_id
                  WHERE s.team_id = t.id)
         FROM team_members m JOIN teams t ON t.id = m.team_id
         WHERE m.user_id = ?1 ORDER BY t.name COLLATE NOCASE, t.id`, user)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// teamChangedSQL is when team t's Team Library last changed: its shows' current versions'
// newest save time (a restore writes a new version too, so the current one is the newest).
// It reads team_service_versions_current, never a version's body: named with INDEXED BY,
// because SQLite would otherwise pick the primary key's index (unique, so it looks cheaper)
// and read each row, body and all, for its time. OpenDB makes the index every time it opens.
const teamChangedSQL = `SELECT MAX(v.updated_at) FROM team_services s
                  JOIN team_service_versions v INDEXED BY team_service_versions_current
                    ON v.service_id = s.id AND v.revision = s.revision
                  WHERE s.team_id = t.id`

// spaceChanged is when anyone last changed an item of app in the space, nil when nothing's
// there. seq goes up with every write and modified_at is the server's clock at that write, so
// the newest seq has the newest modified_at; reading it through records_space_seq reads one
// row instead of every item.
func spaceChanged(c *Conn, app Name, space ID) (*int64, error) {
	var t int64
	err := c.QueryRow("SELECT modified_at FROM records WHERE app = ?1 AND space_id = ?2 ORDER BY seq DESC LIMIT 1", app, space).Scan(&t)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &t, nil
}

// deviceLastSync is when this computer last sent library changes (its newest change still in
// records) and how many of its changes are in that minute. It reads records_device, one
// computer's changes only. Limits, the same as the Sync Activity page's: records name the
// computer and account by name, not id, so two computers with the same name on one account
// count as one, and a renamed computer's older changes aren't found. records keep only each
// item's newest change, so an item someone changed after this computer moves to them, and the
// count is of the items whose newest change is still this computer's.
func deviceLastSync(c *Conn, d *adminDevice) (*LastSync, error) {
	const mine = ` FROM records WHERE modified_by = ?1 AND modified_device = ?2
                   AND space_id IN (SELECT space_id FROM members WHERE user_id = ?3)`
	var at *int64
	if err := c.QueryRow("SELECT MAX(modified_at)"+mine, d.Account.Name, d.Name, d.Account.ID).Scan(&at); err != nil || at == nil {
		return nil, err
	}
	start := *at - *at%60
	last := &LastSync{At: *at}
	err := c.QueryRow("SELECT COUNT(*)"+mine+" AND modified_at BETWEEN ?4 AND ?5", d.Account.Name, d.Name, d.Account.ID, start, start+59).Scan(&last.Changes)
	return last, err
}

// deviceShares is the shared folders the account is a member of, grouped by their owner (one
// shared space each).
func deviceShares(c *Conn, user ID) ([]DeviceShare, error) {
	type row struct {
		owner  Person
		space  ID
		folder string
	}
	rows, err := queryAll(c, func(r scanner) (x row, err error) {
		err = r.Scan(&x.owner.ID, &x.owner.Name, &x.owner.Email, &x.space, &x.folder)
		return
	}, `SELECT o.id, o.name, o.email, ss.space_id, `+folderName+` AS folder_name
         FROM members m
         JOIN share_spaces ss ON ss.space_id = m.space_id
         JOIN users o ON o.id = ss.owner_id
         JOIN shared_folders f ON f.space_id = ss.space_id
         JOIN records r ON r.app = ?2 AND r.space_id = f.space_id AND r.id = f.source_id AND r.deleted = 0
         WHERE m.user_id = ?1 AND m.role <> 'owner'
         ORDER BY o.name COLLATE NOCASE, o.email, folder_name COLLATE NOCASE, r.id`, user, sharesApp)
	if err != nil {
		return nil, err
	}
	out := []DeviceShare{}
	for _, x := range rows {
		if n := len(out); n == 0 || out[n-1].Owner.ID != x.owner.ID {
			out = append(out, DeviceShare{Owner: x.owner, Folders: []string{}, space: x.space})
		}
		last := &out[len(out)-1]
		last.Folders = append(last.Folders, x.folder)
	}
	return out, nil
}

// devicesAdminSignOut signs out any computer and records it for the Sync Activity page.
// Returns whose computer it was; errNotFound when no computer has this id.
func devicesAdminSignOut(c *Conn, id ID, by *User) (owner ID, err error) {
	err = c.Tx(true, func() error {
		d := activityDetail{By: by.Name, DeviceID: id}
		err := c.QueryRow("SELECT d.name, d.app, u.id, u.name FROM devices d JOIN users u ON u.id = d.user_id WHERE d.id = ?1", id).
			Scan(&d.Device, &d.App, &d.Account, &d.Owner)
		if found, err := noRows(err); !found {
			if err != nil {
				return err
			}
			return errNotFound
		}
		if _, err := c.Exec("DELETE FROM devices WHERE id = ?1", id); err != nil {
			return err
		}
		if err := deviceInfoForgetDevice(c, id); err != nil {
			return err
		}
		owner = d.Account
		return activityRecord(c, now(), storedSignOut, by.ID, d)
	})
	return owner, err
}
