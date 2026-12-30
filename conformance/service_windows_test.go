package conformance

// The server as a Windows service, installed as the installer does it, with its data in
// C:\ProgramData\Church Show Sync. It needs an administrator, and a computer without the real one.

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	serviceName    = "ChurchShowSync"
	serviceAccount = `NT SERVICE\` + serviceName
)

// underWine: Wine has no accounts for services, so they run as the person who started it. It can't
// keep a list of who may open a folder either. Start its wineserver with umask 077, and new folders
// are closed to others.
func underWine() bool {
	return windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil
}

// windowsService is a T whose server Windows runs.
type windowsService struct {
	*T
	service *mgr.Service
}

func newWindowsService(t *testing.T) *windowsService {
	m, err := mgr.Connect()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Skip("needs an administrator")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Disconnect() })
	if s, err := m.OpenService(serviceName); err == nil {
		s.Close()
		t.Skip("this computer has the service already")
	}
	s := &windowsService{T: &T{t: t, dir: t.TempDir(), log: &logText{}}}
	if err := os.Mkdir(s.data(), 0o755); err != nil {
		t.Skip("this computer has the server's data folder already: ", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(s.data()); err != nil {
			t.Error(err)
		}
	})

	// The service's account can't open a person's own folders, so it gets a copy of the program.
	program := s.program()
	b, err := os.ReadFile(serverBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Dir(program), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, b, 0o755); err != nil {
		t.Fatal(err)
	}
	config := mgr.Config{DisplayName: "Church Show Sync (test)"}
	if !underWine() {
		config.ServiceStartName, config.SidType = serviceAccount, windows.SERVICE_SID_TYPE_UNRESTRICTED
	}
	if s.service, err = m.CreateService(serviceName, program, config, "serve"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.end()
		if err := s.service.Delete(); err != nil {
			t.Error(err)
		}
		s.service.Close()
	})
	s.mayOpen(filepath.Dir(program), "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;GRGX;;;WD)")
	s.closed("")
	return s
}

func (s *windowsService) data() string {
	return filepath.Join(os.Getenv("ProgramData"), "Church Show Sync")
}

func (s *windowsService) program() string {
	return filepath.Join(s.dir, "program", "suite-sync.exe")
}

// mayOpen sets who may open a path, and what's in it, as Windows writes such a list (SDDL).
func (s *windowsService) mayOpen(path, list string) {
	s.t.Helper()
	sd, err := windows.SecurityDescriptorFromString("O:BA" + list)
	if err != nil {
		s.t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		s.t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		s.t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, acl, nil); err != nil {
		s.t.Fatal(err)
	}
}

// closed gives the data folder the list the installer gives it, and more.
func (s *windowsService) closed(more string) {
	s.t.Helper()
	if underWine() {
		return
	}
	sid, _, _, err := windows.LookupSID("", serviceAccount)
	if err != nil {
		s.t.Fatal(err)
	}
	s.mayOpen(s.data(), "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;"+sid.String()+")"+more)
}

// settings writes server.env. The ports are free ones, and the rest is as an installer leaves it.
func (s *windowsService) settings(more string) {
	s.t.Helper()
	s.addr = freePort(s.t)
	text := "SYNC_ADDR=" + s.addr + "\nSYNC_LOCAL_LISTEN=" + freePort(s.t) + "\nSYNC_LOCAL_ANNOUNCE_TO=127.0.0.1:9\nSYNC_UPDATE_CHECK=0\n" + more
	if err := os.WriteFile(filepath.Join(s.data(), "server.env"), []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// begin starts the service and waits until it runs, or gives how it ended.
func (s *windowsService) begin() svc.Status {
	s.t.Helper()
	if err := s.service.Start(); err != nil {
		s.t.Fatal(err)
	}
	return s.waitFor(func(now svc.Status) bool { return now.State == svc.Running || now.State == svc.Stopped })
}

func (s *windowsService) waitFor(done func(svc.Status) bool) svc.Status {
	s.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		now, err := s.service.Query()
		if err != nil {
			s.t.Fatal(err)
		}
		if done(now) {
			return now
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the service is %+v. Its log: %s", now, s.logged())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *windowsService) running() {
	s.t.Helper()
	s.settings("")
	if now := s.begin(); now.State != svc.Running {
		s.t.Fatalf("the service didn't start: %+v. Its log: %s", now, s.logged())
	}
	expect(s.t, s.call("GET", "/health", "", nil), 200, "health")
}

// refused starts the service, which must end by itself, and gives its newest line in the log.
func (s *windowsService) refused() string {
	s.t.Helper()
	now := s.begin()
	if now.State != svc.Stopped || now.ServiceSpecificExitCode != 1 {
		s.t.Fatalf("the service should have ended with an error: %+v. Its log: %s", now, s.logged())
	}
	lines := strings.Split(strings.TrimSpace(s.logged()), "\n")
	return lines[len(lines)-1]
}

func (s *windowsService) end() svc.Status {
	s.t.Helper()
	if _, err := s.service.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) &&
		!errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) { // it's stopping already
		s.t.Error(err)
	}
	return s.waitFor(func(now svc.Status) bool { return now.State == svc.Stopped })
}

func (s *windowsService) logged() string {
	b, _ := os.ReadFile(filepath.Join(s.data(), "logs", "server.log"))
	return string(b)
}

// in makes the helpers report to a subtest while it runs.
func (s *windowsService) in(t *testing.T) {
	was := s.t
	s.t = t
	t.Cleanup(func() { s.t = was })
}

func TestWindowsService(t *testing.T) {
	s := newWindowsService(t)
	s.running()
	if log := s.logged(); !strings.Contains(log, "listening on "+s.addr) || !strings.Contains(log, "Setup Code") {
		t.Fatalf("the log: %s", log)
	}
	// This program is the service's, so a command in a terminal finds the same data.
	if out, err := s.command(PW, "user", "add", "pat@x.org", "Pat Lee", "--admin", "--password-stdin"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	pat := s.login("pat@x.org", "churchshow", "PC")
	code, hash := s.upload(pat, []byte("a picture"))
	eq(t, code, 201)

	t.Run("stopping in the middle of an upload", func(t *testing.T) {
		s.in(t)
		// This one can still finish, and its answer counts.
		late := []byte("a late picture")
		sent, answer := s.slowUpload(pat, late)
		began := time.Now()
		if _, err := s.service.Control(svc.Stop); err != nil {
			t.Fatal(err)
		}
		if now := s.waitFor(func(now svc.Status) bool { return now.State != svc.Running }); now.State != svc.StopPending {
			t.Fatalf("it didn't wait for the upload: %+v", now)
		}
		time.Sleep(2 * time.Second)
		sent.Write(late[1:])
		sent.Close()
		eq(t, (<-answer).Code, 201)
		eq(t, s.end().Win32ExitCode, 0)
		if took := time.Since(began); took > 8*time.Second {
			t.Fatalf("stopping took %v after the upload was done", took)
		}

		s.running()
		for h, want := range map[string]string{hash: "a picture", hexSha(late): string(late)} {
			eq(t, string(s.call("GET", "/v1/blobs/"+h, pat, nil).Bytes), want)
		}
	})

	t.Run("an upload that never ends", func(t *testing.T) {
		s.in(t)
		sent, answer := s.slowUpload(pat, []byte("never finished"))
		began := time.Now()
		eq(t, s.end().Win32ExitCode, 0, "it isn't a crash")
		if took := time.Since(began); took < 9*time.Second || took > 15*time.Second {
			t.Fatalf("stopping took %v", took)
		}
		sent.Close()
		<-answer
		s.running()
		eq(t, s.call("GET", "/v1/me", pat, nil).Code, 200)
		s.end()
	})

	t.Run("a command in a terminal", func(t *testing.T) {
		s.in(t)
		out, err := s.command("", "backup")
		if err != nil || !strings.Contains(out, "Saved "+filepath.Join(s.data(), "backups")) {
			t.Fatalf("%v: %s", err, out)
		}
		away := s.data() + " away"
		if err := os.Rename(s.data(), away); err != nil {
			t.Fatal(err)
		}
		out, err = s.command("", "user", "list")
		if _, there := os.Stat(s.data()); there == nil {
			t.Error("the command made the folder, and everybody can open it")
		} else if err := os.Rename(away, s.data()); err != nil {
			t.Fatal(err)
		}
		if err == nil || !strings.Contains(out, "isn't there: "+s.data()) || !strings.Contains(out, "Run the installer again") {
			t.Fatalf("%v: %s", err, out)
		}
	})

	t.Run("a bad line in server.env", func(t *testing.T) {
		s.in(t)
		s.settings("nonsense\n")
		if said := s.refused(); !strings.Contains(said, "line 5 must be like") {
			t.Fatalf("the log: %s", said)
		}
	})

	t.Run("a data folder that others can open", func(t *testing.T) {
		s.in(t)
		s.running()
		s.end()
		if underWine() {
			t.Skip("Wine keeps no list of who may open a folder")
		}
		s.closed("(A;OICI;GR;;;BU)") // the computer's users
		if said := s.refused(); !strings.Contains(said, "can open "+strings.ReplaceAll(s.data(), `\`, `\\`)) {
			t.Fatalf("the log: %s", said)
		}
		event, err := exec.Command("wevtutil", "qe", "Application", "/c:1", "/rd:true", "/f:xml", "/q:*[System[Provider[@Name='Church Show Sync']]]").CombinedOutput()
		if err != nil || !strings.Contains(string(event), "Run the installer again") {
			t.Fatalf("Windows's event log: %v: %s", err, event)
		}
		// A file that was moved here with its own list: when the server may, it closes the file itself.
		s.closed("")
		const everybody = "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;GR;;;WD)"
		sid, _, _, err := windows.LookupSID("", serviceAccount)
		if err != nil {
			t.Fatal(err)
		}
		db, notes := filepath.Join(s.data(), "sync.sqlite"), filepath.Join(s.data(), "notes.txt")
		if err := os.WriteFile(notes, []byte("somebody's"), 0o600); err != nil {
			t.Fatal(err)
		}
		s.mayOpen(db, everybody)
		if said := s.refused(); !strings.Contains(said, "sync.sqlite") || !strings.Contains(said, "Repair") {
			t.Fatalf("the log: %s", said)
		}
		s.mayOpen(notes, everybody) // not the server's, so that's no reason not to start
		s.mayOpen(db, everybody+"(A;;FA;;;"+sid.String()+")")
		s.running()
		s.end()
		if list := rights(t, db); strings.Contains(list, ";WD)") || !strings.Contains(s.logged(), "could open") {
			t.Fatalf("%s. The log: %s", list, s.logged())
		}
		// What the installer does repairs all of it, also deeper.
		deep := filepath.Join(s.data(), "blobs")
		s.mayOpen(deep, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;GR;;;WD)")
		s.mayOpen(db, everybody)
		s.closed("(A;OICI;GR;;;BU)")
		if out, err := s.command("", "after-install"); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		expect(t, s.call("GET", "/health", "", nil), 200, "the installer starts it")
		s.end()
		for _, path := range []string{s.data(), db, deep, notes} {
			if list := rights(t, path); strings.Contains(list, ";WD)") || strings.Contains(list, ";BU)") {
				t.Errorf("%s: %s", path, list)
			}
		}
		_ = filepath.WalkDir(deep, func(path string, _ os.DirEntry, err error) error {
			if err != nil {
				t.Error(err)
			} else if list := rights(t, path); strings.Contains(list, ";WD)") {
				t.Errorf("%s: %s", path, list)
			}
			return nil
		})
	})

	t.Run("a link in the data folder's place", func(t *testing.T) {
		s.in(t)
		s.end()
		away, target := s.data()+" away", filepath.Join(s.dir, "somebody's")
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(s.data(), away); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", s.data(), target).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		defer func() {
			if err := errors.Join(os.Remove(s.data()), os.Rename(away, s.data())); err != nil {
				t.Fatal(err)
			}
		}()
		before := rights(t, target)
		if out, err := s.command("", "after-install"); err == nil || !strings.Contains(out, "isn't an ordinary folder") {
			t.Fatalf("%v: %s", err, out)
		}
		if now := s.begin(); now.State != svc.Stopped {
			t.Fatalf("the service uses it: %+v", now)
		}
		left, err := os.ReadDir(target)
		if err != nil || len(left) != 0 || rights(t, target) != before {
			t.Fatalf("something was changed there: %v, %v", left, err)
		}
	})
}

func rights(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

// command runs a command of the installed program, as a person in a terminal does.
func (s *windowsService) command(stdin string, args ...string) (string, error) {
	c := exec.Command(s.program(), args...)
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SYNC_") {
			c.Env = append(c.Env, v)
		}
	}
	c.Stdin = strings.NewReader(stdin)
	out, err := c.CombinedOutput()
	return string(out), err
}

// slowUpload starts an upload and sends its first byte. The rest goes through sent.
func (s *windowsService) slowUpload(token string, b []byte) (sent *io.PipeWriter, answer chan Res) {
	s.t.Helper()
	body, sent := io.Pipe()
	req, err := http.NewRequest("PUT", s.url("/v1/blobs/"+hexSha(b)), body)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("authorization", "Bearer "+token)
	req.ContentLength = int64(len(b))
	answer = make(chan Res, 1)
	go func() { answer <- send(req) }()
	if _, err := io.Copy(sent, bytes.NewReader(b[:1])); err != nil {
		s.t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // until the server has it
	return sent, answer
}
