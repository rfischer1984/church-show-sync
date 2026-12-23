package conformance

// The admin page's Devices and Shows routes (/v1/admin/devices…, /v1/admin/shows…).

import (
	"strings"
	"testing"
)

func expect(t *testing.T, r Res, code int, what string) {
	t.Helper()
	if r.Code != code {
		t.Fatalf("%s: got %d, want %d: %s", what, r.Code, code, r.Bytes)
	}
}

func errorIs(t *testing.T, r Res, code int, text string) {
	t.Helper()
	expect(t, r, code, "error answer")
	eq(t, get(r.V, "error"), text)
}

// withoutStatus is a list of shares or teams without their sync status (device_info_test.go
// checks those).
func withoutStatus(list any) []any {
	out := []any{}
	for _, x := range arr(list) {
		m := M{}
		for k, v := range x.(M) {
			if k != "status" {
				m[k] = v
			}
		}
		out = append(out, m)
	}
	return out
}

func deviceNamed(t *testing.T, list any, name string) any {
	t.Helper()
	for _, d := range arr(get(list, "devices")) {
		if get(d, "name") == name {
			return d
		}
	}
	t.Fatalf("no device named %q in %v", name, list)
	return nil
}

func TestAdminDevicesListDetailsAndSignOut(t *testing.T) {
	s := newT(t)
	adminID := s.account("admin@x.org", "Admin", true)
	patID := s.account("pat@x.org", "Pat Lee", false)
	samID := s.account("sam@x.org", "Sam", false)
	adminPage := s.login("admin@x.org", "suite-admin", "Admin page")
	adminChurch := s.login("admin@x.org", "churchshow", "Sanctuary")
	pat := s.login("pat@x.org", "churchshow", "Broadcast")
	patPage := s.login("pat@x.org", "suite-admin", "Admin page")
	sam := s.login("sam@x.org", "churchshow", "Youth Room")

	list := "/v1/admin/devices"
	errorIs(t, s.call("GET", list, "", nil), 401, "Sign in first.")
	errorIs(t, s.call("GET", list, patPage, nil), 403, "Only the server's admin can do that.")
	errorIs(t, s.call("GET", list, adminChurch, nil), 403, "This app can't use that address. Use the server's admin page.")
	errorIs(t, s.call("GET", list, pat, nil), 403, "This app can't use that address. Use the server's admin page.")

	r := s.call("GET", list, adminPage, nil)
	expect(t, r, 200, "list")
	eq(t, len(arr(get(r.V, "devices"))), 5)
	broadcast := deviceNamed(t, r.V, "Broadcast")
	eq(t, get(broadcast, "app"), "churchshow")
	eq(t, get(broadcast, "account"), M{"id": patID, "name": "Pat Lee", "email": "pat@x.org"})
	if num(get(broadcast, "created")) == 0 || num(get(broadcast, "last_seen")) < num(get(broadcast, "created")) {
		t.Fatalf("created and last_seen aren't times: %v", broadcast)
	}
	// Sorted by account name: Admin, Pat Lee, Sam.
	eq(t, get(r.V, "devices", 0, "account", "id"), adminID)
	eq(t, get(r.V, "devices", 4, "account", "id"), samID)
	eq(t, get(deviceNamed(t, r.V, "Youth Room"), "account", "name"), "Sam")
	broadcastID := get(broadcast, "id").(string)
	adminPageID := ""
	for _, d := range arr(get(r.V, "devices")) {
		if get(d, "app") == "suite-admin" && get(d, "account", "id") == adminID {
			adminPageID = get(d, "id").(string)
		}
	}

	// What Pat's computer syncs: the personal library (never its contents), Sam's shared
	// folder, and Pat's team.
	patHome := s.personal(pat)
	eq(t, get(s.push(pat, song("p1", "secret", patHome, 0, "Pat's Private Song")), "status"), "ok")
	samHome := s.personal(sam)
	picture := shUpload(s, sam, []byte("worship background"))
	eq(t, get(s.push(sam, shFolder("s1", "worship", samHome, 0, "Worship Media", picture)), "status"), "ok")
	shared := s.json("POST", "/v1/admin/shares", adminPage, M{"owner_id": samID, "folder_id": "worship"})
	expect(t, shared, 200, "share")
	space := get(shared.V, "space_id").(string)
	expect(t, s.call("PUT", "/v1/admin/shares/"+space+"/members/"+patID, adminPage, nil), 204, "share member")
	team := s.json("POST", "/v1/admin/teams", adminPage, M{"name": "Worship Team"})
	expect(t, team, 201, "team")
	teamID := get(team.V, "id").(string)
	expect(t, s.json("PUT", "/v1/admin/teams/"+teamID+"/members/"+patID, adminPage, M{"lead": true}), 204, "team member")

	details := list + "/" + broadcastID
	errorIs(t, s.call("GET", details, adminChurch, nil), 403, "This app can't use that address. Use the server's admin page.")
	errorIs(t, s.call("GET", details, patPage, nil), 403, "Only the server's admin can do that.")
	r = s.call("GET", details, adminPage, nil)
	expect(t, r, 200, "details")
	eq(t, get(r.V, "id"), broadcastID)
	eq(t, get(r.V, "name"), "Broadcast")
	eq(t, get(r.V, "account", "email"), "pat@x.org")
	eq(t, get(r.V, "personal_library"), true)
	eq(t, withoutStatus(get(r.V, "shared")), []any{M{"owner": M{"id": samID, "name": "Sam", "email": "sam@x.org"}, "folders": []any{"Worship Media"}}})
	eq(t, withoutStatus(get(r.V, "teams")), []any{M{"id": teamID, "name": "Worship Team", "lead": true}})
	if strings.Contains(string(r.Bytes), "Private Song") || strings.Contains(string(r.Bytes), "secret") {
		t.Fatalf("the details show what's in a personal library: %s", r.Bytes)
	}
	r = s.call("GET", list+"/"+get(deviceNamed(t, s.call("GET", list, adminPage, nil).V, "Youth Room"), "id").(string), adminPage, nil)
	eq(t, get(r.V, "shared"), []any{})
	eq(t, get(r.V, "teams"), []any{})

	// The server decides what counts for the computer's app: the admin page syncs nothing, and
	// shared folders and teams are Church Show's only.
	expect(t, s.json("PUT", "/v1/admin/teams/"+teamID+"/members/"+adminID, adminPage, M{"lead": false}), 204, "admin in team")
	expect(t, s.call("PUT", "/v1/admin/shares/"+space+"/members/"+adminID, adminPage, nil), 204, "admin in share")
	s.personal(adminChurch)
	r = s.call("GET", list+"/"+adminPageID, adminPage, nil)
	expect(t, r, 200, "admin page details")
	eq(t, get(r.V, "personal_library"), false)
	eq(t, get(r.V, "shared"), []any{})
	eq(t, get(r.V, "teams"), []any{})
	sanctuary := get(deviceNamed(t, s.call("GET", list, adminPage, nil).V, "Sanctuary"), "id").(string)
	r = s.call("GET", list+"/"+sanctuary, adminPage, nil)
	eq(t, get(r.V, "personal_library"), true)
	eq(t, get(r.V, "shared", 0, "folders"), []any{"Worship Media"})
	eq(t, withoutStatus(get(r.V, "teams")), []any{M{"id": teamID, "name": "Worship Team", "lead": false}})

	unknown := list + "/" + "00000000-0000-4000-8000-000000000000"
	errorIs(t, s.call("GET", unknown, adminPage, nil), 404, "That computer isn't signed in.")
	errorIs(t, s.call("DELETE", unknown, adminPage, nil), 404, "That computer isn't signed in.")
	expect(t, s.call("DELETE", list+"/no.such", adminPage, nil), 400, "bad id")

	// Signing out: only an admin on the admin page, and the computer's token stops working.
	errorIs(t, s.call("DELETE", details, patPage, nil), 403, "Only the server's admin can do that.")
	errorIs(t, s.call("DELETE", details, adminChurch, nil), 403, "This app can't use that address. Use the server's admin page.")
	expect(t, s.call("GET", "/v1/me", pat, nil), 200, "pat before")
	expect(t, s.call("DELETE", details, adminPage, nil), 204, "sign out")
	errorIs(t, s.call("GET", "/v1/me", pat, nil), 401, "This device was signed out. Sign in again.")
	errorIs(t, s.call("DELETE", details, adminPage, nil), 404, "That computer isn't signed in.")
	r = s.call("GET", list, adminPage, nil)
	eq(t, len(arr(get(r.V, "devices"))), 4)
	expect(t, s.call("GET", "/v1/me", patPage, nil), 200, "pat's other device")

	// The admin page can sign itself out.
	expect(t, s.call("DELETE", list+"/"+adminPageID, adminPage, nil), 204, "sign out self")
	errorIs(t, s.call("GET", "/v1/me", adminPage, nil), 401, "This device was signed out. Sign in again.")
	expect(t, s.call("GET", "/v1/me", adminChurch, nil), 200, "admin's other device")
}

