package conformance

// Local Connections: the encrypted listener for computers on the church's own network.

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

const identityFile = "local-identity.pem"

// localOn is the environment that turns Local Connections on at a free port.
func localOn(t *testing.T) (address string, env []string) {
	address = freePort(t)
	return address, []string{"SYNC_LOCAL=1", "SYNC_LOCAL_LISTEN=" + address}
}

func keyOf(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

// keyAt is the key a server shows at an address, read as Church Show does before it's trusted.
func keyAt(t *testing.T, address string) string {
	t.Helper()
	conn, err := tls.Dial("tcp", address, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return keyOf(conn.ConnectionState().PeerCertificates[0])
}

// overLocal is the same server, reached at its local address by a computer that accepts only this
// key.
func (s *T) overLocal(address, key string) *T {
	l := *s
	l.base = "https://" + address
	l.client = &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, // the key is what's checked, not the name or the dates
		VerifyConnection: func(c tls.ConnectionState) error {
			if keyOf(c.PeerCertificates[0]) != key {
				return errors.New("the server's identity changed")
			}
			return nil
		},
	}}}
	s.t.Cleanup(l.client.CloseIdleConnections)
	return &l
}

func (s *T) serverInfo(token string) any {
	s.t.Helper()
	r := s.call("GET", "/v1/server", token, nil)
	expect(s.t, r, 200, "/v1/server")
	return r.V
}

func TestSignInAndSyncOverALocalConnection(t *testing.T) {
	address, on := localOn(t)
	s := newT(t, on...)
	s.user("a@x.org")
	key := keyAt(t, address)
	local := s.overLocal(address, key)

	hello := local.call("GET", "/v1/hello", "", nil)
	expect(t, hello, 200, "/v1/hello")
	id, _ := get(hello.V, "server_id").(string)
	eq(t, hello.V, M{"server_id": id, "name": "Church Show Sync", "version": get(local.call("GET", "/health", "", nil).V, "version")})

	tok := local.login("a@x.org", "churchshow", "Mac")
	info := local.serverInfo(tok)
	code, _ := get(info, "server_code").(string)
	if !regexp.MustCompile(`^[ACDEFGHJKMNPQRTWXY34679]{4}(-[ACDEFGHJKMNPQRTWXY34679]{4}){2}$`).MatchString(code) || len(id) != 32 {
		t.Fatalf("the server's ID or Server Code: %v", info)
	}
	eq(t, info, M{"server_id": id, "name": "Church Show Sync", "server_code": code, "key": key, "local_addresses": []string{address}, "web_address": nil})
	if !strings.Contains(s.log.String(), code) {
		t.Fatalf("the log doesn't have the Server Code:\n%s", s.log)
	}

	// The sign-in works at both addresses, and both see the same library.
	eq(t, s.serverInfo(tok), info)
	space := local.personal(tok)
	eq(t, get(local.push(tok, song("op-1", "song-1", space, 0, "Amazing Grace")), "status"), "ok")
	eq(t, get(s.changes(tok, space, 0).V, "changes", 0, "name"), "Amazing Grace")
	picture := filled('p', 700_000)
	status, hash := local.upload(tok, picture)
	eq(t, status, 201)
	got := local.call("GET", "/v1/blobs/"+hash, tok, nil)
	if got.Code != 200 || string(got.Bytes) != string(picture) {
		t.Fatalf("the picture came back differently: %d", got.Code)
	}

	// A computer that knows another key sends nothing.
	stranger := s.overLocal(address, strings.Repeat("0", 64))
	req, _ := http.NewRequest("GET", stranger.url("/v1/me"), nil)
	eq(t, sendWith(stranger.client, req).Code, 0)
}

func TestNothingNewListensUnlessTurnedOn(t *testing.T) {
	for _, off := range [][]string{nil, {"SYNC_LOCAL=0", "SYNC_LOCAL_ADDRESS=192.168.1.20"}} {
		address := freePort(t)
		s := newT(t, append(off, "SYNC_LOCAL_LISTEN="+address)...)
		s.user("a@x.org")
		if conn, err := net.Dial("tcp", address); err == nil {
			conn.Close()
			t.Fatal("something listens")
		}
		info := s.serverInfo(s.login("a@x.org", "churchshow", "Mac"))
		eq(t, info, M{"server_id": get(info, "server_id"), "name": "Church Show Sync", "server_code": nil, "key": nil, "local_addresses": []any{}, "web_address": nil})
		if _, err := os.Stat(filepath.Join(s.dir, "data", identityFile)); !os.IsNotExist(err) {
			t.Fatalf("a key was made: %v", err)
		}
		eq(t, s.call("GET", "/v1/hello", "", nil).Code, 404)
		eq(t, s.call("GET", "/v1/server", "", nil).Code, 401)
	}
}

