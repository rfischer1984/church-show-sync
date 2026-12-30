// Package conformance runs a suite-sync server binary over HTTP, the way an app uses it, and
// checks what it answers. SERVER_BIN picks the binary to test; without
// it, ./cmd/suite-sync is built first. See docs/DEVELOPING.md.
package conformance

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const PW = "correct horse battery"

var serverBin string

func TestMain(m *testing.M) {
	serverBin = os.Getenv("SERVER_BIN")
	var tmp string
	if serverBin == "" {
		var err error
		tmp, err = os.MkdirTemp("", "suite-sync-bin")
		if err != nil {
			panic(err)
		}
		serverBin = filepath.Join(tmp, "suite-sync"+programEnding)
		build := exec.Command("go", "build", "-o", serverBin, "../cmd/suite-sync")
		build.Stdout, build.Stderr = os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "building the server failed:", err)
			os.Exit(1)
		}
	}
	code := m.Run()
	if tmp != "" {
		os.RemoveAll(tmp)
	}
	os.Exit(code)
}

// T is one server with its own data folder, like the Rust tests' T.
type T struct {
	t     *testing.T
	dir   string // like the Rust tests' temp dir: data/ and backups/ inside
	addr  string
	extra []string
	cmd   *exec.Cmd
	log   *logText
	// base and client are for a T that talks to the server another way (overLocal). Unset, it's
	// addr over HTTP.
	base   string
	client *http.Client
	// openFiles is how many files the server may have open. 0: as many as the tests.
	openFiles int
}

func (s *T) url(uri string) string {
	if s.base != "" {
		return s.base + uri
	}
	return "http://" + s.addr + uri
}

func (s *T) httpClient() *http.Client {
	if s.client != nil {
		return s.client
	}
	return client
}

// logText is what a server has logged so far. It can be read while the server runs.
type logText struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func freePort(t *testing.T) string {
	for range 50 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		if _, port, _ := net.SplitHostPort(addr); len(port) >= 5 && port >= "10000" {
			return addr
		}
	}
	t.Fatal("no free port at or above 10000")
	return ""
}

// newT starts a server on a fresh data folder. extra is more environment (KEY=value).
func newT(t *testing.T, extra ...string) *T {
	return startIn(t, t.TempDir(), extra...)
}

func startIn(t *testing.T, dir string, extra ...string) *T {
	s := &T{t: t, dir: dir, extra: extra}
	s.start()
	t.Cleanup(s.stop)
	return s
}

func (s *T) env() []string {
	env := append(os.Environ(),
		"SYNC_DATA="+filepath.Join(s.dir, "data"),
		"SYNC_ADDR="+s.addr,
		"SYNC_MAX_UPLOAD_MB=1",
		"SYNC_QUOTA_MB=4",
		"SYNC_BACKUP_DIR="+filepath.Join(s.dir, "backups"),
		"SYNC_BACKUP_KEEP=2",
		"SYNC_BACKUP_COPY_DIR=",
		"SYNC_TRUSTED_PROXIES=",
		"SYNC_RELEASE_KEYS=",
		"SYNC_BEHIND_CLOUDFLARE=",
		// No test may reach GitHub: the check is off, and its address answers nothing.
		"SYNC_UPDATE_CHECK=0",
		"SYNC_UPDATE_URL=http://127.0.0.1:1/",
		"SYNC_LOCAL=",
		"SYNC_LOCAL_ADDRESS=",
		"SYNC_LOCAL_LISTEN=",
		// No test may broadcast.
		"SYNC_LOCAL_ANNOUNCE_TO=127.0.0.1:9",
	)
	return append(env, s.extra...)
}

func (s *T) start() {
	s.addr = freePort(s.t)
	s.log = &logText{}
	s.cmd = exec.Command(serverBin, "serve")
	if s.openFiles > 0 {
		s.cmd = exec.Command("sh", "-c", fmt.Sprintf(`ulimit -n %d; exec "$0" serve`, s.openFiles), serverBin)
	}
	s.cmd.Env = s.env()
	s.cmd.Stdout, s.cmd.Stderr = s.log, s.log
	if err := s.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		res, err := http.Get("http://" + s.addr + "/health")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				return
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	s.t.Fatalf("the server didn't start:\n%s", s.log)
}

func (s *T) stop() {
	if s.cmd == nil || s.cmd.Process == nil {
		return
	}
	if err := interrupt(s.cmd); err != nil {
		s.t.Logf("couldn't ask the server to stop: %v", err)
	}
	done := make(chan struct{})
	go func() { _ = s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		s.t.Error("the server didn't stop in 10 seconds")
		_ = s.cmd.Process.Kill()
		<-done
	}
	s.cmd = nil
}

// restart stops the server and starts it again on the same data folder.
func (s *T) restart() {
	s.stop()
	s.start()
}

