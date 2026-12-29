package conformance

// The admin page's Settings routes (/v1/admin/settings, /v1/admin/backups…).
// The harness sets SYNC_MAX_UPLOAD_MB=1, SYNC_QUOTA_MB=4 and SYNC_BACKUP_KEEP=2.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const settingsURL = "/v1/admin/settings"
const backupsURL = "/v1/admin/backups"

type setSetup struct {
	*T
	t                *testing.T
	adminPage, admin string
	pat              string
}

func setNew(t *testing.T, extra ...string) *setSetup {
	s := &setSetup{T: newT(t, extra...), t: t}
	s.account("admin@x.org", "Admin", true)
	s.account("pat@x.org", "Pat Lee", false)
	s.adminPage = s.login("admin@x.org", "suite-admin", "Admin page")
	s.admin = s.login("admin@x.org", "churchshow", "Sanctuary")
	s.pat = s.login("pat@x.org", "churchshow", "Broadcast")
	return s
}

func (s *setSetup) settings() any {
	s.t.Helper()
	r := s.call("GET", settingsURL, s.adminPage, nil)
	expect(s.t, r, 200, "settings")
	return r.V
}

func (s *setSetup) save(body M) any {
	s.t.Helper()
	r := s.json("PUT", settingsURL, s.adminPage, body)
	expect(s.t, r, 200, fmt.Sprint("save ", body))
	return r.V
}

func (s *setSetup) kindTexts(kind string) []string {
	s.t.Helper()
	r := s.call("GET", activityURL+"?kind="+kind, s.adminPage, nil)
	expect(s.t, r, 200, "activity")
	return texts(arr(get(r.V, "events")))
}

func filler(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i%251) ^ seed
	}
	return b
}

// resumable sends a whole file as one piece of a resumable upload.
func (s *setSetup) resumable(token string, b []byte) int {
	s.t.Helper()
	return s.call("PUT", fmt.Sprintf("/v1/uploads/%s?offset=0&total=%d", hexSha(b), len(b)), token, b).Code
}

func TestSettingsRefuseOtherApps(t *testing.T) {
	s := setNew(t)
	patPage := s.login("pat@x.org", "suite-admin", "Admin page")
	for _, route := range [][2]string{
		{"GET", settingsURL}, {"PUT", settingsURL}, {"GET", backupsURL}, {"POST", backupsURL}, {"GET", backupsURL + "/sync-1.sqlite"},
	} {
		method, uri := route[0], route[1]
		errorIs(t, s.json(method, uri, "", M{}), 401, "Sign in first.")
		errorIs(t, s.json(method, uri, patPage, M{}), 403, "Only the server's admin can do that.")
		errorIs(t, s.json(method, uri, s.admin, M{}), 403, "This app can't use that address. Use the server's admin page.")
		errorIs(t, s.json(method, uri, s.pat, M{}), 403, "This app can't use that address. Use the server's admin page.")
	}
}

