package conformance

// The admin page's Sync Activity route (/v1/admin/activity). Times are
// set in sync.sqlite where a test needs them fixed, so a minute boundary can't split a group.

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

const activityURL = "/v1/admin/activity"

// actSetup: Pat Lee with two Church Show computers, Sam with one, and the admin page.
type actSetup struct {
	*T
	t                         *testing.T
	adminID, patID, samID     string
	adminPage, pat, broadcast string
	sam                       string
}

func actNew(t *testing.T) *actSetup {
	s := &actSetup{T: newT(t), t: t}
	s.adminID = s.account("admin@x.org", "Admin", true)
	s.patID = s.account("pat@x.org", "Pat Lee", false)
	s.samID = s.account("sam@x.org", "Sam", false)
	s.adminPage = s.login("admin@x.org", "suite-admin", "Admin page")
	s.pat = s.login("pat@x.org", "churchshow", "Sanctuary")
	s.broadcast = s.login("pat@x.org", "churchshow", "Broadcast")
	s.sam = s.login("sam@x.org", "churchshow", "Youth Room")
	return s
}

// activity is the page for these query parameters.
func (s *actSetup) activity(query url.Values) any {
	s.t.Helper()
	r := s.call("GET", activityURL+"?"+query.Encode(), s.adminPage, nil)
	expect(s.t, r, 200, "activity "+query.Encode())
	return r.V
}

func (s *actSetup) events(query url.Values) []any {
	s.t.Helper()
	return arr(get(s.activity(query), "events"))
}

func q(pairs ...string) url.Values {
	v := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		v.Set(pairs[i], pairs[i+1])
	}
	return v
}

// minute is a whole minute an hour ago, so changes put in it group together.
func minute() int64 { return (time.Now().Unix()/60 - 60) * 60 }

func (s *actSetup) deviceID(token string) string {
	s.t.Helper()
	return get(s.json("GET", "/v1/me", token, nil).V, "device_id").(string)
}

func texts(events []any) []string {
	out := []string{}
	for _, e := range events {
		out = append(out, get(e, "text").(string))
	}
	return out
}

func TestActivityRefusesOtherApps(t *testing.T) {
	s := actNew(t)
	patPage := s.login("pat@x.org", "suite-admin", "Admin page")
	adminChurch := s.login("admin@x.org", "churchshow", "Office")
	errorIs(t, s.call("GET", activityURL, "", nil), 401, "Sign in first.")
	errorIs(t, s.call("GET", activityURL, patPage, nil), 403, "Only the server's admin can do that.")
	errorIs(t, s.call("GET", activityURL, adminChurch, nil), 403, "This app can't use that address. Use the server's admin page.")
	errorIs(t, s.call("GET", activityURL, s.pat, nil), 403, "This app can't use that address. Use the server's admin page.")
	expect(t, s.call("GET", activityURL+"?kind=downloading", s.adminPage, nil), 400, "unknown kind")
	expect(t, s.call("GET", activityURL+"?limit=0", s.adminPage, nil), 400, "limit 0")
	expect(t, s.call("GET", activityURL+"?since=yesterday", s.adminPage, nil), 400, "since isn't a number")
	expect(t, s.call("GET", activityURL+"?device=no.such", s.adminPage, nil), 400, "bad device id")
}