func TestAdminShowsListAndDetails(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	editor := s.user("Editor", false)
	adminPage := s.sandboxLogin("admin@sandbox.test", "suite-admin")
	ownerPage := s.sandboxLogin("owner@sandbox.test", "suite-admin")
	team := s.team(admin, "Worship")
	teamID := strings.TrimPrefix(team, "/v1/teams/")
	s.member(team, admin, owner, false)
	s.member(team, admin, editor, false)

	asset := []byte("Team Library asset for the Shows page")
	hash := s.put(owner, asset)
	first := tsBody([]any{tsMedia(hash, "asset")})
	first["files"].(M)[hash] = M{"name": "intro.mp4"}
	id := tsID()
	s.create(team, owner, id, tsID(), first)
	path := team + "/services/" + id
	s.send("PUT", path+"/permissions", owner, M{"user_id": editor.id, "permission": "edit"}, 204)
	changed := tsClone(first)
	tsSet(changed, "Sunday Morning", "list", "name")
	s.send("PUT", path, editor, tsWrite(tsID(), 1, changed), 200)

	nextID := tsID()
	next := tsBody([]any{})
	next["list"].(M)["date"] = "2026-12-13"
	next["list"].(M)["time"] = "10:30"
	s.create(team, owner, nextID, tsID(), next)

	list := "/v1/admin/shows"
	errorIs(t, s.call("GET", list, "", nil), 401, "Sign in first.")
	errorIs(t, s.call("GET", list, admin.token, nil), 403, "This app can't use that address. Use the server's admin page.")
	errorIs(t, s.call("GET", list, ownerPage, nil), 403, "Only the server's admin can do that.")
	errorIs(t, s.call("GET", list, owner.token, nil), 403, "This app can't use that address. Use the server's admin page.")

	r := s.call("GET", list, adminPage, nil)
	expect(t, r, 200, "list")
	eq(t, r.V, M{"shows": []any{
		M{"id": id, "name": "Sunday Morning", "date": "2026-12-06", "team_id": teamID, "team_name": "Worship",
			"owner_id": owner.id, "owner_name": "Owner", "revision": 2, "updated_at": get(r.V, "shows", 0, "updated_at"),
			"updated_by": "Editor", "versions": 2, "files": 1, "size": len(asset)},
		M{"id": nextID, "name": "Sunday", "date": "2026-12-13", "time": "10:30", "team_id": teamID, "team_name": "Worship",
			"owner_id": owner.id, "owner_name": "Owner", "revision": 1, "updated_at": get(r.V, "shows", 1, "updated_at"),
			"updated_by": "Owner", "versions": 1, "files": 0, "size": 0},
	}})
	if num(get(r.V, "shows", 0, "updated_at")) == 0 {
		t.Fatalf("updated_at isn't a time: %s", r.Bytes)
	}

	details := list + "/" + teamID + "/" + id
	errorIs(t, s.call("GET", details, admin.token, nil), 403, "This app can't use that address. Use the server's admin page.")
	errorIs(t, s.call("GET", details, ownerPage, nil), 403, "Only the server's admin can do that.")
	r = s.call("GET", details, adminPage, nil)
	expect(t, r, 200, "details")
	eq(t, get(r.V, "name"), "Sunday Morning")
	eq(t, get(r.V, "versions"), 2)
	history := arr(get(r.V, "history"))
	eq(t, len(history), 2)
	eq(t, get(history[0], "revision"), 2)
	eq(t, get(history[0], "updated_by"), "Editor")
	eq(t, get(history[1], "revision"), 1)
	eq(t, get(history[1], "updated_by"), "Owner")
	eq(t, get(r.V, "attachments"), []any{M{"name": "intro.mp4", "size": len(asset)}})
	activity := s.send("GET", path+"/activity", owner, nil, 200)
	if len(arr(get(activity, "events"))) < 2 {
		t.Fatalf("too little activity to compare: %v", activity)
	}
	eq(t, get(r.V, "activity"), get(activity, "events"))
	r = s.call("GET", list+"/"+teamID+"/"+nextID, adminPage, nil)
	eq(t, get(r.V, "attachments"), []any{})
	eq(t, len(arr(get(r.V, "history"))), 1)

	// Reading doesn't change the show.
	eq(t, get(s.send("GET", path, owner, nil, 200), "revision"), 2)

	otherTeam := get(s.json("POST", "/v1/admin/teams", adminPage, M{"name": "Youth"}).V, "id").(string)
	errorIs(t, s.call("GET", list+"/"+otherTeam+"/"+id, adminPage, nil), 404, "That team service couldn't be found.")
	errorIs(t, s.call("GET", list+"/"+teamID+"/"+tsID(), adminPage, nil), 404, "That team service couldn't be found.")
	expect(t, s.call("GET", list+"/"+teamID+"/no.such", adminPage, nil), 400, "bad id")
}

