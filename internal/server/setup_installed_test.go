package server

// Making the first admin of a server that an installer put on this computer. Only Windows has those
// now, so these tests say it in the settings. conformance/service_windows_test.go has a real one.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type installedServer struct {
	t *testing.T
	c *Config
	a *App
}

func newInstalled(t *testing.T) *installedServer {
	dir := t.TempDir()
	return &installedServer{t: t, c: &Config{Data: filepath.Join(dir, "data"), Addr: "127.0.0.1:0", BackupDir: filepath.Join(dir, "backups"), BackupKeep: 2,
		Installed: true, ServerName: "OFFICE-PC", MaxUpload: 1 << 20}}
}

// start is what serve does before the first request.
func (s *installedServer) start() {
	s.t.Helper()
	a, err := StartApp(s.c)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := OfferSetup(a); err != nil {
		s.t.Fatal(err)
	}
	if err := a.StartLocal(); err != nil {
		s.t.Fatal(err)
	}
	s.a = a
	s.t.Cleanup(func() { a.DB.Close() })
}

func (s *installedServer) stop() { s.a.DB.Close() }

// code is what's in the code's file, or "" when there's none.
func (s *installedServer) code() string {
	b, err := os.ReadFile(filepath.Join(s.c.Data, "setup-code.txt"))
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func (s *installedServer) ask(method, path, token string, body any) (int, map[string]any) {
	s.t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	r.Host = "127.0.0.1:8099"
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	WebServer(s.a).Handler.ServeHTTP(w, r)
	var v map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	return w.Code, v
}

func (s *installedServer) firstAdmin(code string, more ...string) (int, map[string]any) {
	s.t.Helper()
	body := map[string]string{"name": "Pat Lee", "email": "pat@x.org", "password": "correct horse battery", "code": code}
	for i := 0; i < len(more); i += 2 {
		body[more[i]] = more[i+1]
	}
	return s.ask("POST", "/v1/setup", "", body)
}

func TestSetupCodeFile(t *testing.T) {
	s := newInstalled(t)
	s.start()
	first := s.code()
	if len(first) != 14 {
		t.Fatalf("the code's file has %q", first)
	}
	s.stop()
	s.start()
	code := s.code()
	if code == first {
		t.Fatal("the file has the code from the start before")
	}
	if status, _ := s.firstAdmin(first); status != http.StatusForbidden {
		t.Fatalf("the old code: %d", status)
	}
	if s.code() != code {
		t.Fatal("a wrong code changed the file")
	}
	if status, v := s.firstAdmin(code); status != http.StatusCreated {
		t.Fatalf("%d %v", status, v)
	}
	if s.code() != "" {
		t.Fatal("there's an account, and the code's file is still there")
	}
}

func TestSetupCodeFileGoesOnceThereIsAnAccount(t *testing.T) {
	s := newInstalled(t)
	s.start()
	old := s.code()
	if _, err := CLIAddUser(s.a, "pat@x.org", "Pat", "hash", true); err != nil {
		t.Fatal(err)
	}
	if s.code() != "" {
		t.Fatal("still there after `user add`")
	}
	s.stop()
	// As if it came back with an old copy of the folder.
	if err := os.WriteFile(filepath.Join(s.c.Data, "setup-code.txt"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s.start()
	if s.code() != "" {
		t.Fatal("still there after a start with an account")
	}
	if status, _ := s.firstAdmin(old); status != http.StatusConflict {
		t.Fatalf("the old code: %d", status)
	}
}

func TestSetupCodeFileAfterRestoringABackupWithAccounts(t *testing.T) {
	from := newInstalled(t)
	from.start()
	if _, err := CLIAddUser(from.a, "pat@x.org", "Pat", "hash", true); err != nil {
		t.Fatal(err)
	}
	backup, err := RunBackup(from.a)
	if err != nil {
		t.Fatal(err)
	}
	s := newInstalled(t)
	s.start()
	old := s.code()
	if _, err := StageRestore(s.c, backup); err != nil {
		t.Fatal(err)
	}
	s.stop()
	s.start()
	if s.code() != "" {
		t.Fatal("still there after the restore")
	}
	if status, _ := s.firstAdmin(old); status != http.StatusConflict {
		t.Fatalf("the old code: %d", status)
	}
}

func TestNoSetupCodeFileInDocker(t *testing.T) {
	s := newInstalled(t)
	s.c.Installed = false
	s.start()
	if s.code() != "" {
		t.Fatal("there's a file")
	}
	if _, v := s.ask("GET", "/v1/setup", "", nil); len(v) != 1 || v["needed"] != true {
		t.Fatalf("%v", v)
	}
	// It has no box for the name, so one that's sent isn't used.
	if status, _ := s.firstAdmin(s.a.setupCode, "server_name", "Grace Church"); status != http.StatusCreated {
		t.Fatal(status)
	}
	if s.a.local.set.Name != "OFFICE-PC" {
		t.Fatal(s.a.local.set.Name)
	}
}

func TestSetupNamesAnInstalledServer(t *testing.T) {
	s := newInstalled(t)
	s.start()
	if _, v := s.ask("GET", "/v1/setup", "", nil); v["needed"] != true || v["server_name"] != "OFFICE-PC" {
		t.Fatalf("%v", v)
	}
	if status, _ := s.firstAdmin(s.code(), "server_name", "Grace\nChurch"); status != http.StatusBadRequest {
		t.Fatal(status)
	}
	if s.code() == "" {
		t.Fatal("the code is gone, and there's no account")
	}
	status, v := s.firstAdmin(s.code(), "server_name", " Grace Church ")
	if status != http.StatusCreated {
		t.Fatalf("%d %v", status, v)
	}
	if _, v := s.ask("GET", "/v1/admin/local", v["token"].(string), nil); v["name"] != "Grace Church" || v["updated_by"] != "Pat Lee" {
		t.Fatalf("%v", v)
	}
	// The computer's name is only for whoever sets it up.
	if _, v := s.ask("GET", "/v1/setup", "", nil); len(v) != 1 || v["needed"] != false {
		t.Fatalf("%v", v)
	}
}

func TestAboutTheComputerIsForAdmins(t *testing.T) {
	s := newInstalled(t)
	s.start()
	const about = "/v1/admin/computer"
	if status, _ := s.ask("GET", about, "", nil); status != http.StatusUnauthorized {
		t.Fatal(status)
	}
	_, v := s.firstAdmin(s.code())
	status, got := s.ask("GET", about, v["token"].(string), nil)
	if status != http.StatusOK || got["installed"] != true {
		t.Fatalf("%d %v", status, got)
	}
	for _, note := range []string{"sleeps", "public_network"} {
		if _, ok := got[note].(bool); !ok || len(got) != 4 || got["name"] == "" {
			t.Fatalf("%v", got)
		}
	}
	s.a.Config.Installed = false // as in Docker
	if _, got := s.ask("GET", about, v["token"].(string), nil); got["installed"] != false || got["sleeps"] != false || got["public_network"] != false {
		t.Fatalf("%v", got)
	}
}
