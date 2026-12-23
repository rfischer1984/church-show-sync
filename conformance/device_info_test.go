package conformance

// Each computer's sync details on the admin page's Devices page (GET /v1/admin/devices/{id}):
// what Church Show reports in its User-Agent and X-Free-Space, the address its requests come
// from, its last batch of library changes and whether it checked in after the latest change to
// each space it syncs.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	uaMac     = "ChurchShow/0.81.0 (macOS 27.2.1; arm64)"
	uaWindows = "ChurchShow/0.81.0 (Windows 11 24H2; x64)"
	uaOld     = "ChurchShow/0.80.0"
	uaBrowser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Safari/605.1.15"
)

// diSetup is a server with an admin signed in on the admin page and Pat's account.
type diSetup struct {
	*T
	adminPage string
	patID     string
}

func diNew(t *testing.T, extra ...string) *diSetup {
	s := &diSetup{T: newT(t, extra...)}
	s.account("admin@x.org", "Admin", true)
	s.patID = s.account("pat@x.org", "Pat Lee", false)
	s.adminPage = s.login("admin@x.org", "suite-admin", "Admin page")
	return s
}

// seen makes a request as Church Show does, with these headers ("" leaves one out).
func (s *diSetup) seen(token, ua, free string, more ...string) {
	s.t.Helper()
	h := append([]string{}, more...)
	if ua != "" {
		h = append(h, "User-Agent", ua)
	}
	if free != "" {
		h = append(h, "X-Free-Space", free)
	}
	expect(s.t, s.do("GET", "/v1/me", token, nil, h...), 200, "request with details")
}

func (s *diSetup) deviceID(token string) string {
	s.t.Helper()
	return get(s.json("GET", "/v1/me", token, nil).V, "device_id").(string)
}

func (s *diSetup) details(id string) any {
	s.t.Helper()
	r := s.call("GET", "/v1/admin/devices/"+id, s.adminPage, nil)
	expect(s.t, r, 200, "device details")
	return r.V
}