func TestSettingsSourcesAndPrecedence(t *testing.T) {
	s := setNew(t)
	v := s.settings()
	eq(t, get(v, "settings", "quota_mb"), M{"value": 4, "value_words": "4 MB", "source": "env", "setup": 4, "setup_source": "env", "setup_words": "4 MB", "default": 20480, "min": 1, "max": 10485760, "no_limit": true, "env": "SYNC_QUOTA_MB"})
	eq(t, get(v, "settings", "max_upload_mb", "source"), "env")
	eq(t, get(v, "settings", "max_upload_mb", "value"), 1)
	eq(t, get(v, "settings", "backup_keep", "value"), 2)
	eq(t, get(v, "settings", "service_mode_hours"), M{"value": 3, "value_words": "3 hours", "source": "default", "setup": 3, "setup_source": "default", "setup_words": "3 hours", "default": 3, "min": 1, "max": 12, "no_limit": false})
	eq(t, get(v, "settings", "stale_days", "value"), 30)
	eq(t, get(v, "settings", "activity_days", "value"), 90)
	eq(t, get(v, "settings", "device_days", "value"), 180)
	eq(t, get(v, "settings", "device_days", "min"), 30)
	eq(t, get(v, "settings", "device_days", "max"), 730)

	// A saved value wins over the setup file, and says who saved it.
	v = s.save(M{"quota_mb": 10240, "service_mode_hours": 4})
	quota := get(v, "settings", "quota_mb")
	eq(t, get(quota, "value"), 10240)
	eq(t, get(quota, "source"), "saved")
	eq(t, get(quota, "setup"), 4)
	eq(t, get(quota, "setup_source"), "env", "a saved value still says its fallback is the setup file")
	eq(t, get(v, "settings", "service_mode_hours", "setup_source"), "default")
	eq(t, get(quota, "updated_by"), "Admin")
	if num(get(quota, "updated")) < time.Now().Unix()-60 {
		t.Fatalf("updated isn't now: %v", quota)
	}
	eq(t, get(v, "settings", "service_mode_hours", "source"), "saved")
	eq(t, get(v, "settings", "max_upload_mb", "source"), "env", "settings not in the request stay as they were")
	eq(t, get(s.json("GET", "/v1/me", s.pat, nil).V, "storage", "limit"), 10240*1024*1024)

	// It's kept across a restart.
	s.restart()
	eq(t, get(s.settings(), "settings", "quota_mb", "value"), 10240)

	// Use setup file value clears it.
	v = s.save(M{"clear": []string{"quota_mb", "service_mode_hours", "quota_mb"}})
	eq(t, get(v, "settings", "quota_mb", "value"), 4)
	eq(t, get(v, "settings", "quota_mb", "source"), "env")
	eq(t, get(v, "settings", "quota_mb", "updated"), nil)
	eq(t, get(v, "settings", "service_mode_hours", "source"), "default")
	eq(t, get(s.json("GET", "/v1/me", s.pat, nil).V, "storage", "limit"), 4*1024*1024)
	// Clearing what isn't saved, or saving the same value again, records nothing.
	s.save(M{"clear": []string{"quota_mb"}})
	s.save(M{"backup_keep": 2})
	s.save(M{"backup_keep": 2})
	eq(t, get(s.settings(), "settings", "backup_keep", "source"), "saved")

	eq(t, s.kindTexts("settings"), []string{
		"Admin set how long Service Mode lasts back to the default, 3 hours",
		"Admin set storage per account back to the setup file value, 4 MB",
		"Admin changed how long Service Mode lasts from 3 hours to 4 hours",
		"Admin changed storage per account from 4 MB to 10 GB",
	})
	r := s.call("GET", activityURL+"?kind=settings", s.adminPage, nil)
	eq(t, get(r.V, "events", 0, "account", "name"), "Admin")
	eq(t, get(r.V, "events", 0, "link"), "#settings")
}

func TestSettingsDefaultsWithoutSetupFile(t *testing.T) {
	s := setNew(t, "SYNC_QUOTA_MB=", "SYNC_MAX_UPLOAD_MB=", "SYNC_BACKUP_KEEP=")
	v := s.settings()
	eq(t, get(v, "settings", "quota_mb", "value"), 20480)
	eq(t, get(v, "settings", "quota_mb", "source"), "default")
	eq(t, get(v, "settings", "max_upload_mb", "value"), 2048)
	eq(t, get(v, "settings", "max_upload_mb", "source"), "default")
	eq(t, get(v, "settings", "backup_keep", "value"), 7)
	s.save(M{"quota_mb": 0})
	eq(t, get(s.settings(), "settings", "quota_mb", "value"), 0)
	eq(t, get(s.settings(), "settings", "quota_mb", "setup_source"), "default", "no setup file value: the fallback is the default")
	eq(t, get(s.json("GET", "/v1/me", s.pat, nil).V, "storage", "limit"), nil, "no limit")
	eq(t, s.kindTexts("settings"), []string{"Admin changed storage per account from 20 GB to no limit"})
	v = s.save(M{"clear": []string{"quota_mb"}})
	eq(t, get(v, "settings", "quota_mb", "value"), 20480)
	eq(t, s.kindTexts("settings")[0], "Admin set storage per account back to the default, 20 GB")

	// SYNC_QUOTA_MB=0 in the setup file is no limit too.
	z := setNew(t, "SYNC_QUOTA_MB=0")
	eq(t, get(z.settings(), "settings", "quota_mb", "value"), 0)
	eq(t, get(z.settings(), "settings", "quota_mb", "source"), "env")
}

