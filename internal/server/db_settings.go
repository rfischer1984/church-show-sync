package server

// The admin page's saved settings (settings.go has what they mean). A saved value wins over
// the server's setup (environment variables), which wins over the built-in default.
//
// They're kept in a Go-only table (goOnlyTables in db.go), so user_version stays 7. The Rust
// server doesn't know the table and goes by the environment variables alone.

const settingsTable = `CREATE TABLE IF NOT EXISTS server_settings(
             key TEXT PRIMARY KEY, value INTEGER NOT NULL, updated INTEGER NOT NULL, updated_by TEXT NOT NULL)`

// savedSetting is one row of server_settings.
type savedSetting struct {
	Value     int64
	Updated   int64
	UpdatedBy string
}

// settingsSaved is every saved setting by key. Rows for keys this version doesn't know are
// read too, and settingsFrom leaves them alone.
func settingsSaved(c *Conn) (map[string]savedSetting, error) {
	type row struct {
		key string
		savedSetting
	}
	rows, err := queryAll(c, func(r scanner) (x row, err error) {
		err = r.Scan(&x.key, &x.Value, &x.Updated, &x.UpdatedBy)
		return
	}, "SELECT key, value, updated, updated_by FROM server_settings")
	out := make(map[string]savedSetting, len(rows))
	for _, x := range rows {
		out[x.key] = x.savedSetting
	}
	return out, err
}

func settingsPut(c *Conn, key string, s savedSetting) error {
	_, err := c.Exec(`INSERT INTO server_settings(key, value, updated, updated_by) VALUES(?1, ?2, ?3, ?4)
         ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated = excluded.updated, updated_by = excluded.updated_by`,
		key, s.Value, s.Updated, s.UpdatedBy)
	return err
}

func settingsClear(c *Conn, key string) error {
	_, err := c.Exec("DELETE FROM server_settings WHERE key = ?1", key)
	return err
}

// settingsSave applies checked changes at time t in one transaction and records each one that
// changes the value or clears a saved one in the activity.
func settingsSave(c *Conn, cfg *Config, changes []settingChange, by *User, t int64) error {
	return c.Tx(true, func() error {
		before, err := settingsLoad(c, cfg)
		if err != nil {
			return err
		}
		for _, ch := range changes {
			apply := applySet
			if ch.clear {
				apply = applyClear
			}
			if err := apply(c, cfg, before, ch, by, t); err != nil {
				return err
			}
		}
		return nil
	})
}

// applyClear drops a saved value, if there is one, and records it.
func applyClear(c *Conn, cfg *Config, before *Settings, ch settingChange, by *User, t int64) error {
	d := &settingDefs[ch.id]
	if before.saved[ch.id] == nil {
		return nil
	}
	if err := settingsClear(c, d.key); err != nil {
		return err
	}
	return activityRecord(c, t, storedSettingCleared, by.ID, activityDetail{By: by.Name, Setting: d.words,
		From: d.valueWords(before.vals[ch.id]), To: d.valueWords(d.setupValue(cfg)), Source: d.setupSource(cfg)})
}

// applySet saves a value and records it when the value in effect changes. Saving the value in
// effect from the setup file or the default saves it here without a record.
func applySet(c *Conn, _ *Config, before *Settings, ch settingChange, by *User, t int64) error {
	d := &settingDefs[ch.id]
	old, saved := before.vals[ch.id], before.saved[ch.id]
	if saved != nil && saved.Value == ch.value {
		return nil
	}
	if err := settingsPut(c, d.key, savedSetting{Value: ch.value, Updated: t, UpdatedBy: by.Name}); err != nil {
		return err
	}
	if old == ch.value {
		return nil
	}
	return activityRecord(c, t, storedSettingChanged, by.ID, activityDetail{By: by.Name, Setting: d.words,
		From: d.valueWords(old), To: d.valueWords(ch.value)})
}