// A saved list with no date (the server refuses one on save, so this test writes it straight
// into the database) gets "" in /v1/admin/team-services and no date on the Shows page, where
// the Rust server answers 500.
func TestAdminServiceListsWithoutDate(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	adminPage := s.sandboxLogin("admin@sandbox.test", "suite-admin")
	team := s.team(admin, "Worship")
	teamID := strings.TrimPrefix(team, "/v1/teams/")
	s.member(team, admin, owner, false)
	dated, undated := tsID(), tsID()
	s.create(team, owner, dated, tsID(), tsBody([]any{}))
	s.create(team, owner, undated, tsID(), tsBody([]any{}))
	s.exec("UPDATE team_service_versions SET body = json_remove(body, '$.list.date') WHERE service_id = ?1", undated)

	r := s.call("GET", "/v1/admin/team-services", adminPage, nil)
	expect(t, r, 200, "team services")
	services := arr(get(r.V, "services"))
	eq(t, len(services), 2)
	// Sorted by team, name, then date: no date comes first.
	eq(t, get(services[0], "id"), undated)
	eq(t, get(services[0], "date"), "")
	eq(t, get(services[1], "id"), dated)
	eq(t, get(services[1], "date"), "2026-12-06")
	eq(t, get(services[0], "team_id"), teamID)

	r = s.call("GET", "/v1/admin/shows", adminPage, nil)
	expect(t, r, 200, "shows")
	eq(t, get(r.V, "shows", 0, "id"), undated)
	if _, has := get(r.V, "shows", 0).(M)["date"]; has {
		t.Fatalf("a show with no date has one: %s", r.Bytes)
	}
	r = s.call("GET", "/v1/admin/shows/"+teamID+"/"+undated, adminPage, nil)
	expect(t, r, 200, "show details")
	eq(t, get(r.V, "name"), "Sunday")
}