func TestActivityGroupsPersonalLibraryChangesWithoutNames(t *testing.T) {
	s := actNew(t)
	home := s.personal(s.pat)
	for i, title := range []string{"Secret Song One", "Secret Song Two", "Secret Song Three"} {
		eq(t, get(s.push(s.pat, song(fmt.Sprint("o", i), fmt.Sprint("s", i), home, 0, title)), "status"), "ok")
	}
	eq(t, get(s.push(s.pat, M{"op_id": "p1", "id": "p1", "space": home, "kind": "presentation", "base_rev": 0,
		"name": "Secret Sermon", "body": M{"slides": []any{"Secret slide text"}}}), "status"), "ok")
	eq(t, get(s.push(s.pat, M{"op_id": "d1", "id": "s2", "space": home, "kind": "song", "base_rev": 1, "deleted": true}), "status"), "ok")
	eq(t, get(s.push(s.broadcast, song("b1", "s9", home, 0, "Secret Broadcast Song")), "status"), "ok")
	eq(t, get(s.push(s.sam, song("y1", "y1", s.personal(s.sam), 0, "Secret Youth Song")), "status"), "ok")
	m := minute()
	s.exec("UPDATE records SET modified_at = ?1 + 10 WHERE modified_device = 'Sanctuary'", m)
	s.exec("UPDATE records SET modified_at = ?1 + 50 WHERE id = 'p1'", m)
	s.exec("UPDATE records SET modified_at = ?1 - 30 WHERE modified_device = 'Broadcast'", m)
	s.exec("UPDATE records SET modified_at = ?1 - 600 WHERE modified_device = 'Youth Room'", m)

	r := s.call("GET", activityURL+"?kind=library", s.adminPage, nil)
	expect(t, r, 200, "library")
	for _, secret := range []string{"Secret", "slide", "s0", "\"p1\""} {
		if strings.Contains(string(r.Bytes), secret) {
			t.Fatalf("the activity shows %q from a personal library: %s", secret, r.Bytes)
		}
	}
	events := arr(get(r.V, "events"))
	eq(t, len(events), 3, string(r.Bytes))
	sanctuary := s.deviceID(s.pat)
	eq(t, events[0], M{"at": m + 50, "kind": "library",
		"device":  M{"id": sanctuary, "name": "Sanctuary"},
		"account": M{"id": s.patID, "name": "Pat Lee"},
		"text":    "Sanctuary synced 4 changes to Pat Lee's library: 3 songs, 1 presentation (1 removed)",
		"link":    "#devices/" + sanctuary})
	eq(t, get(events[1], "text"), "Broadcast synced 1 change to Pat Lee's library: 1 song")
	eq(t, get(events[1], "device", "id"), s.deviceID(s.broadcast))
	eq(t, get(events[2], "text"), "Youth Room synced 1 change to Sam's library: 1 song")
	eq(t, get(events[2], "at"), m-600)

	// A computer signed out since keeps its name, without an id or a link.
	expect(t, s.call("DELETE", "/v1/admin/devices/"+s.deviceID(s.broadcast), s.adminPage, nil), 204, "sign out Broadcast")
	events = s.events(q("kind", "library"))
	eq(t, get(events[1], "device"), M{"name": "Broadcast"})
	eq(t, get(events[1], "link"), nil)
}

func TestActivityNamesSharedFoldersNotTheirItems(t *testing.T) {
	s := actNew(t)
	home := s.personal(s.pat)
	pic := shUpload(s.T, s.pat, []byte("a picture"))
	folder := func(op, id, name string, base int64) M {
		return M{"op_id": op, "id": id, "space": home, "kind": "mediafolder", "base_rev": base, "name": name,
			"body": M{"name": name, "items": []any{pic}, "files": M{pic: "secret-picture.jpg"}}, "refs": []any{pic}}
	}
	eq(t, get(s.push(s.pat, folder("f1", "worship", "Worship Media", 0)), "status"), "ok")
	eq(t, get(s.push(s.pat, folder("f2", "kids", "Kids", 0)), "status"), "ok")
	r := s.json("POST", "/v1/admin/shares", s.adminPage, M{"owner_id": s.patID, "folder_id": "worship"})
	expect(t, r, 200, "share")
	space := get(r.V, "space_id").(string)
	m := minute()
	s.exec("UPDATE records SET modified_at = ?1 + 5", m)

	r = s.call("GET", activityURL+"?kind=library", s.adminPage, nil)
	expect(t, r, 200, "library")
	if strings.Contains(string(r.Bytes), "secret-picture") || strings.Contains(string(r.Bytes), pic) {
		t.Fatalf("the activity shows what's in a folder: %s", r.Bytes)
	}
	got := texts(arr(get(r.V, "events")))
	slices.Sort(got) // the same minute: either order
	eq(t, got, []string{
		"Sanctuary synced 1 change to the shared folder Worship Media",
		"Sanctuary synced 2 changes to Pat Lee's library: 2 media folders",
	})

	// Stopping the share is the admin's own event, with the folder's name as it was, and the
	// copy's removal (written as from the computer "SuiteSpot") isn't a library line of its own.
	expect(t, s.call("DELETE", "/v1/admin/shares/"+space+"/folders/worship", s.adminPage, nil), 204, "unshare")
	events := s.events(q("kind", "library"))
	eq(t, get(events[0], "text"), "Admin stopped sharing the folder Worship Media", fmt.Sprint(texts(events)))
	eq(t, get(events[0], "device"), nil)
	eq(t, get(events[0], "account", "id"), s.adminID)
	// The share's copy keeps only its newest change, the removal, so Sanctuary's line for it is gone too.
	eq(t, len(events), 2, fmt.Sprint(texts(events)))
	for _, e := range events {
		if strings.HasPrefix(get(e, "text").(string), "SuiteSpot") {
			t.Fatalf("the unshare's own change is listed: %v", texts(events))
		}
	}
	var stored int64
	if err := s.db().QueryRow("SELECT COUNT(*) FROM activity_events WHERE kind = 'folders-unshared' AND json_extract(detail, '$.space') = ?1", space).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	eq(t, stored, int64(1))
	if !slices.Contains(texts(s.events(q())), "Admin stopped sharing the folder Worship Media") {
		t.Fatal("the unshare isn't in the full list")
	}
}