// Each guess claims another address. The settings trust this one, but not on this listener.
func TestForwardedAddressesDontCountOnALocalConnection(t *testing.T) {
	address, on := localOn(t)
	s := newT(t, append(on, "SYNC_TRUSTED_PROXIES=127.0.0.1", "SYNC_BEHIND_CLOUDFLARE=1")...)
	s.user("a@x.org")
	local := s.overLocal(address, keyAt(t, address))
	guess := func(i int) int {
		ip := fmt.Sprintf("198.51.100.%d", i+1)
		body := fmt.Sprintf(`{"email":"victim%d@x.org","password":"nope nope nope","app":"churchshow","device":"Mac"}`, i)
		return local.do("POST", "/v1/login", "", strings.NewReader(body), "x-forwarded-for", ip, "cf-connecting-ip", ip).Code
	}
	for i := range perAddress {
		eq(t, guess(i), 401)
	}
	eq(t, guess(perAddress), 429, "one address, whatever it claims")
}

func TestTheAdminPageIsntOnALocalConnection(t *testing.T) {
	address, on := localOn(t)
	s := newT(t, on...)
	local := s.overLocal(address, keyAt(t, address))
	r := local.call("GET", "/admin", "", nil)
	eq(t, r.Code, 403)
	eq(t, string(r.Bytes), "The admin page doesn't open over a Local Connection. Open /admin at the server's Web Address, or in a browser on the computer the server runs on, usually at http://localhost:"+portOf(s.addr)+"/admin\n")
	eq(t, local.call("GET", "/v1/setup", "", nil).Code, 404)
	eq(t, local.json("POST", "/v1/setup", "", firstAdmin("a@x.org", s.setupCode())).Code, 404)

	s.account("admin@x.org", "Admin", true)
	page := local.login("admin@x.org", "suite-admin", "Admin page")
	eq(t, local.call("GET", settingsURL, page, nil).Code, 404)
	eq(t, local.call("GET", "/v1/%61dmin/settings", page, nil).Code, 404)
	// Church Show lets an admin manage accounts.
	eq(t, local.call("GET", "/v1/admin/accounts", local.login("admin@x.org", "churchshow", "Mac"), nil).Code, 200)
}

func portOf(address string) string {
	_, port, _ := net.SplitHostPort(address)
	return port
}

func TestTheServersKeyStaysOnThisServer(t *testing.T) {
	address, on := localOn(t)
	s := setNew(t, on...)
	dir := drive(t)
	s.firstBackup()
	s.chooseCopy(M{"folder": dir})
	name := s.backUpNow()
	s.copied()
	s.cli("", "backup")
	before := s.serverInfo(s.pat)
	s.stop()
	s.lastUsedBy("0.1.0")
	s.start()
	eq(t, len(s.safetyFiles()), 1)
	eq(t, s.serverInfo(s.pat), before, "a restart keeps the identity")

	file := filepath.Join(s.dir, "data", identityFile)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.Split(string(b), "\n")[1]
	eq(t, filesWith(t, s.dir, secret), []string{"data/" + identityFile})
	eq(t, filesWith(t, dir, secret), []string{})
	if strings.Contains(s.log.String(), secret) {
		t.Fatal("the log has the key")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		eq(t, info.Mode().Perm().String(), "-rw-------")
	}

	// A backup put back on this server keeps the key.
	s.cli("", "restore", filepath.Join(dir, name))
	s.restart()
	eq(t, keyAt(t, address), get(before, "key"))
	s.stop()

	// On another computer it's the same server with another key.
	address, on = localOn(t)
	n := &T{t: t, dir: t.TempDir(), extra: on}
	t.Cleanup(n.stop)
	n.cli("", "restore", filepath.Join(dir, name))
	n.start()
	key := keyAt(t, address)
	eq(t, get(n.overLocal(address, key).call("GET", "/v1/hello", "", nil).V, "server_id"), get(before, "server_id"))
	if key == get(before, "key") {
		t.Fatal("the key came with the backup")
	}
}