func TestSettingsRangesAreChecked(t *testing.T) {
	s := setNew(t)
	for _, c := range []struct {
		body M
		text string
	}{
		{M{"quota_mb": -1}, "Storage per account must be from 1 MB to 10,240 GB, or No limit."},
		{M{"quota_mb": 10485761}, "Storage per account must be from 1 MB to 10,240 GB, or No limit."},
		{M{"max_upload_mb": 0}, "Largest upload must be from 1 MB to 100 GB."},
		{M{"max_upload_mb": 102401}, "Largest upload must be from 1 MB to 100 GB."},
		{M{"backup_keep": 0}, "Backups to keep must be a whole number from 1 to 90."},
		{M{"backup_keep": 91}, "Backups to keep must be a whole number from 1 to 90."},
		{M{"service_mode_hours": 13}, "Service Mode length must be a whole number from 1 to 12 hours."},
		{M{"service_mode_hours": 0}, "Service Mode length must be a whole number from 1 to 12 hours."},
		{M{"stale_days": 6}, "Old computers left out of Service Mode must be a whole number from 7 to 365 days."},
		{M{"activity_days": 366}, "Activity kept must be a whole number from 7 to 365 days."},
		{M{"device_days": 29}, "Unused computers signed out must be a whole number from 30 to 730 days."},
		// One bad value refuses the whole request.
		{M{"service_mode_hours": 5, "device_days": 1000}, "Unused computers signed out must be a whole number from 30 to 730 days."},
		{M{"clear": []string{"colour"}}, `There's no setting called "colour".`},
		{M{"colour": 5}, `There's no setting called "colour".`},
		{M{"quota_mb": 5, "colour": 5}, `There's no setting called "colour".`},
		{M{"quota_mb": 5, "clear": []string{"quota_mb"}}, "Storage per account can't be changed and cleared at once."},
	} {
		errorIs(t, s.json("PUT", settingsURL, s.adminPage, c.body), 400, c.text)
	}
	r := s.call("PUT", settingsURL, s.adminPage, []byte(`{"service_mode_hours": 2.5}`))
	expect(t, r, 400, "a fraction")
	if !strings.HasPrefix(get(r.V, "error").(string), "The request isn't in the expected form: ") {
		t.Fatalf("a fraction: %s", r.Bytes)
	}
	v := s.settings()
	eq(t, get(v, "settings", "service_mode_hours", "value"), 3, "nothing was saved")
	eq(t, get(v, "settings", "device_days", "value"), 180)
	eq(t, s.kindTexts("settings"), []string{})
}

// Storage per account and Largest upload take effect at once, for plain and resumable uploads.
func TestSettingsLimitsTakeEffectLive(t *testing.T) {
	s := setNew(t)
	big := filler(1_500_000, 1) // over the setup file's 1 MB
	code, _ := s.upload(s.pat, big)
	eq(t, code, 413, "over the setup file's largest upload")
	eq(t, s.resumable(s.pat, filler(1_500_000, 2)), 413, "resumable, over the setup file's largest upload")

	s.save(M{"max_upload_mb": 2})
	code, _ = s.upload(s.pat, big)
	eq(t, code, 201, "under the new largest upload")
	eq(t, s.resumable(s.pat, filler(1_500_000, 2)), 201, "resumable, under the new largest upload")
	code, _ = s.upload(s.pat, filler(2*1024*1024+1, 3))
	eq(t, code, 413, "over the new largest upload")

	s.save(M{"max_upload_mb": 1})
	code, _ = s.upload(s.pat, filler(1_500_000, 4))
	eq(t, code, 413, "lowered again")
	eq(t, s.resumable(s.pat, filler(1_500_000, 5)), 413, "resumable, lowered again")

	// Pat uses about 3 MB now. With 3 MB per account, another 0.9 MB doesn't fit.
	s.save(M{"quota_mb": 3})
	eq(t, get(s.json("GET", "/v1/me", s.pat, nil).V, "storage", "limit"), 3*1024*1024)
	small := filler(900_000, 6)
	code, _ = s.upload(s.pat, small)
	eq(t, code, 507, "over the new storage limit")
	eq(t, s.resumable(s.pat, small), 507, "resumable, over the new storage limit")
	s.save(M{"quota_mb": 10})
	code, _ = s.upload(s.pat, small)
	eq(t, code, 201, "under the raised storage limit")
	eq(t, s.resumable(s.pat, filler(900_000, 7)), 201, "resumable, under the raised storage limit")

	storage := get(s.settings(), "storage")
	if num(get(storage, "used")) < 4_000_000 || num(get(storage, "largest")) < 4_000_000 {
		t.Fatalf("storage use doesn't count Pat's files: %v", storage)
	}
	eq(t, get(storage, "accounts"), 2)
}

