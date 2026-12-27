package conformance

// The admin page's Service Mode routes (/v1/admin/service-mode),
// and the update feed pausing while Service Mode is on.

import (
	"strings"
	"testing"
	"time"
)

const serviceModeURL = "/v1/admin/service-mode"

// smSetup is a team with a dated show and the logins the Service Mode tests use.
type smSetup struct {
	*tsSandbox
	adminPage, ownerPage string
	admin, owner, alice  tsUser
	teamID, showID       string
}

func smNew(t *testing.T) *smSetup {
	s := &smSetup{tsSandbox: tsNew(t)}
	s.admin = s.user("Admin", true)
	s.owner = s.user("Owner", false)
	s.alice = s.user("Alice", false)
	s.adminPage = s.sandboxLogin("admin@sandbox.test", "suite-admin")
	s.ownerPage = s.sandboxLogin("owner@sandbox.test", "suite-admin")
	team := s.team(s.admin, "Worship")
	s.teamID = strings.TrimPrefix(team, "/v1/teams/")
	s.member(team, s.admin, s.owner, false)
	s.member(team, s.admin, s.alice, false)
	s.showID = tsID()
	body := tsBody([]any{})
	body["list"].(M)["time"] = "10:30"
	s.create(team, s.owner, s.showID, tsID(), body)
	return s
}

func (s *smSetup) state(query string) any {
	s.t.Helper()
	r := s.call("GET", serviceModeURL+query, s.adminPage, nil)
	expect(s.t, r, 200, "service mode state")
	return r.V
}

// show is the query naming the setup's show.
func (s *smSetup) show() string { return "?team=" + s.teamID + "&service=" + s.showID }

func (s *smSetup) start(team, service string) Res {
	s.t.Helper()
	return s.json("POST", serviceModeURL, s.adminPage, M{"team": team, "service": service})
}

func (s *smSetup) feed(app, platform string) any {
	s.t.Helper()
	r := s.call("GET", "/v1/updates/"+app+"/"+platform+"?current=0.27.0", "", nil)
	expect(s.t, r, 200, "update feed")
	return r.V
}

func TestServiceModeRefusesOtherApps(t *testing.T) {
	s := smNew(t)
	notPage := "This app can't use that address. Use the server's admin page."
	notAdmin := "Only the server's admin can do that."
	for _, method := range []string{"GET", "POST", "DELETE"} {
		var body []byte
		if method == "POST" {
			body = []byte(`{"team":"` + s.teamID + `","service":"` + s.showID + `"}`)
		}
		errorIs(t, s.call(method, serviceModeURL, "", body), 401, "Sign in first.")
		errorIs(t, s.call(method, serviceModeURL, s.admin.token, body), 403, notPage)
		errorIs(t, s.call(method, serviceModeURL, s.owner.token, body), 403, notPage)
		errorIs(t, s.call(method, serviceModeURL, s.ownerPage, body), 403, notAdmin)
	}
	eq(t, get(s.state(""), "session"), nil, "nothing the refused calls did turned it on")
}