// A damaged key file is never replaced: every computer would be told the server's identity changed.
func TestLocalConnectionsThatCantStartLeaveTheServerRunning(t *testing.T) {
	address, on := localOn(t)
	s := newT(t, on...)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	s.stop()
	file := filepath.Join(s.dir, "data", identityFile)
	if err := os.WriteFile(file, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.start()
	eq(t, get(s.serverInfo(tok), "key"), nil)
	if !strings.Contains(s.log.String(), "Local Connections don't work: "+identityFile+" in the data folder is damaged") {
		t.Fatalf("the log doesn't say why:\n%s", s.log)
	}
	b, _ := os.ReadFile(file)
	eq(t, string(b), "damaged")
	s.stop()

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	other, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	s.start()
	eq(t, get(s.serverInfo(tok), "local_addresses"), []any{})
	if !strings.Contains(s.log.String(), "Local Connections don't work: The server can't listen on "+address) {
		t.Fatalf("the log doesn't say why:\n%s", s.log)
	}
}

func TestTheAddressComputersShouldUse(t *testing.T) {
	for set, want := range map[string]string{
		"192.168.1.20":    "192.168.1.20:47811",
		"10.0.0.5:5000":   "10.0.0.5:5000",
		"fd00::5":         "[fd00::5]:47811",
		"[fd00::5]:47811": "[fd00::5]:47811",
	} {
		// The address alone turns Local Connections on.
		address := freePort(t)
		s := newT(t, "SYNC_LOCAL_ADDRESS="+set, "SYNC_LOCAL_LISTEN="+address)
		s.user("a@x.org")
		eq(t, get(s.overLocal(address, keyAt(t, address)).serverInfo(s.login("a@x.org", "churchshow", "Mac")), "local_addresses"), []string{want})
	}
	for _, bad := range []string{"203.0.113.9", "https://192.168.1.20", "192.168.1.20:0", "192.168.1.20:99999", "0.0.0.0", "fe80::1%en0"} {
		s := &T{t: t, dir: t.TempDir(), addr: freePort(t), extra: []string{"SYNC_LOCAL_ADDRESS=" + bad}}
		if out := s.fails("serve"); !strings.Contains(out, "SYNC_LOCAL_ADDRESS must be an address on your own network, like 192.168.1.20 or 192.168.1.20:47811, not \""+bad+"\"") {
			t.Fatalf("%s: %s", bad, out)
		}
	}
}

// Computers only get so long to connect and ask, but what they asked for can take its time.
func TestSlowLocalConnections(t *testing.T) {
	t.Parallel()
	address, on := localOn(t)
	s := newT(t, on...)
	s.user("a@x.org")
	key := keyAt(t, address)
	local := s.overLocal(address, key)
	tok := local.login("a@x.org", "churchshow", "Mac")

	const limit = 10 * time.Second
	held := local.listen("a computer", tok).hold(int(limit/time.Second) + 3)
	file := filled('v', 1000)
	body, send := io.Pipe()
	req, _ := http.NewRequest("PUT", local.url("/v1/blobs/"+hexSha(file)), body)
	req.Header.Set("authorization", "Bearer "+tok)
	uploaded := make(chan Res, 1)
	go func() { uploaded <- sendWith(local.client, req) }()
	_, _ = send.Write(file[:500])

	silent, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	unasked, err := tls.Dial("tcp", address, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer unasked.Close()
	fmt.Fprint(unasked, "GET /health HTTP/1.1\r\n")
	for what, conn := range map[string]net.Conn{"one that says nothing": silent, "one that never finishes asking": unasked} {
		_ = conn.SetReadDeadline(time.Now().Add(limit + 3*time.Second))
		if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("%s is still connected", what)
		}
	}
	time.Sleep(time.Second)
	_, _ = send.Write(file[500:])
	send.Close()
	eq(t, (<-uploaded).Code, 201, "a slow upload")
	eq(t, (<-held).Code, 200, "a held request")
}

func TestTheServerStopsWhileComputersWaitOnLocalConnections(t *testing.T) {
	t.Parallel()
	address, on := localOn(t)
	s := newT(t, on...)
	s.user("a@x.org")
	local := s.overLocal(address, keyAt(t, address))
	held := local.listen("a computer", local.login("a@x.org", "churchshow", "Mac")).hold(50)
	stillHeld(t, held, "a computer")
	start := time.Now()
	s.stop()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stopping took %v", d)
	}
	r := answered(t, held, "a computer")
	eq(t, r.Code, 200, "answered before the server stops")
	eq(t, kinds(r.V), "")
}

func TestLocalConnectionsNeedTLS13(t *testing.T) {
	address, on := localOn(t)
	newT(t, on...)
	conn, err := tls.Dial("tcp", address, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12})
	if err == nil {
		conn.Close()
		t.Fatal("TLS 1.2 was accepted")
	}
}
