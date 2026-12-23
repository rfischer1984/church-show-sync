package server

// Service Mode: while it's on, the update feed offers no updates, and the admin page shows
// whether each Church Show computer on the show's team has checked in since the show's last
// save. It ends when the admin ends it, or on its own after the Service Mode length setting
// (Settings.ServiceModeSeconds, 3 hours unless changed; a change applies to the next start).
//
// It's kept in its own one-row table (one of goOnlyTables in db.go) so a restart keeps it. The
// Rust server doesn't know the table; after switching back, Service Mode is simply off.

import (
	"cmp"
	"errors"
	"slices"
)

const serviceModeTable = `CREATE TABLE IF NOT EXISTS service_mode(
             id INTEGER PRIMARY KEY CHECK(id = 1), team_id TEXT NOT NULL, service_id TEXT NOT NULL,
             started INTEGER NOT NULL, ends INTEGER NOT NULL, started_by TEXT NOT NULL)`

// onlineSeconds: a computer counts as online when the server heard from it in the last 3
// minutes (ONLINE_SECONDS in web/admin/format.ts).
const onlineSeconds = 180

// ServiceComputer is a Church Show computer of someone on the show's team. Ready means online
// and seen after the show's last save (seenSince, which says why that can take a minute or two).
type ServiceComputer struct {
	AdminDevice
	Online bool `json:"online"`
	Ready  bool `json:"ready"`
}

// ServiceSession is Service Mode while it's on.
type ServiceSession struct {
	Started   int64  `json:"started"`
	Ends      int64  `json:"ends"`
	StartedBy string `json:"started_by"`
}

// ServiceMode is what the Service Mode page shows. Session is null while Service Mode is off.
// Show is the Service Mode show while it's on (null if it was deleted since), otherwise the
// show the page asked about (null when it asked about none). Stale counts the team's
// computers left out because they weren't seen in StaleDays (Settings.StaleSeconds).
type ServiceMode struct {
	Session   *ServiceSession   `json:"session"`
	Checked   int64             `json:"checked"`
	Show      *AdminShow        `json:"show"`
	Computers []ServiceComputer `json:"computers"`
	Stale     int               `json:"stale"`
	StaleDays int64             `json:"stale_days"`
}

// showRef names a team service.
type showRef struct{ team, service ID }

type serviceModeRow struct {
	showRef
	ServiceSession
}

// serviceModeOn is the Service Mode row when it's on at time t, or nil.
func serviceModeOn(c *Conn, t int64) (*serviceModeRow, error) {
	var m serviceModeRow
	err := c.QueryRow("SELECT team_id, service_id, started, ends, started_by FROM service_mode WHERE ends > ?1", t).
		Scan(&m.team, &m.service, &m.Started, &m.Ends, &m.StartedBy)
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &m, nil
}

// serviceShow is one show as the Shows page lists it, or nil when the team has no such service.
func serviceShow(c *Conn, ref showRef) (*AdminShow, error) {
	s, err := scanAdminShow(c.QueryRow(serviceListSQL("WHERE s.team_id = ?1 AND s.id = ?2", "s.id"), ref.team, ref.service))
	if ok, err := noRows(err); !ok {
		return nil, err
	}
	return &s, nil
}

// serviceComputers is every Church Show computer of the team's active members seen in the last
// stale seconds, not ready first, then as the Devices page sorts them, and how many were left out.
func serviceComputers(c *Conn, show *AdminShow, t, stale int64) ([]ServiceComputer, int, error) {
	devices, err := queryAll(c, scanAdminDevice, adminDeviceCols+
		` JOIN team_members m ON m.user_id = d.user_id
         WHERE m.team_id = ?1 AND d.app = 'churchshow' AND u.disabled = 0 ORDER BY `+adminDeviceOrder, show.TeamID)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ServiceComputer, 0, len(devices))
	for _, d := range devices {
		if t-d.LastSeen >= stale {
			continue
		}
		online := t-d.LastSeen < onlineSeconds
		out = append(out, ServiceComputer{AdminDevice: d, Online: online, Ready: online && seenSince(d.LastSeen, show.UpdatedAt)})
	}
	slices.SortStableFunc(out, func(a, b ServiceComputer) int { return cmp.Compare(sqlBool(a.Ready), sqlBool(b.Ready)) })
	return out, len(devices) - len(out), nil
}

