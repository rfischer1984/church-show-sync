package server

import (
	"database/sql"
	"log/slog"
)

// localTable is a Go-only one-row table (goOnlyTables) for the Local Connections card
// (local_settings.go). turned_on is null when the setup file decides, name is "" for the default
// one, and web_address is "" for none.
const localTable = `CREATE TABLE IF NOT EXISTS local_settings(
             id INTEGER PRIMARY KEY CHECK(id = 1), turned_on INTEGER, announce INTEGER NOT NULL, name TEXT NOT NULL,
             web_address TEXT NOT NULL, updated INTEGER NOT NULL, updated_by TEXT NOT NULL)`

// localLoad is the settings in effect: the saved ones over the setup file's.
func localLoad(c *Conn, cfg *Config) (localSettings, error) {
	set := localSettings{On: cfg.Local, Source: localSetupSource(cfg), Announce: true, Name: defaultServerName}
	var on sql.NullBool
	var name string
	var updated int64
	err := c.QueryRow("SELECT turned_on, announce, name, web_address, updated, updated_by FROM local_settings").
		Scan(&on, &set.Announce, &name, &set.WebAddress, &updated, &set.UpdatedBy)
	if ok, err := noRows(err); !ok {
		return set, err
	}
	set.Updated = &updated
	if on.Valid {
		set.On, set.Source = on.Bool, "saved"
	}
	if name != "" {
		set.Name = name
	}
	return set, nil
}

// localSave saves a checked change at time t, records what's different in the activity, and gives
// the settings after it. If it fails they're the ones before.
func localSave(c *Conn, cfg *Config, before localSettings, change *LocalSave, by *User, t int64) (localSettings, error) {
	after := before
	err := c.Tx(true, func() (err error) {
		next := before
		if change.Announce != nil {
			next.Announce = *change.Announce
		}
		if change.Name != nil {
			next.Name = *change.Name
		}
		if next.Name == defaultServerName {
			next.Name = ""
		}
		if change.WebAddress != nil {
			next.WebAddress = *change.WebAddress
		}
		on := sql.NullBool{Bool: before.On, Valid: before.Source == "saved" && !change.Clear}
		if change.On != nil {
			on = sql.NullBool{Bool: *change.On, Valid: true}
		}
		if _, err := c.Exec(`INSERT OR REPLACE INTO local_settings(id, turned_on, announce, name, web_address, updated, updated_by)
             VALUES(1, ?1, ?2, ?3, ?4, ?5, ?6)`, on, next.Announce, next.Name, next.WebAddress, t, by.Name); err != nil {
			return err
		}
		if next, err = localLoad(c, cfg); err != nil {
			return err
		}
		record := func(kind, setting, from, to string) error {
			if from == to && kind == storedSettingChanged {
				return nil
			}
			return activityRecord(c, t, kind, by.ID, activityDetail{By: by.Name, Setting: setting, From: from, To: to, Source: localSetupSource(cfg)})
		}
		kind := storedSettingChanged
		if change.Clear && before.Source == "saved" {
			kind = storedSettingCleared
		}
		if err := record(kind, "Local Connections", onWords(before.On), onWords(next.On)); err != nil {
			return err
		}
		if err := record(storedSettingChanged, "the server's name", before.Name, next.Name); err != nil {
			return err
		}
		if err := record(storedSettingChanged, "the server's Web Address", noneWords(before.WebAddress), noneWords(next.WebAddress)); err != nil {
			return err
		}
		if err := record(storedSettingChanged, "announcing the server", onWords(before.Announce), onWords(next.Announce)); err != nil {
			return err
		}
		after = next
		return nil
	})
	if err != nil {
		return before, err
	}
	return after, nil
}

// localForgetOn clears a saved "on" in a database that's about to be restored, so the setup file
// decides.
func localForgetOn(staged string) error {
	d, err := connect(staged)
	if err != nil {
		return err
	}
	err = withConn(d, func(c *Conn) error {
		if err := c.ExecBatch(localTable); err != nil {
			return err
		}
		n, err := c.Changed("UPDATE local_settings SET turned_on = NULL WHERE turned_on = 1")
		if n > 0 {
			slog.Warn("restore: this server had no key for Local Connections, so turning them on wasn't restored. Turn them on in Settings if this server replaces the old one")
		}
		return err
	})
	d.Close()
	if err != nil {
		return err
	}
	return syncFile(staged)
}

func onWords(on bool) string {
	if on {
		return "On"
	}
	return "Off"
}

func noneWords(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