func TestServiceModePausesUpdatesUntilEndService(t *testing.T) {
	s := smNew(t)
	eq(t, s.publish(s.adminPage, "0.28.0", []byte("Church Show 0.28.0")), 201)
	eq(t, get(s.feed("churchshow", "macos-arm64"), "available"), true)
	eq(t, get(s.feed("churchshow", "macos-arm64"), "latest", "version"), "0.28.0")

	// Off, asked about no show: no show and no computers (the page names the show it suggests).
	eq(t, s.state(""), M{"session": nil, "checked": get(s.state(""), "checked"), "show": nil, "computers": []any{}, "stale": 0.0, "stale_days": 30.0})
	v := s.state(s.show())
	eq(t, get(v, "session"), nil)
	eq(t, get(v, "show", "id"), s.showID)
	eq(t, get(v, "show", "time"), "10:30")
	expect(t, s.call("GET", serviceModeURL+"?team="+s.teamID, s.adminPage, nil), 400, "team without service")
	errorIs(t, s.call("GET", serviceModeURL+"?team="+s.teamID+"&service="+tsID(), s.adminPage, nil), 404, "That team service couldn't be found.")

	// Unknown shows and bad bodies change nothing.
	errorIs(t, s.start(s.teamID, tsID()), 404, "That team service couldn't be found.")
	otherTeam := get(s.json("POST", "/v1/admin/teams", s.adminPage, M{"name": "Youth"}).V, "id").(string)
	errorIs(t, s.start(otherTeam, s.showID), 404, "That team service couldn't be found.")
	expect(t, s.json("POST", serviceModeURL, s.adminPage, M{"team": s.teamID}), 400, "no service")
	expect(t, s.start(s.teamID, "no.such"), 400, "bad id")
	eq(t, get(s.state(""), "session"), nil)
	eq(t, get(s.feed("churchshow", "macos-arm64"), "available"), true)

	// Start answers the new state.
	r := s.start(s.teamID, s.showID)
	expect(t, r, 200, "start")
	eq(t, get(r.V, "session", "started_by"), "Admin")
	eq(t, get(r.V, "show", "id"), s.showID)
	eq(t, get(r.V, "show", "name"), "Sunday")
	eq(t, len(arr(get(r.V, "computers"))), 2, "the owner's and Alice's Church Show computers")
	eq(t, num(get(r.V, "session", "ends"))-num(get(r.V, "session", "started")), 3*3600)
	if d := time.Now().Unix() - num(get(r.V, "session", "started")); d < -5 || d > 60 {
		t.Fatalf("started isn't now: %v", r.V)
	}
	// While it's on, the Service Mode show wins over the one asked about.
	eq(t, get(s.state(""), "show", "id"), s.showID)
	other := tsID()
	s.create("/v1/teams/"+s.teamID, s.owner, other, tsID(), tsBody([]any{}))
	eq(t, get(s.state("?team="+s.teamID+"&service="+other), "show", "id"), s.showID)

	// No update for any app or platform while it's on, the way the feed answers when nothing
	// is published; and it survives a restart.
	paused := M{"available": false, "latest": nil, "paused": true}
	eq(t, s.feed("churchshow", "macos-arm64"), paused)
	eq(t, s.feed("churchshow", "windows-x64"), paused)
	eq(t, s.feed("planner", "macos-arm64"), paused)
	s.restart()
	eq(t, s.feed("churchshow", "macos-arm64"), paused)
	eq(t, get(s.state(""), "session", "started_by"), "Admin")
	// The admin page's own list of releases still shows everything.
	eq(t, len(arr(s.json("GET", "/v1/admin/releases", s.adminPage, nil).V)), 1)

	// Starting again moves it with a fresh end time.
	eq(t, get(s.start(s.teamID, other).V, "show", "id"), other)
	expect(t, s.start(s.teamID, s.showID), 200, "start again")

	// End answers the new state: off, still on the show Service Mode was on.
	r = s.call("DELETE", serviceModeURL+"?team="+s.teamID+"&service="+other, s.adminPage, nil)
	expect(t, r, 200, "end")
	eq(t, get(r.V, "session"), nil)
	eq(t, get(r.V, "show", "id"), s.showID)
	eq(t, len(arr(get(r.V, "computers"))), 2)
	eq(t, get(s.state(""), "session"), nil)
	eq(t, get(s.feed("churchshow", "macos-arm64"), "available"), true)
	eq(t, get(s.feed("churchshow", "macos-arm64"), "latest", "version"), "0.28.0")
	// Ending when it's off answers for the show asked about, or none.
	eq(t, get(s.call("DELETE", serviceModeURL+"?team="+s.teamID+"&service="+other, s.adminPage, nil).V, "show", "id"), other)
	r = s.call("DELETE", serviceModeURL, s.adminPage, nil)
	expect(t, r, 200, "end when it's off")
	eq(t, get(r.V, "show"), nil)
}

// A Service Mode nobody ended stops pausing updates 3 hours after it started. The test moves the
// stored end time into the past instead of waiting.
func TestServiceModeEndsOnItsOwn(t *testing.T) {
	s := smNew(t)
	eq(t, s.publish(s.adminPage, "0.28.0", []byte("Church Show 0.28.0")), 201)
	expect(t, s.start(s.teamID, s.showID), 200, "start")
	eq(t, get(s.feed("churchshow", "macos-arm64"), "available"), false)
	s.exec("UPDATE service_mode SET ends = ?1", time.Now().Unix()-1)
	eq(t, get(s.feed("churchshow", "macos-arm64"), "available"), true)
	eq(t, get(s.state(""), "session"), nil)
	eq(t, get(s.state(""), "show"), nil)
	eq(t, get(s.state(s.show()), "show", "id"), s.showID)
}