func TestActivityShowsTeamSavesRestoresAndComments(t *testing.T) {
	s := actNew(t)
	ts := &tsSandbox{s.T, t}
	admin := tsUser{s.adminID, s.login("admin@x.org", "churchshow", "Office")}
	pat := tsUser{s.patID, s.pat}
	team := ts.team(admin, "Worship")
	ts.member(team, admin, pat, false)
	id := tsID()
	section := M{"name": "Worship", "src": "section:Worship", "sid": "sec",
		"lanes": []any{M{"screen": "lobby", "items": []any{tsItem("lane-item", "Countdown")}}}}
	ts.create(team, pat, id, tsID(), tsBody([]any{section}))
	path := team + "/services/" + id
	ts.send("PUT", path, pat, tsWrite(tsID(), 1, tsBody([]any{section})), 200)
	ts.send("POST", path+"/versions/1/restore", pat, M{"operation_id": tsID()}, 200)
	ts.send("POST", path+"/comments", pat, M{"id": tsID(), "item_id": "lane-item", "section_id": "sec", "text": "Secret comment text"}, 201)
	m := minute()
	s.exec("UPDATE team_service_versions SET updated_at = ?1 + revision", m)
	s.exec("UPDATE team_service_events SET created_at = ?1 + 1 WHERE action = 'Created the service'", m)
	s.exec("UPDATE team_service_events SET created_at = ?1 + 3 WHERE action LIKE 'Restored version %'", m)
	s.exec("UPDATE team_service_comments SET created_at = ?1 + 4", m)

	teamID := strings.TrimPrefix(team, "/v1/teams/")
	r := s.call("GET", activityURL+"?since="+fmt.Sprint(m)+"&until="+fmt.Sprint(m+59), s.adminPage, nil)
	expect(t, r, 200, "team activity")
	if strings.Contains(string(r.Bytes), "Secret comment") {
		t.Fatalf("the activity shows a comment's text: %s", r.Bytes)
	}
	events := arr(get(r.V, "events"))
	eq(t, texts(events), []string{
		"Sunday (Worship): Pat Lee commented",
		"Sunday (Worship): Pat Lee restored version 1",
		"Sunday (Worship): Pat Lee saved version 2",
		"Sunday (Worship): Pat Lee created the service",
	})
	eq(t, get(events[0], "kind"), "comment")
	eq(t, get(events[0], "account"), M{"id": s.patID, "name": "Pat Lee"})
	eq(t, get(events[1], "kind"), "restore")
	eq(t, get(events[1], "link"), "#shows/"+teamID+"/"+id)
	eq(t, get(events[2], "kind"), "save")
	eq(t, get(events[2], "account"), M{"name": "Pat Lee"})
	eq(t, get(events[3], "kind"), "save")
	eq(t, texts(s.events(q("kind", "restore"))), []string{"Sunday (Worship): Pat Lee restored version 1"})
	eq(t, len(s.events(q("kind", "save", "since", fmt.Sprint(m), "until", fmt.Sprint(m+59)))), 2)
}

