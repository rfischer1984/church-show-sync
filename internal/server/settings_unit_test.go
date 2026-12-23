package server

// Settings and Back Up Now parts the conformance tests can't reach over HTTP: the backup lock
// and the settings cache.

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

func testApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	q := uint64(4 * mib)
	c := &Config{Data: filepath.Join(dir, "data"), MaxUpload: mib, Quota: &q, BackupDir: filepath.Join(dir, "backups"),
		BackupKeep: 2, FromEnv: map[string]bool{"SYNC_QUOTA_MB": true}}
	a, err := OpenApp(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.DB.Close() })
	return a
}

func TestRunBackupOneAtATime(t *testing.T) {
	a := testApp(t)
	a.backingUp.Store(true)
	if _, err := RunBackup(a); !errors.Is(err, errBackupRunning) {
		t.Fatalf("a second backup while one runs: got %v", err)
	}
	a.backingUp.Store(false)
	var wg sync.WaitGroup
	var mu sync.Mutex
	made, busy := 0, 0
	for range 8 {
		wg.Go(func() {
			_, err := RunBackup(a)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				made++
			case errors.Is(err, errBackupRunning):
				busy++
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if made == 0 || made+busy != 8 {
		t.Fatalf("made %d, refused %d", made, busy)
	}
	if a.backingUp.Load() {
		t.Fatal("the lock is still held")
	}
	if n := len(snapshots(a.Config.BackupDir, &nightlyBackups)); n > 2 {
		t.Fatalf("%d backups kept, want at most 2", n)
	}
}

func TestSettingsCacheAndPrecedence(t *testing.T) {
	a := testApp(t)
	s := a.Settings()
	if *s.Quota() != 4*mib || s.MaxUpload() != mib || s.BackupKeep() != 2 || s.ServiceModeSeconds() != 3*3600 {
		t.Fatalf("setup values: quota %d, upload %d, keep %d, service %d", *s.Quota(), s.MaxUpload(), s.BackupKeep(), s.ServiceModeSeconds())
	}
	admin := &User{ID: "admin", Name: "Admin"}
	save := func(ch ...settingChange) {
		t.Helper()
		if err := a.DB.Run(func(c *Conn) error { return settingsSave(c, a.Config, ch, admin, now()) }); err != nil {
			t.Fatal(err)
		}
	}
	save(settingChange{id: setQuota, value: 0}, settingChange{id: setDeviceDays, value: 30})
	if a.Settings() != s {
		t.Fatal("a save that isn't followed by dropSettings shouldn't be read before the snapshot is stale")
	}
	a.dropSettings()
	if a.Settings().Quota() != nil || a.Settings().DeviceSeconds() != 30*day {
		t.Fatal("after a save, the saved values count")
	}
	save(settingChange{id: setQuota, clear: true})
	a.dropSettings()
	if q := a.Settings().Quota(); q == nil || *q != 4*mib {
		t.Fatal("cleared: back to the setup value")
	}
	// A saved value outside the range (a hand edit) is ignored.
	if err := a.DB.Run(func(c *Conn) error {
		return settingsPut(c, "service_mode_hours", savedSetting{Value: 500, Updated: now(), UpdatedBy: "x"})
	}); err != nil {
		t.Fatal(err)
	}
	a.dropSettings()
	if a.Settings().ServiceModeSeconds() != 3*3600 {
		t.Fatal("an out-of-range saved value counts")
	}

	// Readers and saves at once (run with -race).
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for range 50 {
				_ = a.Settings().MaxUpload()
			}
		})
		wg.Go(func() {
			ch := []settingChange{{id: setMaxUpload, value: int64(i + 2)}}
			if err := a.DB.Run(func(c *Conn) error { return settingsSave(c, a.Config, ch, admin, now()) }); err != nil {
				t.Error(err)
			}
			a.dropSettings()
		})
	}
	wg.Wait()
	a.dropSettings()
	if got := a.Settings().MaxUpload(); got < 2*mib || got > 5*mib {
		t.Fatalf("largest upload after the saves: %d", got)
	}
}

func TestSettingWords(t *testing.T) {
	for _, c := range []struct {
		id   settingID
		v    int64
		want string
	}{
		{setQuota, 0, "No limit"}, {setQuota, 20480, "20 GB"}, {setQuota, 1500, "1,500 MB"}, {setQuota, 10485760, "10,240 GB"},
		{setMaxUpload, 1, "1 MB"}, {setBackupKeep, 1, "1 backup"}, {setServiceHours, 3, "3 hours"}, {setDeviceDays, 1, "1 day"},
	} {
		if got := settingDefs[c.id].valueWords(c.v); got != c.want {
			t.Errorf("%s %d: got %q, want %q", settingDefs[c.id].key, c.v, got, c.want)
		}
	}
}