// Ready means online (seen in the last 3 minutes) and seen after the show's last save.
// Computers not seen in 30 days are left out and counted in stale.
func TestServiceModeReadiness(t *testing.T) {
	s := smNew(t)
	bob := s.user("Bob", false)
	carol := s.user("Carol", false) // not on the team
	dave := s.user("Dave", false)   // on the team, computer retired
	s.member("/v1/teams/"+s.teamID, s.admin, bob, false)
	s.member("/v1/teams/"+s.teamID, s.admin, dave, false)
	s.sandboxLogin("alice@sandbox.test", "suite-admin") // the admin page doesn't count
	_ = carol

	now := time.Now().Unix()
	saved := now - 100
	s.exec("UPDATE team_service_versions SET updated_at = ?1 WHERE service_id = ?2", saved, s.showID)
	seen := func(u tsUser, at int64) {
		s.exec("UPDATE devices SET last_seen = ?1 WHERE user_id = ?2 AND app = 'churchshow'", at, u.id)
	}
	seen(s.owner, now-10)    // online, after the save: ready
	seen(s.alice, now-150)   // online, before the save: not ready
	seen(bob, now-7200)      // offline: not ready
	seen(dave, now-40*86400) // not seen in 30 days: left out

	expect(t, s.start(s.teamID, s.showID), 200, "start")
	v := s.state("")
	computers := arr(get(v, "computers"))
	eq(t, len(computers), 3, "the team's Church Show computers seen in the last 30 days")
	eq(t, get(v, "stale"), 1.0)
	byName := map[string]any{}
	for _, c := range computers {
		byName[get(c, "account", "name").(string)] = c
	}
	eq(t, get(byName["Owner"], "online"), true)
	eq(t, get(byName["Owner"], "ready"), true)
	eq(t, get(byName["Alice"], "online"), true)
	eq(t, get(byName["Alice"], "ready"), false)
	eq(t, get(byName["Bob"], "online"), false)
	eq(t, get(byName["Bob"], "ready"), false)
	eq(t, get(byName["Bob"], "last_seen"), now-7200)
	eq(t, get(byName["Owner"], "account", "email"), "owner@sandbox.test")
	eq(t, get(byName["Owner"], "name"), "Sandbox")
	// Not ready first.
	eq(t, get(computers[2], "account", "name"), "Owner")

	ready := func() int {
		n := 0
		for _, c := range arr(get(s.state(""), "computers")) {
			if get(c, "ready") == true {
				n++
			}
		}
		return n
	}
	// Seen in the same second as the save doesn't count: the check-in may have come first.
	seen(s.alice, saved)
	eq(t, ready(), 1)
	seen(s.alice, saved+1)
	eq(t, ready(), 2)
	// A turned-off account's computers don't count.
	s.exec("UPDATE users SET disabled = 1 WHERE id = ?1", bob.id)
	eq(t, len(arr(get(s.state(""), "computers"))), 2)

	// A show deleted while Service Mode is on: still on, no show, no computers.
	s.exec("UPDATE service_mode SET service_id = ?1", tsID())
	v = s.state("")
	eq(t, get(v, "session", "started_by"), "Admin")
	eq(t, get(v, "show"), nil)
	eq(t, get(v, "computers"), []any{})
	r := s.call("DELETE", serviceModeURL, s.adminPage, nil)
	expect(t, r, 200, "end with the show gone")
	eq(t, get(r.V, "show"), nil)
}

// The server takes service times only as 24-hour HH:MM, which sorts as text. Times that would
// sort wrong as text ("9:00 AM" after "11:00 AM", "9:00" after "11:00") are refused, and two
// same-day shows list by time even when their names sort the other way.
func TestServiceTimesSortByClock(t *testing.T) {
	s := smNew(t)
	team := "/v1/teams/" + s.teamID
	at := func(name, clock string) M {
		body := tsBody([]any{})
		body["list"].(M)["name"] = name
		body["list"].(M)["date"] = "2026-12-13"
		body["list"].(M)["time"] = clock
		return body
	}
	for _, clock := range []string{"9:00 AM", "9:00", "1:00 PM"} {
		r := s.json("POST", team+"/services", s.owner.token, M{"id": tsID(), "operation_id": tsID(), "body": at("Early", clock), "refs": []any{}})
		errorIs(t, r, 400, "Enter a service start time in 24-hour HH:MM format.")
	}
	afternoon, late, early := tsID(), tsID(), tsID()
	s.create(team, s.owner, afternoon, tsID(), at("A afternoon", "13:00"))
	s.create(team, s.owner, late, tsID(), at("B late", "11:00"))
	s.create(team, s.owner, early, tsID(), at("C early", "09:00"))
	var order []any
	for _, show := range arr(get(s.json("GET", "/v1/admin/shows", s.adminPage, nil).V, "shows")) {
		if get(show, "date") == "2026-12-13" {
			order = append(order, get(show, "id"))
		}
	}
	eq(t, order, []any{early, late, afternoon})
}
