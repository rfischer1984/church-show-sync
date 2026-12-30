package conformance

// The notice that a newer Server Version is out, against a small fake GitHub on this computer.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const serverVersionURL = "/v1/admin/server-version"

// fakeGitHub answers the update check and keeps what it was asked.
type fakeGitHub struct {
	t      *testing.T
	url    string
	mu     sync.Mutex
	answer http.HandlerFunc
	asked  []*http.Request
}

func newFakeGitHub(t *testing.T, answer http.HandlerFunc) *fakeGitHub {
	g := &fakeGitHub{t: t, answer: answer}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.asked = append(g.asked, r)
		answer := g.answer
		g.mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	g.url = srv.URL + "/repos/x/y/releases?per_page=30"
	return g
}

func (g *fakeGitHub) requests() []*http.Request {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]*http.Request{}, g.asked...)
}

func (g *fakeGitHub) answers(answer http.HandlerFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.answer = answer
}

// aRelease is a release in GitHub's list, with these files attached. Its own links are bad ones.
// It's a pre-release, as every version is while the server is in alpha.
func aRelease(tag string, files ...string) M {
	assets := []M{}
	for _, f := range files {
		assets = append(assets, M{"name": f, "browser_download_url": "https://bad.example/" + f})
	}
	return M{"tag_name": tag, "draft": false, "prerelease": true, "html_url": "https://bad.example/", "body": "<b>Notes</b>", "assets": assets}
}

// releases is GitHub's answer with these releases.
func releases(list ...M) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(list) }
}

func release(tag string, files ...string) http.HandlerFunc { return releases(aRelease(tag, files...)) }

// checking starts a server that checks this fake GitHub.
func checking(t *testing.T, g *fakeGitHub, extra ...string) *setSetup {
	return setNew(t, append([]string{"SYNC_UPDATE_CHECK=", "SYNC_UPDATE_URL=" + g.url}, extra...)...)
}

func (s *setSetup) serverVersion() any {
	s.t.Helper()
	r := s.call("GET", serverVersionURL, s.adminPage, nil)
	expect(s.t, r, 200, "server version")
	return r.V
}

