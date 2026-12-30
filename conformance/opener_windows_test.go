package conformance

// "Church Show Sync" in the Start menu (cmd/church-show-sync), with a real service. The test stands in
// for the screen. The administrator's part is the real program, started without Windows's question,
// because these tests run as an administrator already.

import (
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"suitesync/internal/opener"
)

// screen is what a person would have seen.
type screen struct {
	t       *testing.T
	program string
	decline bool // Windows's question
	press   bool // the window's button

	urls    []string
	windows []string
	asked   [][]string
}

// open does what the shortcut does.
func (s *screen) open() *screen {
	s.t.Helper()
	s.urls, s.windows, s.asked = nil, nil, nil
	opener.Open(opener.Desktop{
		Browse: func(url string) error { s.urls = append(s.urls, url); return nil },
		Say: func(title, text, button string) bool {
			s.windows = append(s.windows, title+": "+text)
			return button != "" && s.press
		},
		AsAdmin: func(args ...string) error {
			s.asked = append(s.asked, args)
			if s.decline {
				return opener.ErrDeclined
			}
			return exec.Command(s.program, args...).Run()
		},
	})
	return s
}

// saw checks how many addresses, windows and questions there were, and words in the last window.
func (s *screen) saw(urls, windows, asked int, words ...string) {
	s.t.Helper()
	if len(s.urls) != urls || len(s.windows) != windows || len(s.asked) != asked {
		s.t.Fatalf("addresses %v, windows %q, questions %v. Wanted %d, %d and %d", s.urls, s.windows, s.asked, urls, windows, asked)
	}
	for _, w := range words {
		if !strings.Contains(s.windows[len(s.windows)-1], w) {
			s.t.Fatalf("the window doesn't say %q: %q", w, s.windows)
		}
	}
}

// buildOpener gives the program. OPENER_BIN names one that's built already.
func buildOpener(t *testing.T) string {
	if have := os.Getenv("OPENER_BIN"); have != "" {
		return have
	}
	path := filepath.Join(t.TempDir(), "Church Show Sync.exe")
	if out, err := exec.Command("go", "build", "-ldflags", "-H windowsgui", "-o", path, "../cmd/church-show-sync").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return path
}

func TestStartMenu(t *testing.T) {
	s := newWindowsService(t)
	see := &screen{t: t, program: buildOpener(t)}
	codeFile := filepath.Join(s.data(), "setup-code.txt")

	// Somebody else's program waits on the server's port for whoever comes.
	s.settings("")
	fake, err := net.Listen("tcp", s.addr)
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan string, 100)
	go http.Serve(fake, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.URL.String()
		w.Write([]byte(`{"needed":true}`))
	}))
	see.open().saw(0, 1, 0, "The server isn't running")
	see.press = true
	see.open().saw(0, 2, 1, "The server didn't start", "using that port")
	fake.Close()
	if len(asked) > 0 {
		t.Fatalf("the other program was asked for %s", <-asked)
	}

	see.decline = true
	see.open().saw(0, 2, 1, "Only an administrator")
	if now, err := s.service.Query(); err != nil || now.State != svc.Stopped {
		t.Fatalf("%+v %v", now, err)
	}

	// Started from the window, and there's no account yet.
	see.decline = false
	see.open().saw(1, 1, 1)
	b, err := os.ReadFile(codeFile)
	if err != nil {
		t.Fatal(err)
	}
	code := strings.TrimSpace(string(b))
	eq(t, see.urls, []string{"http://" + s.addr + "/admin#setup=" + code})
	if strings.Contains(strings.Join(see.asked[0], " "), code) || strings.Contains(s.logged(), code) {
		t.Fatal("the code is on a command line or in the log")
	}
	t.Run("another person", func(t *testing.T) { s.anotherPerson(t, see, codeFile) })
	see.open().saw(1, 0, 1)
	see.decline = true
	see.open().saw(0, 1, 1, "Only an administrator")
	see.decline = false

	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	eq(t, s.call("GET", setupURL, "", nil).V, M{"needed": true, "server_name": name})
	first := firstAdmin("pat@x.org", code)
	// A page of another site that leads its name to this computer.
	req, err := http.NewRequest("GET", s.url(setupURL), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "church.example:8099"
	eq(t, send(req).V, M{"needed": true})
	first["server_name"] = "Grace Church"
	r := s.json("POST", setupURL, "", first)
	expect(t, r, 201, "make the first admin")
	if _, err := os.Stat(codeFile); !os.IsNotExist(err) {
		t.Fatalf("the code's file is still there: %v", err)
	}
	see.open().saw(1, 0, 0)
	eq(t, see.urls, []string{"http://" + s.addr + "/admin"})

	// What the service's own account can find out about this computer.
	token := get(r.V, "token").(string)
	eq(t, get(s.call("GET", localURL, token, nil).V, "name"), "Grace Church")
	about := s.call("GET", "/v1/admin/computer", token, nil)
	eq(t, get(about.V, "installed"), true)
	t.Logf("the computer: %s", about.Bytes)
	if log := s.logged(); !underWine() && (strings.Contains(log, "couldn't find out") || strings.Contains(log, "didn't say how this computer")) {
		t.Fatalf("the service's account can't read something: %s", log)
	}
	s.end()
}

