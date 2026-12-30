package conformance

// Settings, Local Connections: turning them on and off in a running server, what computers are told
// about the server, and the announcement.

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const localURL = "/v1/admin/local"

func (s *setSetup) saveLocal(body M) any {
	s.t.Helper()
	r := s.json("PUT", localURL, s.adminPage, body)
	expect(s.t, r, 200, "save Local Connections")
	return r.V
}

func listens(address string) bool {
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func TestLocalConnectionsTurnOnAndOffWhileTheServerRuns(t *testing.T) {
	address := freePort(t)
	s := setNew(t, "SYNC_LOCAL_LISTEN="+address)
	info := s.call("GET", localURL, s.adminPage, nil)
	expect(t, info, 200, "the card")
	eq(t, info.V, M{"on": false, "source": "default", "setup": false, "setup_source": "default", "problem": "", "server_code": nil, "addresses": []any{},
		"address_from_setup": false, "name": "Church Show Sync", "announce": true, "web_address": ""})

	on := s.saveLocal(M{"on": true})
	eq(t, get(on, "on"), true)
	eq(t, get(on, "source"), "saved")
	eq(t, get(on, "updated_by"), "Admin")
	eq(t, get(on, "addresses"), []string{address})
	eq(t, get(on, "server_code"), get(s.serverInfo(s.pat), "server_code"))
	local := s.overLocal(address, keyAt(t, address))
	eq(t, local.call("GET", "/v1/me", s.pat, nil).Code, 200)

	// Off: a waiting computer is answered, an upload that's running finishes, and nobody new gets in.
	held := local.listen("Pat", s.pat).hold(50)
	stillHeld(t, held, "Pat")
	file := filled('v', 1000)
	body, send := io.Pipe()
	req, _ := http.NewRequest("PUT", local.url("/v1/blobs/"+hexSha(file)), body)
	req.Header.Set("authorization", "Bearer "+s.admin)
	uploaded := make(chan Res, 1)
	go func() { uploaded <- sendWith(local.client, req) }()
	_, _ = send.Write(file[:500])
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	off := s.saveLocal(M{"on": false})
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("turning it off took %v", d)
	}
	eq(t, get(off, "server_code"), nil)
	eq(t, answered(t, held, "Pat").Code, 200)
	if listens(address) {
		t.Fatal("it still listens")
	}
	eq(t, get(s.serverInfo(s.pat), "key"), nil)

	// On again, with the upload to the listener before still running.
	again := s.saveLocal(M{"on": true})
	eq(t, get(again, "problem"), "")
	eq(t, get(again, "server_code"), get(on, "server_code"), "the Server Code stays")
	_, _ = send.Write(file[500:])
	send.Close()
	eq(t, (<-uploaded).Code, 201, "the upload")
	eq(t, s.overLocal(address, keyAt(t, address)).call("GET", "/v1/me", s.pat, nil).Code, 200)

	s.restart()
	eq(t, listens(address), true, "it stays on")
	eq(t, s.kindTexts("settings"), []string{
		"Admin changed Local Connections from off to on",
		"Admin changed Local Connections from on to off",
		"Admin changed Local Connections from off to on",
	})
}

func TestTheSavedLocalSettingWinsOverTheSetupFile(t *testing.T) {
	address, on := localOn(t)
	s := setNew(t, append(on, "SYNC_LOCAL_ADDRESS=192.168.1.20")...)
	info := s.call("GET", localURL, s.adminPage, nil).V
	eq(t, []any{get(info, "on"), get(info, "source"), get(info, "address_from_setup"), get(info, "addresses")}, []any{true, "env", true, []string{"192.168.1.20:47811"}})
	s.saveLocal(M{"on": false})
	s.restart()
	eq(t, listens(address), false)
	info = s.saveLocal(M{"clear": true})
	eq(t, []any{get(info, "on"), get(info, "source"), listens(address)}, []any{true, "env", true})
	eq(t, s.kindTexts("settings"), []string{
		"Admin set Local Connections back to the setup file value, on",
		"Admin changed Local Connections from on to off",
	})
	errorIs(t, s.json("PUT", localURL, s.adminPage, M{"on": true, "clear": true}), 400, "Local Connections can't be changed and cleared at once.")
}