// serviceModeRead is Service Mode at time t with its show's computers, inside the caller's
// transaction. While it's off, ask names the show to check (errNotFound when it doesn't
// exist); with none, there's no show and nothing else is read.
func serviceModeRead(c *Conn, t int64, ask *showRef, set *Settings) (*ServiceMode, error) {
	m, err := serviceModeOn(c, t)
	if err != nil {
		return nil, err
	}
	out := serviceModeOff(t, set)
	switch {
	case m != nil:
		out.Session = &m.ServiceSession
		out.Show, err = serviceShow(c, m.showRef)
	case ask != nil:
		out.Show, err = serviceShow(c, *ask)
		if err == nil && out.Show == nil {
			err = errNotFound
		}
	}
	if err != nil || out.Show == nil {
		return out, err
	}
	out.Computers, out.Stale, err = serviceComputers(c, out.Show, t, set.StaleSeconds())
	return out, err
}

// serviceModeOff is Service Mode off at time t with no show.
func serviceModeOff(t int64, set *Settings) *ServiceMode {
	return &ServiceMode{Checked: t, Computers: []ServiceComputer{}, StaleDays: set.StaleSeconds() / day}
}

// serviceModeState is serviceModeRead in its own read transaction.
func serviceModeState(c *Conn, t int64, ask *showRef, set *Settings) (out *ServiceMode, err error) {
	err = c.Tx(false, func() error {
		out, err = serviceModeRead(c, t, ask, set)
		return err
	})
	return
}

// serviceModeStart turns Service Mode on for a show at time t, or moves it to another show
// with a fresh end time (the Service Mode length setting now), and answers the new state from
// the same transaction. errNotFound when the team has no such service.
func serviceModeStart(c *Conn, ref showRef, by *User, t int64, set *Settings) (out *ServiceMode, err error) {
	err = c.Tx(true, func() error {
		show, err := serviceShow(c, ref)
		if err != nil {
			return err
		}
		if show == nil {
			return errNotFound
		}
		// One that ran out and that nobody ended goes in the activity now that its row is replaced.
		if old, err := serviceModeOn(c, 0); err != nil {
			return err
		} else if old != nil && old.Ends <= t {
			if err := activityRecordServiceEnd(c, old, by, t); err != nil {
				return err
			}
		}
		if _, err := c.Exec(`INSERT OR REPLACE INTO service_mode(id, team_id, service_id, started, ends, started_by)
                             VALUES(1, ?1, ?2, ?3, ?4, ?5)`, ref.team, ref.service, t, t+set.ServiceModeSeconds(), by.Name); err != nil {
			return err
		}
		if err := activityRecord(c, t, storedServiceStart, by.ID, activityDetail{
			By: by.Name, Team: ref.team, Service: ref.service, Show: show.Name, TeamName: show.TeamName}); err != nil {
			return err
		}
		out, err = serviceModeRead(c, t, nil, set)
		return err
	})
	return
}

// serviceModeEnd turns Service Mode off at time t and answers the new state from the same
// transaction, for the show Service Mode was on (or ask when it had none; no show when that's
// gone). wasOn reports whether it was on.
func serviceModeEnd(c *Conn, t int64, ask *showRef, by *User, set *Settings) (out *ServiceMode, wasOn bool, err error) {
	err = c.Tx(true, func() error {
		var ended serviceModeRow
		err := c.QueryRow("DELETE FROM service_mode RETURNING team_id, service_id, started, ends, started_by").
			Scan(&ended.team, &ended.service, &ended.Started, &ended.Ends, &ended.StartedBy)
		found, err := noRows(err)
		if err != nil {
			return err
		}
		if found {
			wasOn = ended.Ends > t
			ask = &ended.showRef
			if err := activityRecordServiceEnd(c, &ended, by, t); err != nil {
				return err
			}
		}
		out, err = serviceModeRead(c, t, ask, set)
		if errors.Is(err, errNotFound) {
			// The show was deleted: Service Mode is off all the same.
			out, err = serviceModeOff(t, set), nil
		}
		return err
	})
	return
}