func TestServiceModeLengthAppliesToNextStart(t *testing.T) {
	s := smNew(t)
	length := func(v any) int64 { return num(get(v, "session", "ends")) - num(get(v, "session", "started")) }
	r := s.json("PUT", settingsURL, s.adminPage, M{"service_mode_hours": 5})
	expect(t, r, 200, "save")
	r = s.start(s.teamID, s.showID)
	expect(t, r, 200, "start")
	eq(t, length(r.V), 5*3600)
	// A change while it's on leaves the running one alone.
	expect(t, s.json("PUT", settingsURL, s.adminPage, M{"service_mode_hours": 2}), 200, "save")
	eq(t, length(s.state("")), 5*3600)
	expect(t, s.call("DELETE", serviceModeURL, s.adminPage, nil), 200, "end")
	r = s.start(s.teamID, s.showID)
	eq(t, length(r.V), 2*3600)

	// Ending on its own says how long it lasted.
	s.exec("UPDATE service_mode SET started = started - 7200, ends = ends - 7200")
	r = s.call("GET", activityURL+"?kind=service-mode", s.adminPage, nil)
	expect(t, r, 200, "activity")
	if !slices.ContainsFunc(texts(arr(get(r.V, "events"))), func(text string) bool {
		return strings.HasPrefix(text, "Service Mode for Sunday (Worship) ended on its own after 2 hours.")
	}) {
		t.Fatalf("no line for ending on its own after 2 hours: %s", r.Bytes)
	}
}

func TestServiceModeStaleDaysSetting(t *testing.T) {
	s := smNew(t)
	dave := s.user("Dave", false)
	s.member("/v1/teams/"+s.teamID, s.admin, dave, false)
	s.exec("UPDATE devices SET last_seen = ?1 WHERE user_id = ?2 AND app = 'churchshow'", time.Now().Unix()-40*86400, dave.id)
	v := s.state(s.show())
	eq(t, get(v, "stale"), 1)
	eq(t, get(v, "stale_days"), 30)
	expect(t, s.json("PUT", settingsURL, s.adminPage, M{"stale_days": 60}), 200, "save")
	v = s.state(s.show())
	eq(t, get(v, "stale"), 0)
	eq(t, get(v, "stale_days"), 60)
	eq(t, len(arr(get(v, "computers"))), 3)
}