func (s *diSetup) count(q string, args ...any) int64 {
	s.t.Helper()
	d := s.db()
	defer d.Close()
	var n int64
	if err := d.QueryRow(q, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func recent(t *testing.T, v any, what string) {
	t.Helper()
	if n := num(v); n == 0 || time.Now().Unix()-n > 60 {
		t.Fatalf("%s isn't a time in the last minute: %v", what, v)
	}
}

func TestDeviceInfoFromChurchShow(t *testing.T) {
	s := diNew(t)
	mac := s.login("pat@x.org", "churchshow", "Sanctuary")
	win := s.login("pat@x.org", "churchshow", "Broadcast")
	macID := s.deviceID(mac)
	// Nothing reported yet beyond what the request above (a Go client) said: no version.
	eq(t, get(s.details(macID), "info", "version"), nil)

	s.seen(mac, uaMac, "148000000000")
	s.seen(win, uaWindows, "9000000000")
	d := s.details(macID)
	eq(t, get(d, "info", "version"), "0.81.0")
	eq(t, get(d, "info", "os"), "macOS 27.2.1")
	eq(t, get(d, "info", "arch"), "arm64")
	eq(t, get(d, "info", "free_bytes"), float64(148000000000))
	eq(t, get(d, "info", "ip"), "127.0.0.1")
	recent(t, get(d, "info", "free_at"), "free_at")
	recent(t, get(d, "info", "ip_at"), "ip_at")
	eq(t, get(d, "version"), nil, "the details have it once, in info")

	list := s.call("GET", "/v1/admin/devices", s.adminPage, nil)
	broadcast := deviceNamed(t, list.V, "Broadcast")
	eq(t, get(broadcast, "version"), "0.81.0")
	eq(t, get(broadcast, "os"), "Windows 11 24H2")
	eq(t, get(broadcast, "free_bytes"), float64(9000000000))

	// Church Show before 0.81.0 sends its version only. A changed version is written at once,
	// and the operating system it no longer reports goes away.
	s.seen(win, uaOld, "")
	d = s.details(get(broadcast, "id").(string))
	eq(t, get(d, "info", "version"), "0.80.0")
	eq(t, get(d, "info", "os"), nil)
	eq(t, get(d, "info", "arch"), nil)
	eq(t, get(d, "info", "free_bytes"), float64(9000000000), "the last free space stays, with its time")

	old := s.login("pat@x.org", "churchshow", "Office")
	s.seen(old, uaOld, "")
	d = s.details(s.deviceID(old))
	eq(t, get(d, "info", "version"), "0.80.0")
	eq(t, get(d, "info", "os"), nil)
	eq(t, get(d, "info", "free_bytes"), nil)
}

func TestDeviceInfoBrowserRecordsNoVersion(t *testing.T) {
	s := diNew(t)
	s.seen(s.adminPage, uaBrowser, "123456")
	d := s.details(s.deviceID(s.adminPage))
	eq(t, get(d, "info", "version"), nil)
	eq(t, get(d, "info", "os"), nil)
	eq(t, get(d, "info", "ip"), "127.0.0.1")
	eq(t, get(d, "last_sync"), nil)
	eq(t, get(d, "personal_status"), nil)
}

func TestDeviceInfoSanitized(t *testing.T) {
	s := diNew(t)
	cases := []struct {
		ua, free          string
		version, os, arch any
		freeBytes         any
	}{
		{"ChurchShow/0.81.0 (macOS<script>; arm64)", "12abc", "0.81.0", nil, "arm64", nil},
		{"ChurchShow/0.81.0 (" + strings.Repeat("a", 65) + "; " + strings.Repeat("b", 17) + ")", "-5", "0.81.0", nil, nil, nil},
		{"ChurchShow/<b>hi</b> (macOS 27; arm64)", "99999999999999999999", nil, nil, nil, nil},
		{"ChurchShow/" + strings.Repeat("9", 33), "9007199254740993", nil, nil, nil, nil},
		{"ChurchShow/0.81.0 (macOS 27.2.1; arm64)" + strings.Repeat(" x", 120), "+5", nil, nil, nil, nil},
		{"churchshow/0.81.0 (macOS 27; arm64)", "9007199254740992", nil, nil, nil, float64(9007199254740992)},
		{"ChurchShow/0.81.0 (Linux; x86_64) extra", "0", "0.81.0", "Linux", "x86_64", float64(0)},
	}
	for i, c := range cases {
		token := s.login("pat@x.org", "churchshow", "Computer "+string(rune('A'+i)))
		s.seen(token, c.ua, c.free)
		d := s.details(s.deviceID(token))
		eq(t, get(d, "info", "version"), c.version, c.ua)
		eq(t, get(d, "info", "os"), c.os, c.ua)
		eq(t, get(d, "info", "arch"), c.arch, c.ua)
		eq(t, get(d, "info", "free_bytes"), c.freeBytes, c.free)
	}
}

// The address comes from Config.ClientIP: a forwarded address counts only from a trusted proxy.
func TestDeviceInfoAddressFollowsTrustedProxies(t *testing.T) {
	s := diNew(t)
	pat := s.login("pat@x.org", "churchshow", "Sanctuary")
	id := s.deviceID(pat)
	// The next request's address is written: the row is a minute old.
	s.exec("UPDATE device_info SET ip = '192.0.2.1', updated = updated - 61 WHERE device_id = ?1", id)
	s.seen(pat, uaMac, "", "X-Forwarded-For", "203.0.113.9", "CF-Connecting-IP", "198.51.100.7")
	eq(t, get(s.details(id), "info", "ip"), "127.0.0.1", "spoofed headers from an untrusted peer")

	p := diNew(t, "SYNC_TRUSTED_PROXIES=127.0.0.1")
	pat = p.login("pat@x.org", "churchshow", "Sanctuary")
	id = p.deviceID(pat) // from 127.0.0.1 itself
	p.exec("UPDATE device_info SET updated = updated - 61 WHERE device_id = ?1", id)
	p.seen(pat, uaMac, "", "X-Forwarded-For", "198.51.100.1, 203.0.113.9", "CF-Connecting-IP", "198.51.100.7")
	eq(t, get(p.details(id), "info", "ip"), "203.0.113.9", "the hop the trusted proxy saw (not behind Cloudflare)")
}

// A row is written at most once a minute, or at once when the version, OS or processor
// changes; free space and the address wait for the minute.
func TestDeviceInfoWriteThrottle(t *testing.T) {
	s := diNew(t, "SYNC_TRUSTED_PROXIES=127.0.0.1")
	pat := s.login("pat@x.org", "churchshow", "Sanctuary")
	id := s.deviceID(pat)
	s.seen(pat, uaMac, "1000")
	free := func() int64 { return s.count("SELECT free_bytes FROM device_info WHERE device_id = ?1", id) }
	eq(t, free(), int64(1000))
	s.seen(pat, uaMac, "2000")
	s.seen(pat, uaMac, "3000")
	eq(t, free(), int64(1000), "free space alone waits for the next minute")
	s.seen(pat, uaMac, "3500", "X-Forwarded-For", "203.0.113.9")
	eq(t, free(), int64(1000), "so does a new address")
	eq(t, get(s.details(id), "info", "ip"), "127.0.0.1")
	s.seen(pat, "ChurchShow/0.81.1 (macOS 27.2.1; arm64)", "4000")
	eq(t, free(), int64(4000), "a new version is written at once, with the free space")
	eq(t, get(s.details(id), "info", "version"), "0.81.1")
	s.exec("UPDATE device_info SET updated = updated - 61 WHERE device_id = ?1", id)
	s.seen(pat, "ChurchShow/0.81.1 (macOS 27.2.1; arm64)", "5000")
	eq(t, free(), int64(5000), "a minute later")
	eq(t, get(s.details(id), "info", "ip"), "127.0.0.1", "this request came straight from 127.0.0.1")
}

func TestDeviceSyncStatusAndLastSync(t *testing.T) {
	s := diNew(t)
	samID := s.account("sam@x.org", "Sam", false)
	pat := s.login("pat@x.org", "churchshow", "Sanctuary")
	sam := s.login("sam@x.org", "churchshow", "Youth Room")
	id := s.deviceID(pat)

	d := s.details(id)
	eq(t, get(d, "last_sync"), nil)
	eq(t, get(d, "personal_status"), M{"up_to_date": true, "changed": nil}, "nothing in the library yet")

	home := s.personal(pat)
	pushed := s.json("POST", "/v1/push", pat, M{"ops": []any{
		song("p1", "s1", home, 0, "Pat's Private Song"), song("p2", "s2", home, 0, "Another"),
	}})
	expect(t, pushed, 200, "push")
	changedAt := s.count("SELECT MAX(modified_at) FROM records WHERE space_id = ?1", home)

	// Sam shares a folder with Pat; Pat is on a team with a saved show.
	samHome := s.personal(sam)
	picture := shUpload(s.T, sam, []byte("worship background"))
	eq(t, get(s.push(sam, shFolder("f1", "worship", samHome, 0, "Worship Media", picture)), "status"), "ok")
	shared := s.json("POST", "/v1/admin/shares", s.adminPage, M{"owner_id": samID, "folder_id": "worship"})
	expect(t, shared, 200, "share")
	expect(t, s.call("PUT", "/v1/admin/shares/"+get(shared.V, "space_id").(string)+"/members/"+s.patID, s.adminPage, nil), 204, "share member")
	team := s.json("POST", "/v1/admin/teams", s.adminPage, M{"name": "Worship Team"})
	teamID := get(team.V, "id").(string)
	expect(t, s.json("PUT", "/v1/admin/teams/"+teamID+"/members/"+s.patID, s.adminPage, M{"lead": true}), 204, "team member")
	expect(t, s.json("POST", "/v1/teams/"+teamID+"/services", pat, M{"id": tsID(), "operation_id": tsID(), "body": tsBody([]any{}), "refs": []any{}}), 201, "show")

	// Pat's computer was last seen when it signed in, before all of it.
	s.exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", changedAt-10, id)
	d = s.details(id)
	eq(t, get(d, "last_sync"), M{"at": float64(changedAt), "changes": float64(2)})
	eq(t, get(d, "personal_status", "up_to_date"), false)
	eq(t, get(d, "personal_status", "changed"), float64(changedAt))
	eq(t, get(d, "shared", 0, "status", "up_to_date"), false)
	eq(t, get(d, "teams", 0, "status", "up_to_date"), false)
	if get(d, "teams", 0, "status", "changed") == nil || get(d, "shared", 0, "status", "changed") == nil {
		t.Fatalf("a change time is missing: %v", d)
	}
	if strings.Contains(string(s.call("GET", "/v1/admin/devices/"+id, s.adminPage, nil).Bytes), "Private Song") {
		t.Fatal("the details show what's in a personal library")
	}

	// Seen in the same second as the change isn't after it (Service Mode's rule).
	s.exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", changedAt, id)
	eq(t, get(s.details(id), "personal_status", "up_to_date"), false)
	// Checked in after every change: up to date everywhere.
	latest := s.count(`SELECT MAX(t) FROM (SELECT MAX(modified_at) AS t FROM records
                       UNION ALL SELECT MAX(updated_at) FROM team_service_versions)`)
	s.exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", latest+1, id)
	d = s.details(id)
	eq(t, get(d, "personal_status", "up_to_date"), true)
	eq(t, get(d, "shared", 0, "status", "up_to_date"), true)
	eq(t, get(d, "teams", 0, "status", "up_to_date"), true)

	// Another computer's changes are its own last sync, not this one's.
	office := s.login("pat@x.org", "churchshow", "Office")
	eq(t, get(s.push(office, song("p3", "s3", home, 0, "Third")), "status"), "ok")
	eq(t, get(s.details(id), "last_sync", "changes"), float64(2))
	eq(t, get(s.details(s.deviceID(office)), "last_sync", "changes"), float64(1))
	officeAt := s.count("SELECT modified_at FROM records WHERE id = 's3'")
	eq(t, get(s.details(id), "personal_status", "changed"), float64(officeAt), "the latest change is Office's")
	s.exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", officeAt-1, id)
	eq(t, get(s.details(id), "personal_status", "up_to_date"), false, "Office changed the library after Sanctuary checked in")
}

func TestDeviceInfoGoneWithTheDevice(t *testing.T) {
	s := diNew(t)
	rows := func(id string) int64 { return s.count("SELECT COUNT(*) FROM device_info WHERE device_id = ?1", id) }

	// Signing out on the computer itself.
	pat := s.login("pat@x.org", "churchshow", "Sanctuary")
	id := s.deviceID(pat)
	s.seen(pat, uaMac, "1000")
	eq(t, rows(id), int64(1))
	expect(t, s.call("POST", "/v1/logout", pat, nil), 204, "logout")
	eq(t, rows(id), int64(0), "logout")

	// The admin signing it out.
	pat = s.login("pat@x.org", "churchshow", "Sanctuary")
	id = s.deviceID(pat)
	expect(t, s.call("DELETE", "/v1/admin/devices/"+id, s.adminPage, nil), 204, "admin sign-out")
	eq(t, rows(id), int64(0), "admin sign-out")

	// A computer the Rust server signed out: gone when the database next opens.
	pat = s.login("pat@x.org", "churchshow", "Sanctuary")
	rustID := s.deviceID(pat)
	// The nightly cleanup signing out a computer not heard from in 180 days.
	old := s.login("pat@x.org", "churchshow", "Old Laptop")
	oldID := s.deviceID(old)
	keep := s.login("pat@x.org", "churchshow", "Spare")
	keepID := s.deviceID(keep)
	s.stop()
	s.exec("DELETE FROM devices WHERE id = ?1", rustID)
	s.exec("UPDATE devices SET last_seen = ?1 WHERE id = ?2", time.Now().Unix()-200*86400, oldID)
	if err := os.RemoveAll(filepath.Join(s.dir, "backups")); err != nil {
		t.Fatal(err)
	}
	eq(t, rows(rustID), int64(1))
	s.start()
	eq(t, rows(rustID), int64(0), "signed out under the Rust server")
	deadline := time.Now().Add(15 * time.Second)
	for rows(oldID) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the nightly cleanup left the device_info row of a computer it signed out")
		}
		time.Sleep(50 * time.Millisecond)
	}
	eq(t, s.count("SELECT COUNT(*) FROM devices WHERE id = ?1", oldID), int64(0))
	eq(t, rows(keepID), int64(1), "a computer still signed in keeps its row")
}
