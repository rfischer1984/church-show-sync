package main

// Running as a Windows service. Windows starts the program, and there's no window: the log goes to
// a file in the data folder, and what stops the server from starting also goes to the event log.

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"

	"suitesync/internal/server"
)

const (
	// serviceEndTime is how long stopping may take, as with Docker. What's unfinished then was never
	// answered, so computers send it again.
	serviceEndTime = 10 * time.Second
	// statusTime is how often Windows hears that starting or stopping goes on, and statusHint is how
	// long it's told to wait for the next time.
	statusTime = time.Second
	statusHint = 10 * time.Second
)

// Numbers in the event log.
const (
	eventNotStarted = 1
	eventStopped    = 2
)

// ranAsService runs the server and returns true when Windows started this program as a service.
func ranAsService() bool {
	if !slices.Equal(os.Args[1:], []string{"serve"}) || !startedByWindows() {
		return false
	}
	if err := svc.Run(server.ServiceName, service{serveAsService}); err != nil {
		tellWindows(eventNotStarted, "Church Show Sync couldn't run as a service: "+err.Error())
		os.Exit(1)
	}
	return true
}

// startedByWindows: services.exe started this program, and it starts nothing but services.
// svc.IsWindowsService asks for its session too, which is another one under Wine.
func startedByWindows() bool {
	all, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(all)
	parent := uint32(os.Getppid())
	p := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(all, &p); err == nil; err = windows.Process32Next(all, &p) {
		if p.ProcessID == parent {
			return strings.EqualFold(windows.UTF16ToString(p.ExeFile[:]), "services.exe")
		}
	}
	return false
}

// service is what Windows starts and stops. run is serve, with the settings found first.
type service struct {
	run func(ready func() (stop <-chan struct{})) error
}

func (s service) Execute(_ []string, asked <-chan svc.ChangeRequest, say chan<- svc.Status) (specific bool, code uint32) {
	up, stop, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- s.run(func() <-chan struct{} { close(up); return stop })
	}()
	going := time.NewTicker(statusTime)
	defer going.Stop()
	var late <-chan time.Time // once it's stopping
	started := false
	now := svc.Status{State: svc.StartPending, WaitHint: uint32(statusHint.Milliseconds())}
	say <- now
	for {
		select {
		case <-up:
			up, started = nil, true
			now = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPreShutdown}
		case c := <-asked:
			if ends := c.Cmd == svc.Stop || c.Cmd == svc.Shutdown || c.Cmd == svc.PreShutdown; ends && started && late == nil {
				slog.Info("Windows asked the server to stop")
				close(stop)
				late = time.After(serviceEndTime)
				now = svc.Status{State: svc.StopPending, WaitHint: uint32(statusHint.Milliseconds())}
			}
		case <-going.C:
			if now.State == svc.Running {
				continue
			}
			now.CheckPoint++
		case err := <-done:
			if err == nil {
				slog.Info("the server stopped")
				return false, 0
			}
			event, words := uint32(eventNotStarted), "Church Show Sync didn't start: "
			select {
			case <-up:
				started = true // and ended before Windows heard of it
			default:
			}
			if started {
				event, words = eventStopped, "Church Show Sync stopped: "
			}
			slog.Error(words + err.Error())
			tellWindows(event, words+err.Error())
			return true, 1
		case <-late:
			slog.Warn("the server stopped before everything was finished. Computers will send the rest again")
			return false, 0
		}
		say <- now
	}
}

func serveAsService(ready func() (stop <-chan struct{})) error {
	data := server.DataFolder()
	notes, refused := server.CheckDataFolder(data)
	if _, err := os.Stat(data); err != nil || errors.Is(refused, server.ErrNotOurFolder) {
		return refused // there's no folder for a log
	}
	log, err := server.OpenLogFile(data)
	if err != nil {
		if refused != nil {
			return refused
		}
		return fmt.Errorf("can't write the log: %w", err)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if refused != nil {
		return refused
	}
	for _, note := range notes {
		slog.Warn(note)
	}
	keepCrashes(filepath.Join(filepath.Dir(log.Path()), "crash.log"))
	config, err := server.ConfigFromEnv()
	if err != nil {
		return err
	}
	return serve(config, ready)
}

// keepCrashes writes what Go says about a crash to a file, because a service has nowhere to print it.
// It has one of its own: this one stays open, so it couldn't be renamed as the log is.
func keepCrashes(path string) {
	how := os.O_CREATE | os.O_APPEND | os.O_WRONLY
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		how |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, how, 0o600)
	if err != nil {
		slog.Warn("couldn't open the file for crashes: " + err.Error())
		return
	}
	defer f.Close()
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		slog.Warn("couldn't use the file for crashes: " + err.Error())
	}
}

// tellWindows writes to Windows's own event log, where people look when a service doesn't start.
func tellWindows(event uint32, words string) {
	l, err := eventlog.Open(server.ServiceTitle)
	if err != nil {
		return
	}
	defer l.Close()
	_ = l.Error(event, words)
}
