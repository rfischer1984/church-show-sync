package conformance

// Signals: GET /v1/wait holds a computer's request until there's a change or a release for it.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// listener is a signed-in computer that asks for signals.
type listener struct {
	s      *T
	name   string
	token  string
	marker string
}

// listen is a computer that has already heard about everything so far.
func (s *T) listen(name, token string) *listener {
	s.t.Helper()
	l := &listener{s: s, name: name, token: token}
	r := l.wait(1)
	eq(s.t, r.Code, 200, name)
	eq(s.t, kinds(r.V), "library teams releases", name+": a first request is told to check everything")
	l.marker = get(r.V, "marker").(string)
	return l
}

// hold sends a request held up to seconds and gives its answer when it comes. The answer has
// code 0 when the request itself failed.
func (l *listener) hold(seconds int) <-chan Res {
	q := url.Values{"seconds": {strconv.Itoa(seconds)}}
	if l.marker != "" {
		q.Set("since", l.marker)
	}
	req, _ := http.NewRequest("GET", l.s.url("/v1/wait?"+q.Encode()), nil)
	req.Header.Set("authorization", "Bearer "+l.token)
	out := make(chan Res, 1)
	go func() { out <- sendWith(l.s.httpClient(), req) }()
	return out
}

func (l *listener) wait(seconds int) Res { return <-l.hold(seconds) }

// kinds names what an answer says may be new, or "" for nothing.
func kinds(v any) string {
	var on []string
	for _, k := range []string{"library", "teams", "releases"} {
		if get(v, k).(bool) {
			on = append(on, k)
		}
	}
	return strings.Join(on, " ")
}

// signals does something, then checks what each computer is told: a kind, or "" for nothing.
// Computers told something are told at once, so only a quiet answer takes its second.
func (s *T) signals(what string, do func(), want map[*listener]string) {
	s.t.Helper()
	do()
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[*listener]Res{}
	for l := range want {
		wg.Go(func() {
			r := l.wait(1)
			mu.Lock()
			defer mu.Unlock()
			got[l] = r
		})
	}
	wg.Wait()
	for l, kind := range want {
		eq(s.t, got[l].Code, 200, what+": "+l.name)
		eq(s.t, kinds(got[l].V), kind, what+": "+l.name)
		l.marker = get(got[l].V, "marker").(string)
	}
}

// answered is a held request's answer, which must come within 3 seconds.
func answered(t *testing.T, held <-chan Res, what string) Res {
	t.Helper()
	select {
	case r := <-held:
		return r
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: no answer in 3 seconds", what)
		return Res{}
	}
}