// The nightly cleanup goes by the cleanup settings. It runs when the server starts and the
// newest backup is more than a day old (or there's none), so the test removes the backups and
// restarts.
func TestCleanupSettingsDrivePrune(t *testing.T) {
	s := setNew(t)
	s.save(M{"device_days": 30, "activity_days": 10})
	old := s.login("pat@x.org", "churchshow", "Old Laptop")
	recent := s.login("pat@x.org", "churchshow", "Spare Laptop")
	oldID, recentID := get(s.json("GET", "/v1/me", old, nil).V, "device_id"), get(s.json("GET", "/v1/me", recent, nil).V, "device_id")
	s.stop()
	t0 := time.Now().Unix()
	s.exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", t0-40*86400, oldID)
	s.exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", t0-20*86400, recentID)
	s.exec("INSERT INTO activity_events(at, kind, actor, detail) VALUES(?1, 'setting-changed', '', '{\"by\":\"Old\"}')", t0-20*86400)
	s.exec("INSERT INTO activity_events(at, kind, actor, detail) VALUES(?1, 'setting-changed', '', '{\"by\":\"Recent\"}')", t0-5*86400)
	if err := os.RemoveAll(filepath.Join(s.dir, "backups")); err != nil {
		t.Fatal(err)
	}
	s.start()

	count := func(q string, args ...any) int {
		d := s.db()
		defer d.Close()
		var n int
		if err := d.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	deadline := time.Now().Add(15 * time.Second)
	for count("SELECT COUNT(*) FROM devices WHERE id = ?1", oldID) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the cleanup didn't sign out the computer not seen in 40 days")
		}
		time.Sleep(50 * time.Millisecond)
	}
	eq(t, count("SELECT COUNT(*) FROM devices WHERE id = ?1", recentID), 1, "seen 20 days ago: still signed in")
	errorIs(t, s.call("GET", "/v1/me", old, nil), 401, "This device was signed out. Sign in again.")
	eq(t, count("SELECT COUNT(*) FROM activity_events WHERE json_extract(detail, '$.by') = 'Old'"), 0, "20 days old: removed")
	eq(t, count("SELECT COUNT(*) FROM activity_events WHERE json_extract(detail, '$.by') = 'Recent'"), 1, "5 days old: kept")
	eq(t, count("SELECT COUNT(*) FROM activity_events WHERE kind = 'setting-changed' AND at >= ?1", t0-60), 2, "today's setting changes: kept")
}