func TestActivityShowsSignInsReleasesAndAdminActions(t *testing.T) {
	s := actNew(t)
	m := minute()
	s.exec("UPDATE devices SET created = ?1", m-3600)
	youth := s.deviceID(s.sam)
	s.exec("UPDATE devices SET created = ?1 WHERE id = ?2", m, youth)
	events := s.events(q("kind", "signin"))
	eq(t, len(events), 4)
	eq(t, events[0], M{"at": m, "kind": "signin", "device": M{"id": youth, "name": "Youth Room"},
		"account": M{"id": s.samID, "name": "Sam"}, "text": "Youth Room signed in to Church Show as Sam", "link": "#devices/" + youth})
	if !slices.Contains(texts(events), "Admin page signed in to the admin page as Admin") {
		t.Fatalf("no admin page sign-in: %v", texts(events))
	}

	eq(t, s.publish(s.adminPage, "0.28.0", []byte("a build")), 201)
	events = s.events(q("kind", "release"))
	eq(t, texts(events), []string{"Church Show 0.28.0 for Mac (Apple silicon) was published"})
	eq(t, get(events[0], "link"), "#updates")

	expect(t, s.call("DELETE", "/v1/admin/devices/"+youth, s.adminPage, nil), 204, "sign out Youth Room")
	events = s.events(q("kind", "signout"))
	eq(t, len(events), 1)
	eq(t, get(events[0], "text"), "Admin signed out Youth Room (Church Show, Sam)")
	eq(t, get(events[0], "device"), M{"id": youth, "name": "Youth Room"})
	eq(t, get(events[0], "account"), M{"id": s.adminID, "name": "Admin"})
	// The device filter still finds a computer signed out since, by its stored id.
	eq(t, texts(s.events(q("device", youth))), []string{"Admin signed out Youth Room (Church Show, Sam)"})
}

func TestActivityRecordsServiceModeStartAndEnd(t *testing.T) {
	sm := smNew(t)
	expect(t, sm.start(sm.teamID, sm.showID), 200, "start")
	expect(t, sm.call("DELETE", serviceModeURL, sm.adminPage, nil), 200, "end")
	r := sm.call("GET", activityURL+"?kind=service-mode", sm.adminPage, nil)
	expect(t, r, 200, "service mode activity")
	events := arr(get(r.V, "events"))
	eq(t, len(events), 2, string(r.Bytes))
	sorted := texts(events)
	if sorted[0] != "Admin ended Service Mode for Sunday (Worship). Automatic updates are back on." {
		sorted[0], sorted[1] = sorted[1], sorted[0] // same second: either order
	}
	eq(t, sorted, []string{
		"Admin ended Service Mode for Sunday (Worship). Automatic updates are back on.",
		"Admin started Service Mode for Sunday (Worship). Automatic updates are paused.",
	})
	eq(t, get(events[0], "link"), "#shows/"+sm.teamID+"/"+sm.showID)
	eq(t, get(events[0], "account", "id"), sm.admin.id)

	// One that runs out shows when it did, and is kept when Service Mode starts again.
	expect(t, sm.start(sm.teamID, sm.showID), 200, "start again")
	ended := time.Now().Unix() - 60
	sm.exec("UPDATE service_mode SET started = ?1, ends = ?2", ended-3*3600, ended)
	ranOut := func() []any {
		var found []any
		for _, e := range arr(get(sm.call("GET", activityURL+"?kind=service-mode", sm.adminPage, nil).V, "events")) {
			if strings.Contains(get(e, "text").(string), "on its own") {
				found = append(found, e)
			}
		}
		return found
	}
	want := M{"at": ended, "kind": "service-mode",
		"text": "Service Mode for Sunday (Worship) ended on its own after 3 hours. Automatic updates are back on.",
		"link": "#shows/" + sm.teamID + "/" + sm.showID}
	eq(t, ranOut(), []any{want})
	expect(t, sm.start(sm.teamID, sm.showID), 200, "start after it ran out")
	eq(t, ranOut(), []any{want}, "the run-out end is recorded, once")
	eq(t, len(arr(get(sm.call("GET", activityURL+"?kind=service-mode", sm.adminPage, nil).V, "events"))), 5)
}