// checked waits until a check has worked after the time given, and gives the page's answer.
func (s *setSetup) checked(after int64) any {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if v := s.serverVersion(); num(get(v, "last_worked")) > after {
			return v
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("no check worked:\n%s", s.log)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// checkedToday is checked for the check after aDayPasses.
func (s *setSetup) checkedToday() any {
	s.t.Helper()
	return s.checked(time.Now().Unix() - 43200)
}

func TestNewerServerVersionIsAnnounced(t *testing.T) {
	g := newFakeGitHub(t, release("v999.1.0a", "source.zip", "compose.yaml"))
	s := checking(t, g)
	v := s.checked(0)
	running := get(s.call("GET", "/health", "", nil).V, "version")
	eq(t, get(v, "running"), running)
	eq(t, get(v, "on"), true)
	eq(t, get(v, "newer"), M{"version": "999.1.0a", "link": "https://github.com/rfischer1984/church-show-sync/releases/tag/v999.1.0a"})
	eq(t, get(s.settings(), "server_version"), v, "Settings shows the same")

	// It says nothing about the server.
	asked := g.requests()
	eq(t, len(asked), 1)
	eq(t, asked[0].Method+" "+asked[0].RequestURI, "GET /repos/x/y/releases?per_page=30")
	eq(t, asked[0].Header, http.Header{"User-Agent": {"church-show-sync"}, "Accept": {"application/vnd.github+json"}, "Accept-Encoding": {"gzip"}, "Connection": {"close"}})

	// A restart remembers the answer, and doesn't ask again the same day.
	s.restart()
	time.Sleep(time.Second)
	eq(t, get(s.serverVersion(), "newer", "version"), "999.1.0a")
	eq(t, len(g.requests()), 1)

	// Only an admin on the admin page sees it.
	errorIs(t, s.call("GET", serverVersionURL, "", nil), 401, "Sign in first.")
	errorIs(t, s.call("GET", serverVersionURL, s.pat, nil), 403, "This app can't use that address. Use the server's admin page.")
}

// aDayPasses makes the last check a day older and restarts the server.
func (s *setSetup) aDayPasses() {
	s.t.Helper()
	s.stop()
	s.exec("UPDATE update_check SET tried = tried - 86400, worked = worked - 86400")
	s.start()
}

// asks waits until the fake GitHub has been asked n times.
func (g *fakeGitHub) asks(n int) {
	g.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for len(g.requests()) < n {
		if time.Now().After(deadline) {
			g.t.Fatalf("asked %d times, want %d", len(g.requests()), n)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func TestOnlyReadyNewerServerVersionsAreAnnounced(t *testing.T) {
	g := newFakeGitHub(t, release("v999.1.0a", "compose.yaml"))
	s := checking(t, g)
	s.checked(0)
	running := get(s.serverVersion(), "running").(string)
	for _, c := range []struct {
		what   string
		answer http.HandlerFunc
	}{
		{"no files", release("v999.2.0a")},
		{"other files", release("v999.2.0a", "compose.yaml.txt", "compose.build.yaml")},
		{"the running version", release("v"+running, "compose.yaml")},
		{"an older version", release("v0.1.0a", "compose.yaml")},
	} {
		g.answers(c.answer)
		s.aDayPasses()
		eq(t, get(s.checkedToday(), "newer"), nil, c.what)
	}
}

// Every kind of published release counts, in whatever order GitHub lists them.
func TestNewestReadyServerVersionIsChosen(t *testing.T) {
	ready := func(tag string) M { return aRelease(tag, "compose.yaml") }
	with := func(m M, key string, v any) M { m[key] = v; return m }
	g := newFakeGitHub(t, releases())
	s := checking(t, g)
	s.checked(0)
	eq(t, get(s.serverVersion(), "newer"), nil, "no releases yet")
	for _, c := range []struct {
		what string
		list []M
		want any
	}{
		{"a pre-release", []M{ready("v999.1.0a")}, "999.1.0a"},
		{"a normal release", []M{with(ready("v999.1.0"), "prerelease", false)}, "999.1.0"},
		{"the newest isn't first", []M{ready("v999.1.9a"), ready("v999.1.10a"), ready("v0.1.0a")}, "999.1.10a"},
		{"the newest isn't ready yet", []M{aRelease("v999.3.0a"), ready("v999.2.0a")}, "999.2.0a"},
		{"a draft", []M{with(ready("v999.4.0a"), "draft", true), ready("v999.2.0a")}, "999.2.0a"},
		{"a release of something else", []M{ready("mac-app-5"), ready("v999.2.0a")}, "999.2.0a"},
	} {
		g.answers(releases(c.list...))
		s.aDayPasses()
		eq(t, get(s.checkedToday(), "newer", "version"), c.want, c.what)
	}
}

func TestUpdateCheckOffAsksNothing(t *testing.T) {
	g := newFakeGitHub(t, release("v999.1.0a", "compose.yaml"))
	s := checking(t, g, "SYNC_UPDATE_CHECK=0")
	v := s.settings()
	eq(t, get(v, "settings", "update_check", "value_words"), "Off")
	eq(t, get(v, "settings", "update_check", "source"), "env")
	eq(t, get(v, "server_version", "on"), false)
	s.restart()
	time.Sleep(time.Second)
	eq(t, len(g.requests()), 0, "off in the setup file")

	// The page's value wins, both ways.
	s.save(M{"update_check": 1})
	last := num(get(s.checked(0), "last_worked"))
	eq(t, len(g.requests()), 1)
	v = s.save(M{"update_check": 0})
	eq(t, get(v, "server_version", "newer"), nil, "off, so nothing is announced")
	eq(t, num(get(v, "server_version", "last_worked")), last)
	s.extra = append(s.extra, "SYNC_UPDATE_CHECK=1")
	s.aDayPasses()
	time.Sleep(time.Second)
	eq(t, len(g.requests()), 1, "off on the page")

	// On again within a day of the last check, it waits.
	s.save(M{"clear": []string{"update_check"}})
	s.checkedToday()
	eq(t, len(g.requests()), 2)
	s.save(M{"update_check": 0})
	s.save(M{"update_check": 1})
	time.Sleep(time.Second)
	eq(t, len(g.requests()), 2)
	eq(t, get(s.serverVersion(), "newer", "version"), "999.1.0a")

	eq(t, s.kindTexts("settings"), []string{
		"Admin changed the check for new server versions from off to on",
		"Admin changed the check for new server versions from on to off",
		"Admin set the check for new server versions back to the setup file value, on",
		"Admin changed the check for new server versions from on to off",
		"Admin changed the check for new server versions from off to on",
	})
	errorIs(t, s.json("PUT", settingsURL, s.adminPage, M{"update_check": 2}), 400, "Check for new server versions must be 1 for on or 0 for off.")
}

func TestBadUpdateAnswersChangeNothing(t *testing.T) {
	elsewhere := newFakeGitHub(t, release("v999.9.0a", "compose.yaml"))
	g := newFakeGitHub(t, release("v999.1.0a", "compose.yaml"))
	s := checking(t, g)
	last := num(get(s.checked(0), "last_worked"))
	text := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }
	}
	hanging := make(chan struct{})
	defer close(hanging)
	for i, c := range []struct {
		what   string
		answer http.HandlerFunc
	}{
		{"not JSON", text("<html>Sign in to the Wi-Fi</html>")},
		{"cut off", text(`[{"tag_name":"v999.2.0a","assets":[{"name":"compose.yaml"}]}`)},
		{"other JSON", text(`[1, 2]`)},
		{"not a list", text(`{"tag_name":"v999.2.0a","assets":[{"name":"compose.yaml"}]}`)},
		{"no version", release("newest", "compose.yaml")},
		{"no v", release("999.2.0a", "compose.yaml")},
		{"a link as the version", release("v999.2.0a/../../../../evil", "compose.yaml")},
		{"HTML in the version", release("v999.2.0<b>a", "compose.yaml")},
		{"huge", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `[{"tag_name":"v999.2.0a","assets":[{"name":"compose.yaml"}],"body":"`+strings.Repeat("x", 2<<20)+`"}]`)
		}},
		{"an error", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(403)
			release("v999.2.0a", "compose.yaml")(w, r)
		}},
		{"a redirect to another host", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.url, http.StatusFound)
		}},
		{"hanging", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-hanging:
			case <-r.Context().Done():
			}
		}},
	} {
		g.answers(c.answer)
		s.aDayPasses()
		g.asks(i + 2)
		time.Sleep(200 * time.Millisecond)
		v := s.serverVersion()
		eq(t, get(v, "newer", "version"), "999.1.0a", c.what)
		eq(t, num(get(v, "last_worked")), last-int64(i+1)*86400, c.what, ": when it last worked")
		eq(t, get(s.call("GET", "/health", "", nil).V, "ok"), true, c.what)
		began := time.Now()
		s.stop()
		if time.Since(began) > 5*time.Second {
			t.Fatalf("%s: the server took %s to stop", c.what, time.Since(began))
		}
		if log := s.log.String(); strings.Contains(log, "level=ERROR") || strings.Contains(log, "level=WARN") {
			t.Fatalf("%s: an alarming log line:\n%s", c.what, log)
		}
		s.start()
	}
	eq(t, len(elsewhere.requests()), 0, "a redirect to another host isn't followed")
	eq(t, len(g.requests()), 13, "a check that failed isn't tried again the same day")

	// A renamed project redirects on the same host.
	g.answers(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			release("v999.3.0a", "compose.yaml")(w, r)
			return
		}
		http.Redirect(w, r, "/moved", http.StatusMovedPermanently)
	})
	s.aDayPasses()
	eq(t, get(s.checkedToday(), "newer", "version"), "999.3.0a")
}

