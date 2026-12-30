// Package opener is what "Church Show Sync" in the Start menu does on a computer with an installed
// server: it opens the admin page in the browser. While the server has no accounts, it opens the
// setup page with the Setup Code. If the server isn't running, it says so and can start it.
//
// Whoever opens it may have no rights on this computer. What needs an administrator is done by the
// same program, started again after Windows asked for permission (admin_windows.go). That part never
// opens the browser, because the browser would then have an administrator's rights too.
//
// Anyone who uses the computer can run a program of their own on the server's port while the server
// isn't running. So a page is only opened when the service itself answers (server_windows.go).
package opener

import (
	"errors"
	"fmt"
	"net/netip"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"suitesync/internal/installation"
)

// Desktop is what the program does to the person's screen.
type Desktop struct {
	// Browse opens an address in the person's own browser.
	Browse func(url string) error
	// Say shows a window and returns when it's closed. With a button, it's true if that was chosen.
	Say func(title, text, button string) bool
	// AsAdmin runs this program again with these arguments, as an administrator, and waits for it.
	// It gives ErrDeclined when nobody gave permission.
	AsAdmin func(args ...string) error
}

// ErrDeclined: nobody gave permission when Windows asked.
var ErrDeclined = errors.New("nobody gave permission")

const (
	// startingTime is how long to wait, without a window, for a server that's starting or stopping.
	startingTime = 30 * time.Second
	startIt      = "Start it"
)

// Open does what the Start menu's shortcut is for.
func Open(d Desktop) {
	now, err := settled(startingTime)
	switch {
	case errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		d.Say("The server isn't installed properly", "Windows doesn't know the server's service. Run the installer again. Your church's data stays.", "")
		return
	case err != nil:
		d.Say("Windows didn't say whether the server is running", "Restart the computer and try again. ("+err.Error()+")", "")
		return
	case now.State == svc.StartPending:
		d.Say("The server is still starting", "After an update this can take some minutes. Open Church Show Sync again in a moment.", "")
		return
	case now.State != svc.Running:
		if !d.Say("The server isn't running", whyStopped(now)+" Until it runs, no computer can sync. Windows asks for an administrator's permission to start it.", startIt) {
			return
		}
		d.withAdmin(true)
		return
	}
	s, err := findServer(now.ProcessId)
	if err != nil {
		d.notAnswering(err)
		return
	}
	if s.needed {
		d.withAdmin(false)
		return
	}
	d.browse(s.at, "")
}

func whyStopped(now svc.Status) string {
	if now.Win32ExitCode != 0 && now.Win32ExitCode != uint32(windows.ERROR_SERVICE_NEVER_STARTED) {
		return "It stopped because of a problem."
	}
	return "It was stopped, or it hasn't started since the computer did."
}

func (d Desktop) notAnswering(err error) {
	d.Say("The server doesn't answer", "It's running, but its page can't be opened. Restart the computer and try again. ("+err.Error()+")", "")
}

// withAdmin has the administrator's part start the server, if it should, and get the Setup Code, if
// there is one. Then it opens the page.
func (d Desktop) withAdmin(start bool) {
	got, err := d.ask(start)
	switch {
	case errors.Is(err, ErrDeclined) && start:
		d.Say("The server isn't running", "Only an administrator of this computer can start it. Open Church Show Sync again and give permission when Windows asks.", "")
		return
	case errors.Is(err, ErrDeclined):
		d.Say("This server isn't set up yet", "Only an administrator of this computer can set it up, so that nobody else can make themselves the first admin. Open Church Show Sync again and give permission when Windows asks.", "")
		return
	case err != nil:
		d.Say("That didn't work", "Restart the computer and try again. ("+err.Error()+")", "")
		return
	case got.Problem != "":
		title := "This server can't be set up yet"
		if start {
			title = "The server didn't start"
		}
		d.Say(title, got.Problem, "")
		return
	}
	// Looked at once more, right before the page opens.
	now, err := serviceNow()
	if err == nil && now.State != svc.Running {
		err = errors.New("it stopped again")
	}
	var s server
	if err == nil {
		s, err = findServer(now.ProcessId)
	}
	if err != nil {
		d.notAnswering(err)
		return
	}
	d.browse(s.at, got.Code)
}

func (d Desktop) browse(at netip.AddrPort, code string) {
	url := "http://" + at.String() + "/admin"
	if code != "" {
		url += "#setup=" + code // the part that browsers don't send
	}
	if err := d.Browse(url); err != nil {
		// Without the code, because people photograph what's on their screen.
		d.Say("The browser didn't open", fmt.Sprintf("Open http://%s/admin in a browser on this computer. (%v)", at, err), "")
	}
}

// ------------------------------------------------------------------ the service

// serviceNow asks Windows how the service is. Anyone who's signed in at the computer may ask that.
func serviceNow() (svc.Status, error) {
	s, err := openService(windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return svc.Status{}, err
	}
	defer windows.CloseServiceHandle(s)
	return statusOf(s)
}

func openService(access uint32) (windows.Handle, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(m)
	name, err := windows.UTF16PtrFromString(installation.ServiceName)
	if err != nil {
		return 0, err
	}
	return windows.OpenService(m, name, access)
}

// settled waits while the service is starting or stopping, for at most this long.
func settled(most time.Duration) (svc.Status, error) {
	for until := time.Now().Add(most); ; time.Sleep(200 * time.Millisecond) {
		now, err := serviceNow()
		if err != nil || now.State != svc.StartPending && now.State != svc.StopPending || time.Now().After(until) {
			return now, err
		}
	}
}