func TestActivityFiltersPagesAndSearches(t *testing.T) {
	s := actNew(t)
	home := s.personal(s.pat)
	samHome := s.personal(s.sam)
	m := minute()
	// Ten library groups a minute apart: Sanctuary on even minutes, Youth Room on odd ones.
	for i := range 10 {
		token, space, device := s.pat, home, "Sanctuary"
		if i%2 == 1 {
			token, space, device = s.sam, samHome, "Youth Room"
		}
		id := fmt.Sprint("item", i)
		eq(t, get(s.push(token, song(id, id, space, 0, "Amazing Grace")), "status"), "ok")
		s.exec("UPDATE records SET modified_at = ?1 WHERE id = ?2 AND modified_device = ?3", m-int64(i)*60, id, device)
	}
	s.exec("UPDATE devices SET created = ?1", m-86400)
	kind := q("kind", "library")

	all := s.events(kind)
	eq(t, len(all), 10)
	for i, e := range all {
		eq(t, get(e, "at"), m-int64(i)*60, "newest first")
	}

	// limit and before page through without gaps or repeats.
	var paged []any
	query := q("kind", "library", "limit", "3")
	for range 10 {
		v := s.activity(query)
		page := arr(get(v, "events"))
		paged = append(paged, page...)
		next := get(v, "next_before")
		if next == nil {
			break
		}
		if len(page) != 3 {
			t.Fatalf("a page that isn't the last has %d events", len(page))
		}
		query.Set("before", fmt.Sprint(num(next)))
	}
	eq(t, paged, all)

	// Device.
	youth := s.deviceID(s.sam)
	byDevice := s.events(q("kind", "library", "device", youth))
	eq(t, len(byDevice), 5)
	for _, e := range byDevice {
		eq(t, get(e, "device", "id"), youth)
	}
	eq(t, len(s.events(q("device", youth))), 6, "Youth Room's changes and its sign-in")
	eq(t, len(s.events(q("device", "00000000-0000-4000-8000-000000000000"))), 0)

	// since and until, inclusive.
	ranged := s.events(q("kind", "library", "since", fmt.Sprint(m-180), "until", fmt.Sprint(m-60)))
	eq(t, len(ranged), 3)
	eq(t, get(ranged[0], "at"), m-60)
	eq(t, get(ranged[2], "at"), m-180)
	eq(t, len(s.events(q("since", fmt.Sprint(m+1)))), 0)

	// Kind: only that kind.
	for _, e := range s.events(q("kind", "signin")) {
		eq(t, get(e, "kind"), "signin")
	}

	// q searches the sentence, the computer and the account, any case.
	eq(t, len(s.events(q("q", "youth room", "kind", "library"))), 5)
	eq(t, len(s.events(q("q", "PAT LEE's library"))), 5)
	eq(t, len(s.events(q("q", "signed in to church show"))), 3)
	eq(t, len(s.events(q("q", "Amazing"))), 0, "item names aren't searchable: they aren't shown")
	searched := s.activity(q("q", "Sanctuary", "kind", "library", "limit", "2"))
	eq(t, len(arr(get(searched, "events"))), 2)
	rest := s.events(q("q", "Sanctuary", "kind", "library", "before", fmt.Sprint(num(get(searched, "next_before")))))
	eq(t, len(rest), 3)
}

// A page never ends inside a second: when the limit falls among events with the same time, the
// page stops before them (or, when they'd fill the page, takes them all), and next_before
// (at < next_before) brings them next.
func TestActivityPageEdgeKeepsASecondWhole(t *testing.T) {
	s := actNew(t)
	m := minute()
	office := s.login("pat@x.org", "churchshow", "Office")
	s.exec("UPDATE devices SET created = ?1", m)
	s.exec("UPDATE devices SET created = ?1 WHERE id = ?2", m+10, s.deviceID(office))
	page := s.activity(q("kind", "signin", "limit", "3"))
	first := arr(get(page, "events"))
	eq(t, len(first), 1, "the four computers that signed in at m don't fit with the newest one")
	eq(t, get(first[0], "at"), m+10)
	eq(t, num(get(page, "next_before")), m+10)
	page = s.activity(q("kind", "signin", "limit", "3", "before", fmt.Sprint(m+10)))
	second := arr(get(page, "events"))
	eq(t, len(second), 4, "a second bigger than the limit comes whole")
	for _, e := range second {
		eq(t, get(e, "at"), m)
	}
	eq(t, num(get(page, "next_before")), m)
	eq(t, len(s.events(q("kind", "signin", "before", fmt.Sprint(m)))), 0)
}