// A backup from before this check was made doesn't know it was turned off. One that knows it has
// its own setting.
func TestRestoreKeepsTheUpdateCheckOff(t *testing.T) {
	g := newFakeGitHub(t, release("v999.1.0a", "compose.yaml"))
	s := checking(t, g)
	s.checked(0)
	s.firstBackup()
	on := filepath.Join(s.dir, "backups", s.backUpNow())
	s.save(M{"update_check": 0, "stale_days": 60})
	restore := func(backup string) any {
		t.Helper()
		s.cli("", "restore", backup)
		s.restart()
		s.adminPage = s.login("admin@x.org", "suite-admin", "Admin page")
		return s.settings()
	}
	v := restore(strippedBackup(t, on, "DROP TABLE update_check"))
	eq(t, get(v, "settings", "update_check", "value"), 0)
	eq(t, get(v, "settings", "update_check", "updated_by"), "Admin")
	eq(t, get(v, "settings", "stale_days", "value"), 30, "other settings are the backup's")

	v = restore(on)
	eq(t, get(v, "server_version", "newer", "version"), "999.1.0a")
	eq(t, get(v, "settings", "update_check", "value"), 1)
	time.Sleep(time.Second)
	eq(t, len(g.requests()), 1, "the last check still counts after a restore")
}