func TestComputersLearnTheServersNameAndWebAddress(t *testing.T) {
	address, on := localOn(t)
	s := setNew(t, on...)
	info := s.saveLocal(M{"name": "  Grace Church  ", "web_address": "HTTPS://Sync.Example.org:443/"})
	eq(t, get(info, "name"), "Grace Church")
	eq(t, get(info, "web_address"), "https://sync.example.org")
	for range 2 {
		computer := s.serverInfo(s.pat)
		eq(t, []any{get(computer, "name"), get(computer, "web_address")}, []any{"Grace Church", "https://sync.example.org"})
		eq(t, get(s.overLocal(address, keyAt(t, address)).call("GET", "/v1/hello", "", nil).V, "name"), "Grace Church")
		s.restart()
	}
	eq(t, get(s.saveLocal(M{"web_address": "https://sync.example.org:8443"}), "web_address"), "https://sync.example.org:8443")
	info = s.saveLocal(M{"name": "", "web_address": "", "announce": false})
	eq(t, []any{get(info, "name"), get(info, "web_address"), get(info, "announce")}, []any{"Church Show Sync", "", false})
	eq(t, get(s.serverInfo(s.pat), "web_address"), nil)
	eq(t, s.kindTexts("settings"), []string{
		"Admin changed announcing the server from on to off",
		"Admin changed the server's Web Address from https://sync.example.org:8443 to none",
		"Admin changed the server's name from Grace Church to Church Show Sync",
		"Admin changed the server's Web Address from https://sync.example.org to https://sync.example.org:8443",
		"Admin changed the server's Web Address from none to https://sync.example.org",
		"Admin changed the server's name from Church Show Sync to Grace Church",
	})

	eq(t, get(s.saveLocal(M{"web_address": "https://[2001:DB8:0::1]:08443"}), "web_address"), "https://[2001:db8::1]:8443")
	eq(t, get(s.saveLocal(M{"web_address": "https://203.0.113.9:0443"}), "web_address"), "https://203.0.113.9")
	s.saveLocal(M{"web_address": ""})

	const wrongAddress = "The Web Address must be like https://sync.example.org, with nothing after the name."
	for _, bad := range []string{"http://sync.example.org", "sync.example.org", "https://", "https://sync.example.org/admin", "https://sync.example.org/?a=1", "https://sync.example.org/#a",
		"https://pat@sync.example.org", "https://sync.example.org:0", "https://sync.example.org:99999", "https://sync..example.org", "https://sync.example.org.", "https://2130706433", "https://[2001:db8::1%25en0]", "https://[::ffff:203.0.113.9]", "https://[::ffff:cb00:7109]", "https://sync.1", "https://synç.example.org", "https://sync example.org", "https://" + strings.Repeat("a", 254)} {
		errorIs(t, s.json("PUT", localURL, s.adminPage, M{"name": "Not saved", "web_address": bad}), 400, wrongAddress)
	}
	for _, near := range []string{"https://192.168.1.20", "https://localhost:8443", "https://[fd00::5]"} {
		errorIs(t, s.json("PUT", localURL, s.adminPage, M{"web_address": near}), 400, "That address only works near the server. The Web Address is for computers away from church.")
	}
	errorIs(t, s.json("PUT", localURL, s.adminPage, M{"name": strings.Repeat("é", 101)}), 400, "The server's name can have up to 100 characters, with no line breaks.")
	errorIs(t, s.json("PUT", localURL, s.adminPage, M{"name": "a\nb"}), 400, "The server's name can have up to 100 characters, with no line breaks.")
	eq(t, get(s.serverInfo(s.pat), "name"), "Church Show Sync", "a refused save changes nothing")
}

func TestLocalSettingsRefuseOtherApps(t *testing.T) {
	s := setNew(t)
	for _, token := range []string{s.admin, s.pat} {
		expect(t, s.call("GET", localURL, token, nil), 403, "another app")
		expect(t, s.json("PUT", localURL, token, M{"on": true}), 403, "another app")
	}
}

func TestTheCardSaysWhyLocalConnectionsDontWork(t *testing.T) {
	address := freePort(t)
	other, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	s := setNew(t, "SYNC_LOCAL_LISTEN="+address)
	info := s.saveLocal(M{"on": true})
	eq(t, get(info, "on"), true)
	if p := get(info, "problem").(string); !strings.HasPrefix(p, "The server can't listen on "+address+". Another program may be using that port. (") {
		t.Fatal(p)
	}
	eq(t, get(info, "addresses"), []any{})
	eq(t, s.call("GET", "/health", "", nil).Code, 200)

	// It tries again by itself.
	other.Close()
	deadline := time.Now().Add(20 * time.Second)
	for get(s.call("GET", localURL, s.adminPage, nil).V, "problem") != "" {
		if time.Now().After(deadline) {
			t.Fatal("it didn't try again")
		}
		time.Sleep(200 * time.Millisecond)
	}
	eq(t, get(s.serverInfo(s.pat), "local_addresses"), []string{address})

	s.saveLocal(M{"on": false})
	if err := os.WriteFile(filepath.Join(s.dir, "data", identityFile), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	eq(t, get(s.saveLocal(M{"on": true}), "problem"), identityFile+" in the data folder is damaged. Remove it to make a new key. Computers that signed in on your network then have to remove the server in Church Show and add it again with the new Server Code.")
}

// ear hears a server's announcements, on this computer only.
type ear struct {
	t    *testing.T
	conn net.PacketConn
}

func newEar(t *testing.T) (*ear, string) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &ear{t, conn}, "SYNC_LOCAL_ANNOUNCE_TO=" + conn.LocalAddr().String()
}