// stillHeld checks that a request is really being held.
func stillHeld(t *testing.T, held <-chan Res, what string) {
	t.Helper()
	select {
	case r := <-held:
		t.Fatalf("%s: answered early: %d %s", what, r.Code, r.Bytes)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestAnEditIsSignalledToThePersonsOtherComputers(t *testing.T) {
	t.Parallel()
	s := newT(t)
	s.user("a@x.org")
	s.user("b@x.org")
	home := s.login("a@x.org", "churchshow", "Home")
	booth := s.listen("booth", s.login("a@x.org", "churchshow", "Booth"))
	stranger := s.listen("stranger", s.login("b@x.org", "churchshow", "Mac"))
	other := s.listen("another app", s.login("a@x.org", "planner", "Mac"))
	sender := s.listen("sender", home)
	space := s.personal(home)

	held := booth.hold(20)
	stillHeld(t, held, "before the edit")
	eq(t, get(s.push(home, song("o1", "s1", space, 0, "Amazing Grace")), "status"), "ok")
	r := answered(t, held, "booth")
	eq(t, r.Code, 200)
	eq(t, kinds(r.V), "library")
	eq(t, len(r.V.(M)), 4, "a signal says nothing else")
	booth.marker = get(r.V, "marker").(string)

	s.signals("the same edit", func() {}, map[*listener]string{booth: "", sender: "", stranger: "", other: ""})
	// The booth isn't asking when this one is made, and hears about it when it does.
	s.signals("an edit missed while away", func() {
		eq(t, get(s.push(home, song("o2", "s1", space, 1, "Amazing Grace (new)")), "status"), "ok")
	}, map[*listener]string{booth: "library", sender: "", stranger: "", other: ""})
	s.signals("an edit from each computer", func() {
		s.push(home, song("o3", "s2", space, 0, "How Great"))
		s.push(booth.token, song("o4", "s3", space, 0, "Be Thou"))
	}, map[*listener]string{booth: "library", sender: "library"})
	s.signals("changes that weren't applied", func() {
		eq(t, get(s.push(home, song("o3", "s2", space, 0, "How Great")), "status"), "ok", "sent again")
		eq(t, get(s.push(home, song("o5", "s2", space, 0, "Old")), "status"), "conflict")
		eq(t, get(s.push(stranger.token, song("o6", "s9", space, 0, "Not mine")), "status"), "denied")
	}, map[*listener]string{booth: "", sender: "", stranger: ""})
}

func TestAHeldRequestEndsQuietlyAndIsOnePerComputer(t *testing.T) {
	t.Parallel()
	s := newT(t)
	s.user("a@x.org")
	eq(t, s.call("GET", "/v1/wait", "", nil).Code, 401)
	eq(t, s.call("GET", "/v1/wait", "wrong", nil).Code, 401)
	home := s.login("a@x.org", "churchshow", "Home")
	booth := s.listen("booth", s.login("a@x.org", "churchshow", "Booth"))
	ask := func(query string) Res { return s.call("GET", "/v1/wait?since="+booth.marker+query, booth.token, nil) }

	start := time.Now()
	r := ask("&seconds=0")
	eq(t, kinds(r.V), "")
	if d := time.Since(start); d < 900*time.Millisecond || d > 4*time.Second {
		t.Fatalf("less than a second is held for one second, not %v", d)
	}
	eq(t, ask("&seconds=soon").Code, 400)
	long := booth.hold(3000)
	stillHeld(t, long, "a request for longer than the longest")

	// A second request answers the first, with a marker that misses nothing.
	second := booth.hold(20)
	r = answered(t, long, "the replaced request")
	eq(t, r.Code, 200)
	eq(t, kinds(r.V), "")
	stillHeld(t, second, "the request that replaced it")
	s.push(home, song("o1", "s1", s.personal(home), 0, "Amazing Grace"))
	eq(t, kinds(answered(t, second, "the second request").V), "library")
	booth.marker = get(r.V, "marker").(string)
	eq(t, kinds(booth.wait(1).V), "library")

	// A marker from before a restart, or one that was never given, means check everything.
	s.restart()
	eq(t, kinds(answered(t, booth.hold(20), "after a restart").V), "library teams releases")
	booth.marker = "nonsense"
	eq(t, kinds(answered(t, booth.hold(20), "an unknown marker").V), "library teams releases")
}

func TestSharingAFolderIsSignalledToThePeopleItReaches(t *testing.T) {
	t.Parallel()
	s := newT(t)
	s.account("admin@x.org", "Admin", true)
	patID := s.account("pat@x.org", "Pat", false)
	samID := s.account("sam@x.org", "Sam", false)
	kimID := s.account("kim@x.org", "Kim", false)
	admin := shLogin(s, "admin@x.org", "suite-admin")
	home := shLogin(s, "pat@x.org", "churchshow")
	pat := s.listen("the owner", shLogin(s, "pat@x.org", "churchshow"))
	sam := s.listen("Sam", shLogin(s, "sam@x.org", "churchshow"))
	kim := s.listen("Kim", shLogin(s, "kim@x.org", "churchshow"))
	space := s.personal(home)
	picture := shUpload(s, home, []byte("picture"))
	folder := func(op, id string, base int64, name string) {
		t.Helper()
		eq(t, get(s.push(home, shFolder(op, id, space, base, name, picture)), "status"), "ok")
	}
	ok := func(r Res) Res {
		t.Helper()
		if r.Code >= 300 {
			t.Fatalf("%d %s", r.Code, r.Bytes)
		}
		return r
	}
	folder("o1", "easter", 0, "Easter")

	var share string
	pat = s.listen("the owner", pat.token)
	s.signals("sharing a folder", func() {
		r := ok(s.json("POST", "/v1/admin/shares", admin, M{"owner_id": patID, "folder_id": "easter"}))
		share = "/v1/admin/shares/" + get(r.V, "space_id").(string)
	}, map[*listener]string{pat: "library", sam: "", kim: ""})
	s.signals("adding Sam", func() { ok(s.call("PUT", share+"/members/"+samID, admin, nil)) },
		map[*listener]string{pat: "library", sam: "library", kim: ""})
	s.signals("a change to the shared folder", func() { folder("o2", "easter", 1, "Easter Sunday") },
		map[*listener]string{pat: "library", sam: "library", kim: ""})
	s.signals("a change to a folder that isn't shared", func() { folder("o3", "private", 0, "Private") },
		map[*listener]string{pat: "library", sam: "", kim: ""})
	s.signals("renaming the owner", func() { ok(s.json("PATCH", "/v1/admin/accounts/"+patID, admin, M{"name": "Pat Lee"})) },
		map[*listener]string{pat: "library", sam: "library", kim: ""})
	s.signals("removing Sam", func() { ok(s.call("DELETE", share+"/members/"+samID, admin, nil)) },
		map[*listener]string{pat: "library", sam: "library", kim: ""})
	s.signals("a change after Sam was removed", func() { folder("o4", "easter", 2, "Easter Monday") },
		map[*listener]string{pat: "library", sam: "", kim: ""})
	ok(s.call("PUT", share+"/members/"+kimID, admin, nil))
	s.signals("no longer sharing it", func() { ok(s.call("DELETE", share+"/folders/easter", admin, nil)) },
		map[*listener]string{pat: "library", sam: "", kim: "library"})
	s.signals("refused sharing changes", func() {
		eq(t, s.call("DELETE", share+"/folders/easter", admin, nil).Code >= 400, true)
		eq(t, s.call("PUT", share+"/members/"+patID, admin, nil).Code >= 400, true)
	}, map[*listener]string{pat: "", sam: "", kim: ""})
}

func TestTeamChangesAreSignalledToTheTeam(t *testing.T) {
	t.Parallel()
	s := tsNew(t)
	admin, owner, member, outsider := s.user("Admin", true), s.user("Owner", false), s.user("Member", false), s.user("Outsider", false)
	team, youth := s.team(admin, "Worship"), s.team(admin, "Youth")
	s.member(team, admin, owner, true)
	s.member(youth, admin, owner, true)
	own := s.listen("the computer making the change", owner.token)
	home := s.listen("the owner's other computer", s.sandboxLogin("owner@sandbox.test", "churchshow"))
	mem := s.listen("the member", member.token)
	out := s.listen("someone outside the team", outsider.token)
	wholeTeam := map[*listener]string{own: "", home: "teams", mem: "teams", out: ""}

	s.signals("adding the member", func() { s.member(team, owner, member, false) }, wholeTeam)
	id := tsID()
	path := team + "/services/" + id
	s.signals("a new service", func() { s.create(team, owner, id, tsID(), tsBody([]any{})) }, wholeTeam)
	s.signals("a saved service", func() {
		s.send("PUT", path, owner, M{"base_revision": 1, "operation_id": tsID(), "body": tsBody([]any{tsItem("i1", "Welcome")}), "refs": []any{}}, 200)
	}, wholeTeam)
	s.signals("a permission", func() {
		s.send("PUT", path+"/permissions", owner, M{"user_id": member.id, "permission": "comment"}, 204)
	}, wholeTeam)
	s.signals("a restored version", func() { s.send("POST", path+"/versions/1/restore", owner, M{"operation_id": tsID()}, 200) }, wholeTeam)

	comment := tsID()
	s.signals("a comment", func() {
		s.send("POST", path+"/comments", owner, M{"id": comment, "text": "Key of G?"}, 201)
	}, wholeTeam)
	read := func() { s.send("POST", path+"/comments/read", owner, M{"through": comment}, 204) }
	s.signals("comments marked read", read, map[*listener]string{own: "", home: "teams", mem: "", out: ""})
	s.signals("the same comments marked read again", read, map[*listener]string{home: "", mem: ""})

	var template string
	s.signals("a new template", func() {
		r := ttCall(s.T, "POST", team+"/templates", owner.token, ttCreateRequest(ttDraft(nil)), 201)
		template = team + "/templates/" + get(r, "id").(string)
	}, wholeTeam)
	s.signals("a changed template", func() { ttCall(s.T, "PUT", template, owner.token, ttDraft(nil), 200) }, wholeTeam)
	s.signals("a deleted template", func() { ttCall(s.T, "DELETE", template, owner.token, nil, 204) }, wholeTeam)

	s.signals("refused changes", func() {
		s.send("DELETE", path, member, nil, 403)
		s.send("DELETE", path, outsider, nil, 403)
	}, map[*listener]string{own: "", home: "", mem: "", out: ""})
	s.member(youth, admin, outsider, false)
	s.signals("joining another team", func() {}, map[*listener]string{own: "teams", home: "teams", mem: "", out: "teams"})
	s.signals("moving a service to that team", func() {
		s.send("POST", path+"/move", owner, M{"team_id": strings.TrimPrefix(youth, "/v1/teams/")}, 200)
	},
		map[*listener]string{own: "", home: "teams", mem: "teams", out: "teams"})
	path = youth + "/services/" + id
	s.signals("a new owner", func() { s.send("POST", path+"/owner", owner, M{"user_id": outsider.id}, 200) },
		map[*listener]string{own: "", home: "teams", mem: "", out: "teams"})
	s.signals("a deleted service", func() { s.send("DELETE", path, outsider, nil, 204) },
		map[*listener]string{own: "teams", home: "teams", mem: "", out: ""})
	s.signals("removing the member", func() { s.send("DELETE", team+"/members/"+member.id, owner, nil, 204) }, wholeTeam)
	s.signals("a change after that", func() { s.create(team, owner, tsID(), tsID(), tsBody([]any{})) },
		map[*listener]string{own: "", home: "teams", mem: "", out: ""})
	boss := s.listen("the admin's other computer", s.sandboxLogin("admin@sandbox.test", "suite-admin"))
	s.signals("a new team", func() { s.team(admin, "Kids") }, map[*listener]string{boss: "teams", home: ""})
}

func TestReleasesAreSignalledExceptDuringServiceMode(t *testing.T) {
	t.Parallel()
	s := smNew(t)
	alice := s.listen("Alice", s.alice.token)
	everyone := func(kind string) map[*listener]string { return map[*listener]string{alice: kind} }
	publish := func(version string) func() {
		return func() { eq(t, s.publish(s.adminPage, version, []byte("Church Show "+version)), 201) }
	}
	remove := func(version string) func() {
		return func() {
			expect(t, s.call("DELETE", "/v1/admin/releases/churchshow/macos-arm64/"+version, s.adminPage, nil), 204, "remove")
		}
	}
	end := func() { expect(t, s.call("DELETE", serviceModeURL, s.adminPage, nil), 200, "end") }
	paused := func() any { return get(s.feed("churchshow", "macos-arm64"), "paused") }

	eq(t, paused(), false)
	s.signals("a release", publish("0.28.0"), everyone("releases"))
	s.signals("the same release again", func() { eq(t, s.publish(s.adminPage, "0.28.0", []byte("again")), 409) }, everyone(""))
	s.signals("a removed release", remove("0.28.0"), everyone("releases"))

	s.signals("Service Mode starting", func() { expect(t, s.start(s.teamID, s.showID), 200, "start") }, everyone(""))
	eq(t, paused(), true)
	s.signals("releases during Service Mode", func() { publish("0.29.0")(); publish("0.30.0")(); remove("0.29.0")() }, everyone(""))
	s.signals("a team change during Service Mode", func() {
		s.create("/v1/teams/"+s.teamID, s.owner, tsID(), tsID(), tsBody([]any{}))
	}, everyone("teams"))
	s.signals("ending Service Mode", end, everyone("releases"))
	eq(t, paused(), false)
	s.signals("ending it when it's off", end, everyone(""))
}

// Service Mode can run out while computers are waiting, with nobody saving anything. The
// server also notices one that was on before it started.
func TestServiceModeRunningOutIsSignalled(t *testing.T) {
	t.Parallel()
	s := smNew(t)
	expect(t, s.start(s.teamID, s.showID), 200, "start")
	s.stop()
	s.exec("UPDATE service_mode SET ends = ?1", time.Now().Unix()+4)
	s.T.start()
	alice := s.listen("Alice", s.alice.token)
	eq(t, get(s.feed("churchshow", "macos-arm64"), "paused"), true)
	select {
	case r := <-alice.hold(20):
		eq(t, kinds(r.V), "releases")
	case <-time.After(8 * time.Second):
		t.Fatal("Service Mode ran out and nobody was told")
	}
	eq(t, get(s.feed("churchshow", "macos-arm64"), "paused"), false)
}

func TestSigningOutEndsTheHeldRequestAtOnce(t *testing.T) {
	t.Parallel()
	s := newT(t)
	s.userAs("admin@x.org", true)
	s.user("a@x.org")
	admin := s.login("admin@x.org", "suite-admin", "Mac")
	const newPW = "another horse battery"
	pw := PW
	login := func(device string) string {
		r := s.json("POST", "/v1/login", "", M{"email": "a@x.org", "password": pw, "app": "churchshow", "device": device})
		eq(t, r.Code, 200)
		return get(r.V, "token").(string)
	}
	deviceID := func(token string) string { return get(s.json("GET", "/v1/me", token, nil).V, "device_id").(string) }
	account := "/v1/admin/accounts/" + s.userID(login("Any"))

	for _, c := range []struct {
		what     string
		do       func(gone, stays string) Res
		everyone bool // the other computer is signed out too
	}{
		{"signing out", func(gone, _ string) Res { return s.call("POST", "/v1/logout", gone, nil) }, false},
		{"removing a computer", func(gone, stays string) Res { return s.call("DELETE", "/v1/devices/"+deviceID(gone), stays, nil) }, false},
		{"an admin removing a computer", func(gone, _ string) Res {
			return s.call("DELETE", "/v1/admin/devices/"+deviceID(gone), admin, nil)
		}, false},
		{"changing the password", func(_, stays string) Res {
			r := s.json("POST", "/v1/password", stays, M{"old": pw, "new": newPW})
			pw = newPW
			return r
		}, false},
		{"an admin resetting the password", func(_, _ string) Res {
			pw = PW
			return s.json("POST", account+"/password", admin, M{"password": PW})
		}, true},
		{"turning the account off", func(_, _ string) Res { return s.json("PATCH", account, admin, M{"disabled": true}) }, true},
	} {
		gone, stays := s.listen(c.what+": signed out", login("Gone")), s.listen(c.what+": the other", login("Stays"))
		g, o := gone.hold(20), stays.hold(20)
		stillHeld(t, g, gone.name)
		if r := c.do(gone.token, stays.token); r.Code >= 300 {
			t.Fatalf("%s: %d %s", c.what, r.Code, r.Bytes)
		}
		errorIs(t, answered(t, g, gone.name), 401, "This device was signed out. Sign in again.")
		if c.everyone {
			eq(t, answered(t, o, stays.name).Code, 401, stays.name)
		} else {
			stillHeld(t, o, stays.name)
		}
	}
}

func TestTheServerStopsWhileComputersWait(t *testing.T) {
	t.Parallel()
	s := newT(t)
	s.user("a@x.org")
	var held []<-chan Res
	for i := range 5 {
		held = append(held, s.listen("computer", s.login("a@x.org", "churchshow", "Mac "+strconv.Itoa(i))).hold(50))
	}
	stillHeld(t, held[4], "a computer")
	start := time.Now()
	s.stop()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stopping took %v", d)
	}
	for _, h := range held {
		r := answered(t, h, "a computer")
		eq(t, r.Code, 200, "answered before the server stops")
		eq(t, kinds(r.V), "")
	}
}

func TestAHundredWaitingComputersDontHoldUpTheServer(t *testing.T) {
	t.Parallel()
	s := newT(t, "SYNC_TRUSTED_PROXIES=127.0.0.1")
	s.user("a@x.org")
	home := s.login("a@x.org", "churchshow", "Home")
	space := s.personal(home)
	// Each from its own address, because of the limit on sign-ins from one.
	login := func(i int) string {
		body := `{"email":"a@x.org","password":"` + PW + `","app":"churchshow","device":"Mac"}`
		r := s.do("POST", "/v1/login", "", strings.NewReader(body), "x-forwarded-for", "10.0.0."+strconv.Itoa(i+1))
		eq(t, r.Code, 200)
		return get(r.V, "token").(string)
	}
	var held []<-chan Res
	for i := range 100 {
		l := s.listen("computer "+strconv.Itoa(i), login(i))
		held = append(held, l.hold(50))
	}
	stillHeld(t, held[99], "the last computer")
	start := time.Now()
	for range 50 {
		eq(t, s.call("GET", "/v1/spaces", home, nil).Code, 200)
	}
	each := time.Since(start) / 50
	t.Logf("an ordinary request took %v on average", each)
	if each > 100*time.Millisecond {
		t.Fatalf("an ordinary request took %v on average", each)
	}
	start = time.Now()
	eq(t, get(s.push(home, song("o1", "s1", space, 0, "Amazing Grace")), "status"), "ok")
	for _, h := range held {
		eq(t, kinds(answered(t, h, "a computer").V), "library")
	}
	t.Logf("all of them were told within %v", time.Since(start))
}

// Ready on the Service Mode page means the computer fetched since the show's last save. Hearing
// that there's something to fetch isn't fetching it.
func TestAComputerThatOnlyHeardASignalIsntReady(t *testing.T) {
	t.Parallel()
	s := smNew(t)
	ready := func() any {
		t.Helper()
		for _, c := range arr(get(s.state(s.show()), "computers")) {
			if get(c, "account", "id") == s.alice.id {
				return get(c, "ready")
			}
		}
		t.Fatal("Alice's computer isn't listed")
		return nil
	}
	alice := s.listen("Alice", s.alice.token)
	// Check-ins are recorded at most once a minute, so make the last one older than that.
	s.exec("UPDATE devices SET last_seen = ?1", time.Now().Unix()-100)
	s.exec("UPDATE team_service_versions SET updated_at = ?1", time.Now().Unix()-50)
	held := alice.hold(20)
	stillHeld(t, held, "Alice")
	s.create("/v1/teams/"+s.teamID, s.owner, tsID(), tsID(), tsBody([]any{}))
	eq(t, kinds(answered(t, held, "Alice").V), "teams")
	eq(t, ready(), false, "told about a change")
	s.send("GET", "/v1/teams/"+s.teamID+"/services", s.alice, nil, 200)
	eq(t, ready(), true, "fetched it")
}