func TestBackUpNowListAndDownload(t *testing.T) {
	s := setNew(t)
	dir := filepath.Join(s.dir, "backups")
	list := func() []any {
		r := s.call("GET", backupsURL, s.adminPage, nil)
		expect(t, r, 200, "backups")
		eq(t, get(r.V, "folder"), dir)
		eq(t, get(r.V, "running"), false)
		return arr(get(r.V, "files"))
	}
	s.firstBackup()
	before := list() // the one the server made when it started
	eq(t, len(before), 1)

	time.Sleep(1100 * time.Millisecond) // a new second, so the new backup sorts newest
	r := s.call("POST", backupsURL, s.adminPage, nil)
	expect(t, r, 200, "Back Up Now")
	name := get(r.V, "backup", "name").(string)
	if !strings.HasPrefix(name, "manual-sync-") || !strings.HasSuffix(name, ".sqlite") {
		t.Fatalf("backup name %q", name)
	}
	eq(t, get(r.V, "backup", "manual"), true)
	file, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal("Back Up Now made no file: ", err)
	}
	eq(t, get(r.V, "backup", "size"), len(file))
	files := list()
	eq(t, len(files), 2)
	eq(t, get(files[0], "name"), name, "newest first")
	eq(t, get(files[0], "size"), len(file))
	eq(t, get(files[0], "manual"), true)
	eq(t, get(files[1], "manual"), false, "the nightly one")
	eq(t, get(r.V, "backups", "files"), files)

	got := s.call("GET", backupsURL+"/"+name, s.adminPage, nil)
	expect(t, got, 200, "download")
	if !bytes.Equal(got.Bytes, file) {
		t.Fatal("the download isn't the backup file")
	}
	eq(t, got.Header.Get("Content-Type"), "application/vnd.sqlite3")
	eq(t, got.Header.Get("Content-Disposition"), `attachment; filename="`+name+`"`)
	eq(t, got.Header.Get("Cache-Control"), "no-store")
	// A nightly backup downloads the same way.
	nightly := get(files[1], "name").(string)
	expect(t, s.call("GET", backupsURL+"/"+nightly, s.adminPage, nil), 200, "nightly download")

	// HEAD answers the headers and isn't a download.
	head := s.call("HEAD", backupsURL+"/"+name, s.adminPage, nil)
	expect(t, head, 200, "HEAD")
	eq(t, head.Header.Get("Content-Length"), fmt.Sprint(len(file)))
	eq(t, len(head.Bytes), 0)
	eq(t, len(s.kindTexts("backup")), 3, "Back Up Now and two downloads; no HEAD")

	// Only names the list has, exactly.
	if err := os.Symlink(filepath.Join(s.dir, "data", "sync.sqlite"), filepath.Join(dir, "sync-link.sqlite")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.dir, "data", "sync-9.sqlite"), []byte("not a backup"), 0o644); err != nil {
		t.Fatal(err)
	}
	const gone = "There's no backup with that name. Reload the page to see the backups there are now."
	for _, bad := range []string{
		"sync-link.sqlite", "sync-1.sqlite", "manual-sync-1.sqlite", "..%2Fdata%2Fsync.sqlite", "..%2Fdata%2Fsync-9.sqlite", "%2E%2E", "..",
		escaped(name[:len(name)-1]), escaped(strings.ToUpper(name)), escaped(name + " "), "..%2F" + name, ".%2F" + name,
	} {
		r := s.call("GET", backupsURL+"/"+bad, s.adminPage, nil)
		if r.Code == 200 {
			t.Fatalf("%s: downloaded", bad)
		}
		if r.Code == 404 {
			eq(t, get(r.V, "error"), gone, bad)
		}
	}
	eq(t, len(list()), 2, "the link isn't listed")
	// A path with a slash in it doesn't reach the route at all.
	expect(t, s.call("GET", backupsURL+"/../data/sync.sqlite", s.adminPage, nil), 404, "a path")

	// Backups to keep applies to the next nightly backup (here `suite-sync backup`, the same
	// code), and never removes a manual one.
	s.save(M{"backup_keep": 1})
	time.Sleep(1100 * time.Millisecond)
	s.cli("", "backup")
	kinds := func() (nightly, manual []string) {
		for _, f := range list() {
			if get(f, "manual") == true {
				manual = append(manual, get(f, "name").(string))
			} else {
				nightly = append(nightly, get(f, "name").(string))
			}
		}
		return
	}
	nightlies, manuals := kinds()
	eq(t, len(nightlies), 1)
	if nightlies[0] == nightly {
		t.Fatal("the older nightly backup is still there")
	}
	eq(t, manuals, []string{name})

	// Back Up Now keeps its own newest five and leaves the nightly ones alone.
	var newest string
	for range 6 {
		r = s.call("POST", backupsURL, s.adminPage, nil)
		expect(t, r, 200, "Back Up Now")
		newest = get(r.V, "backup", "name").(string)
	}
	after, manuals := kinds()
	eq(t, after, nightlies, "nightly backups stay")
	eq(t, len(manuals), 5)
	if slices.Contains(manuals, name) {
		t.Fatal("the oldest manual backup is still there")
	}
	if !slices.Contains(manuals, newest) {
		t.Fatal("the newest manual backup is missing")
	}

	acts := s.kindTexts("backup")
	eq(t, len(acts), 9)
	eq(t, acts[0], fmt.Sprintf("Admin backed up the server now: %s (%s)", newest, sizeWords(get(r.V, "backup", "size"))))
	eq(t, acts[6], fmt.Sprintf("Admin downloaded the backup %s (%s)", nightly, sizeWords(get(files[1], "size"))))
	eq(t, acts[7], fmt.Sprintf("Admin downloaded the backup %s (%s)", name, sizeWords(float64(len(file)))))
	eq(t, acts[8], fmt.Sprintf("Admin backed up the server now: %s (%s)", name, sizeWords(float64(len(file)))))
	if !slices.Contains(s.kindTexts(""), acts[7]) {
		t.Fatal("backup lines aren't in the full list")
	}
}

// escaped escapes a name for the address the way the admin page does (encodeURIComponent).
func escaped(name string) string {
	return strings.NewReplacer(" ", "%20", "/", "%2F").Replace(name)
}

// sizeWords is a byte count as the server's activity lines write it (byteWords).
func sizeWords(v any) string {
	n := v.(float64)
	switch {
	case n < 1e3:
		return fmt.Sprintf("%d bytes", int64(n))
	case n < 1e6:
		return fmt.Sprintf("%.1f KB", n/1e3)
	}
	return fmt.Sprintf("%.1f MB", n/1e6)
}