// next is the next announcement, or nil when none comes in time.
func (e *ear) next(within time.Duration) any {
	e.t.Helper()
	b := make([]byte, 2000)
	_ = e.conn.SetReadDeadline(time.Now().Add(within))
	n, _, err := e.conn.ReadFrom(b)
	if err != nil {
		return nil
	}
	if n >= 1000 {
		e.t.Fatalf("the announcement has %d bytes", n)
	}
	var v any
	if err := json.Unmarshal(b[:n], &v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

func TestTheServerAnnouncesItself(t *testing.T) {
	t.Parallel()
	ear, to := newEar(t)
	address := freePort(t)
	s := setNew(t, "SYNC_LOCAL_LISTEN="+address, to)
	const quiet = 6 * time.Second // more than the 5 seconds between two
	eq(t, ear.next(quiet), nil, "off")

	s.saveLocal(M{"on": true, "web_address": "https://sync.example.org"})
	_, port, _ := net.SplitHostPort(address)
	number := json.Number(port)
	said := func(name string) M {
		return M{"app": "ChurchShowSync", "v": 1, "id": get(s.serverInfo(s.pat), "server_id"), "name": name, "port": number}
	}
	bye := func(name string) M {
		m := said(name)
		m["bye"] = true
		return m
	}
	eq(t, ear.next(time.Second), said("Church Show Sync"), "at once")
	eq(t, ear.next(quiet), said("Church Show Sync"), "and again")

	longest := "x" + strings.Repeat("\u2028", 98) + "x" // about the most bytes a name can take
	s.saveLocal(M{"name": longest})
	eq(t, ear.next(time.Second), said(longest))
	s.saveLocal(M{"name": ""})
	eq(t, ear.next(time.Second), said("Church Show Sync"))

	s.saveLocal(M{"announce": false})
	eq(t, ear.next(time.Second), bye("Church Show Sync"))
	eq(t, ear.next(quiet), nil, "announcing is off")
	eq(t, listens(address), true, "computers that know the address can still connect")
	s.saveLocal(M{"announce": true})
	eq(t, ear.next(time.Second), said("Church Show Sync"))
	s.saveLocal(M{"on": false})
	eq(t, ear.next(time.Second), bye("Church Show Sync"))
	eq(t, ear.next(quiet), nil, "Local Connections are off")
	s.saveLocal(M{"on": true})
	eq(t, ear.next(time.Second), said("Church Show Sync"))
	last := bye("Church Show Sync")
	s.stop()
	eq(t, ear.next(time.Second), last, "the server stopped")
}

// A backup from before Local Connections leaves them as they are. One that knows them has its own.
func TestRestoreKeepsLocalSettingsTheBackupDoesntKnow(t *testing.T) {
	s := setNew(t, "SYNC_LOCAL_LISTEN="+freePort(t))
	s.firstBackup()
	before := filepath.Join(s.dir, "backups", s.backUpNow())
	saved := s.saveLocal(M{"on": true, "announce": false, "name": "Grace Church", "web_address": "https://sync.example.org"})
	restore := func(backup string) any {
		t.Helper()
		s.cli("", "restore", backup)
		s.restart()
		s.adminPage = s.login("admin@x.org", "suite-admin", "Admin page")
		return s.call("GET", localURL, s.adminPage, nil).V
	}
	eq(t, restore(strippedBackup(t, before, "DROP TABLE local_settings")), saved)
	eq(t, get(restore(before), "on"), false)
}

// A backup put on another computer may be a trial copy, so it doesn't start as the same server there.
// The setup file still decides.
func TestLocalConnectionsAreOffAfterARestoreOnAnotherComputer(t *testing.T) {
	s := setNew(t, "SYNC_LOCAL_LISTEN="+freePort(t))
	s.firstBackup()
	s.saveLocal(M{"on": true, "announce": false, "name": "Grace Church", "web_address": "https://sync.example.org"})
	backup := filepath.Join(s.dir, "backups", s.backUpNow())
	for setup, on := range map[string]bool{"SYNC_LOCAL=": false, "SYNC_LOCAL=1": true} {
		n := &setSetup{T: &T{t: t, dir: t.TempDir(), extra: []string{setup, "SYNC_LOCAL_LISTEN=" + freePort(t)}}, t: t}
		t.Cleanup(n.stop)
		n.cli("", "restore", backup)
		n.start()
		n.adminPage = n.login("admin@x.org", "suite-admin", "Admin page")
		info := n.call("GET", localURL, n.adminPage, nil).V
		eq(t, []any{get(info, "on"), get(info, "name"), get(info, "announce"), get(info, "web_address")}, []any{on, "Grace Church", false, "https://sync.example.org"})
		eq(t, strings.Contains(n.log.String(), "turning them on wasn't restored"), true)
		// Once it's on there, a later restore leaves it on.
		n.saveLocal(M{"on": true})
		n.cli("", "restore", backup)
		n.restart()
		n.adminPage = n.login("admin@x.org", "suite-admin", "Admin page")
		eq(t, get(n.call("GET", localURL, n.adminPage, nil).V, "source"), "saved")
	}
}