// cli runs a command of the server binary with this server's environment.
func (s *T) cli(stdin string, args ...string) string {
	s.t.Helper()
	cmd := exec.Command(serverBin, args...)
	cmd.Env = s.env()
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("suite-sync %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// userAs adds an account (named by its email, as in the Rust tests).
func (s *T) userAs(email string, admin bool) {
	args := []string{"user", "add", email, email}
	if admin {
		args = append(args, "--admin")
	}
	s.cli(PW+"\n", append(args, "--password-stdin")...)
}

func (s *T) user(email string) { s.userAs(email, false) }

// db opens the server's database, as the Rust tests reach into it.
func (s *T) db() *sql.DB {
	d, err := sql.Open("sqlite", "file:"+filepath.Join(s.dir, "data", "sync.sqlite")+"?_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)")
	if err != nil {
		s.t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	s.t.Cleanup(func() { d.Close() })
	return d
}

func (s *T) exec(q string, args ...any) {
	s.t.Helper()
	d := s.db()
	if _, err := d.Exec(q, args...); err != nil {
		s.t.Fatal(err)
	}
	d.Close()
}

// Res is an answer: status, body as JSON (nil when it isn't JSON), raw bytes, headers.
type Res struct {
	Code   int
	V      any
	Bytes  []byte
	Header http.Header
}

var client = &http.Client{Timeout: 60 * time.Second}

func (s *T) do(method, uri, token string, body io.Reader, headers ...string) Res {
	s.t.Helper()
	req, err := http.NewRequest(method, s.url(uri), body)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("content-type", "application/json")
	if token != "" {
		req.Header.Set("authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	r := sendWith(s.httpClient(), req)
	if r.Code == 0 {
		s.t.Fatal(string(r.Bytes))
	}
	return r
}

// send sends a request and reads the answer. A request that failed has code 0 and the reason
// in Bytes.
func send(req *http.Request) Res { return sendWith(client, req) }

func sendWith(c *http.Client, req *http.Request) Res {
	res, err := c.Do(req)
	if err != nil {
		return Res{Bytes: []byte(err.Error())}
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var v any
	if json.Unmarshal(b, &v) != nil {
		v = nil
	}
	return Res{res.StatusCode, v, b, res.Header}
}

// call sends raw bytes (nil: no body).
func (s *T) call(method, uri, token string, body []byte) Res {
	s.t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	return s.do(method, uri, token, r)
}

// json sends v as JSON; nil sends `null`, as the Rust tests do with Value::Null.
func (s *T) json(method, uri, token string, v any) Res {
	s.t.Helper()
	b, _ := json.Marshal(v)
	return s.call(method, uri, token, b)
}

func (s *T) login(email, app, device string) string {
	s.t.Helper()
	r := s.json("POST", "/v1/login", "", M{"email": email, "password": PW, "app": app, "device": device})
	if r.Code != 200 {
		s.t.Fatalf("login %s: %d %s", email, r.Code, r.Bytes)
	}
	return get(r.V, "token").(string)
}

func (s *T) userID(token string) string {
	return get(s.json("GET", "/v1/me", token, nil).V, "user", "id").(string)
}

func (s *T) personal(token string) string {
	s.t.Helper()
	for _, sp := range arr(get(s.json("GET", "/v1/spaces", token, nil).V, "spaces")) {
		if get(sp, "kind") == "personal" {
			return get(sp, "id").(string)
		}
	}
	s.t.Fatal("no personal space")
	return ""
}

func (s *T) push(token string, op M) any {
	s.t.Helper()
	r := s.json("POST", "/v1/push", token, M{"ops": []any{op}})
	if r.Code != 200 {
		s.t.Fatalf("push: %d %s", r.Code, r.Bytes)
	}
	return get(r.V, "results", 0)
}

func (s *T) changes(token, space string, since int64) Res {
	return s.json("GET", fmt.Sprintf("/v1/changes?space=%s&since=%d", space, since), token, nil)
}

func (s *T) upload(token string, b []byte) (int, string) {
	s.t.Helper()
	h := hexSha(b)
	req, _ := http.NewRequest("PUT", s.url("/v1/blobs/"+h), bytes.NewReader(b))
	req.Header.Set("authorization", "Bearer "+token)
	// A server may turn a file down before reading it (413, 507): waiting for its go-ahead
	// lets the client read that answer instead of failing to send the rest.
	req.Header.Set("expect", "100-continue")
	res, err := s.httpClient().Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res.StatusCode, h
}

func (s *T) epoch(token string) string {
	return get(s.json("GET", "/v1/spaces", token, nil).V, "epoch").(string)
}

// ------------------------------------------------------------------ JSON helpers

type M = map[string]any

func hexSha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// get walks into decoded JSON by keys and indexes; nil when anything is missing, like
// serde_json's v["a"][0].
func get(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[k]
		case int:
			a, ok := v.([]any)
			if !ok || k >= len(a) {
				return nil
			}
			v = a[k]
		}
	}
	return v
}

func arr(v any) []any {
	a, _ := v.([]any)
	return a
}

func num(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}

func song(op, id, space string, base int64, title string) M {
	return M{"op_id": op, "id": id, "space": space, "kind": "song", "base_rev": base, "name": title, "body": M{"title": title}}
}

func eq(t *testing.T, got, want any, msg ...any) {
	t.Helper()
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if !bytes.Equal(gb, wb) {
		t.Fatalf("%s\n got: %s\nwant: %s", fmt.Sprint(msg...), gb, wb)
	}
}

// account adds an account with its own display name (Rust tests call accounts::create_user
// with a name) and returns its id from the database.
func (s *T) account(email, name string, admin bool) string {
	s.t.Helper()
	args := []string{"user", "add", email, name}
	if admin {
		args = append(args, "--admin")
	}
	s.cli(PW+"\n", append(args, "--password-stdin")...)
	d := s.db()
	defer d.Close()
	var id string
	if err := d.QueryRow("SELECT id FROM users WHERE email = ?", email).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	return id
}