// anotherPerson uses the computer without administrator rights, while the server has no accounts.
func (s *windowsService) anotherPerson(t *testing.T, see *screen, codeFile string) {
	if underWine() {
		t.Skip("Wine has no other people")
	}
	const name, password = "csstest", "Kq7-win-Lamp42"
	if out, err := exec.Command("net", "user", name, password, "/add").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	defer exec.Command("net", "user", name, "/delete").Run()

	advapi32 := windows.NewLazySystemDLL("advapi32.dll")
	who, err1 := windows.UTF16PtrFromString(name)
	where, err2 := windows.UTF16PtrFromString(".")
	word, err3 := windows.UTF16PtrFromString(password)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	var token windows.Token
	const interactive, usual = 2, 0
	if ok, _, err := advapi32.NewProc("LogonUserW").Call(uintptr(unsafe.Pointer(who)), uintptr(unsafe.Pointer(where)), uintptr(unsafe.Pointer(word)),
		interactive, usual, uintptr(unsafe.Pointer(&token))); ok == 0 {
		t.Fatal(err)
	}
	defer token.Close()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if ok, _, err := advapi32.NewProc("ImpersonateLoggedOnUser").Call(uintptr(token)); ok == 0 {
		t.Fatal(err)
	}
	_, codeErr := os.ReadFile(codeFile)
	_, logErr := os.ReadFile(filepath.Join(s.data(), "logs", "server.log"))
	see.decline = true
	see.open()
	see.decline = false
	if err := windows.RevertToSelf(); err != nil {
		panic(err) // this thread would go on as the other person
	}
	if !os.IsPermission(codeErr) || !os.IsPermission(logErr) {
		t.Fatalf("another person could open the code's file (%v) or the log (%v)", codeErr, logErr)
	}
	// They can still see that the server runs, and that it needs an administrator.
	see.saw(0, 1, 1, "This server isn't set up yet")
}

func TestOpenerHasItsIconAndManifest(t *testing.T) {
	path, err := windows.UTF16PtrFromString(buildOpener(t))
	if err != nil {
		t.Fatal(err)
	}
	const asData = 2 // LOAD_LIBRARY_AS_DATAFILE
	h, err := windows.LoadLibraryEx(windows.UTF16PtrToString(path), 0, asData)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.FreeLibrary(h)
	for _, kind := range []windows.ResourceID{windows.RT_GROUP_ICON, windows.RT_ICON, windows.RT_MANIFEST} {
		found, err := windows.FindResource(h, windows.ResourceID(1), kind)
		if err != nil {
			t.Fatalf("%v: %v", kind, err)
		}
		b, err := windows.LoadResourceData(h, found)
		if err != nil || len(b) < 100 {
			t.Fatalf("%v: %d bytes, %v", kind, len(b), err)
		}
		if kind == windows.RT_MANIFEST && !strings.Contains(string(b), "asInvoker") {
			t.Fatalf("the manifest: %s", b)
		}
	}
}

// With no server installed there's only a window.
func TestStartMenuWithoutTheServer(t *testing.T) {
	if _, err := os.Stat(filepath.Join(os.Getenv("ProgramData"), "Church Show Sync")); err == nil {
		t.Skip("this computer has the server")
	}
	see := &screen{t: t}
	began := time.Now()
	see.open().saw(0, 1, 0, "Run the installer again")
	if d := time.Since(began); d > 5*time.Second {
		t.Fatalf("it took %v", d)
	}
}
