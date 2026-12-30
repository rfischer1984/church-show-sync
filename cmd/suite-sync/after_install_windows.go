package main

// What the installer can't do itself. It runs `suite-sync after-install` as the last step of every
// install, update and repair.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"suitesync/internal/installation"
	"suitesync/internal/server"
)

// startWait is how long the installer waits for the server, so the setup page opens on one that
// runs. An update that makes a Safety Copy of a large database takes longer, and goes on by itself.
const startWait = 45 * time.Second

func ranAfterInstall() bool {
	if !slices.Equal(os.Args[1:], []string{"after-install"}) {
		return false
	}
	if err := afterInstall(); err != nil {
		words := "Church Show Sync was installed, but it isn't running: " + err.Error()
		fmt.Fprintln(os.Stderr, words)
		tellWindows(eventNotStarted, words)
		os.Exit(1)
	}
	return true
}

func afterInstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("can't reach Windows's list of services: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(installation.ServiceName)
	if err != nil {
		return fmt.Errorf("the service isn't there: %w", err)
	}
	defer s.Close()
	settings := setService(s) // the server runs without them too
	account, _, _, err := windows.LookupSID("", `NT SERVICE\`+installation.ServiceName)
	if err != nil {
		return errors.Join(settings, fmt.Errorf("the service has no account: %w", err))
	}
	// Not SYNC_DATA: this has every right on the computer, and gives all that's in the folder to the
	// server.
	closed := server.CloseDataFolder(installation.DataFolder(), account)
	if errors.Is(closed, server.ErrNotOurFolder) {
		return errors.Join(settings, closed)
	}
	// Also after another error, such as one damaged file: the server looks for itself, and a church
	// shouldn't be without it for that.
	return errors.Join(settings, closed, start(s))
}

// setService sets what the installer's own table for services can't.
func setService(s *mgr.Service) error {
	restart := func(after time.Duration) mgr.RecoveryAction {
		return mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: after}
	}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{restart(5 * time.Second), restart(time.Minute), restart(5 * time.Minute)}, 24*60*60); err != nil {
		return fmt.Errorf("can't set that the service starts again after a crash: %w", err)
	}
	// Ending with an error counts too, as when the drive isn't there yet.
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("can't set that the service starts again after an error: %w", err)
	}
	// SERVICE_PRESHUTDOWN_INFO. Windows waits 10 seconds by default, which is just as long as the
	// server may take (serviceEndTime).
	wait := uint32((2 * serviceEndTime).Milliseconds())
	const preShutdownInfo = 7
	if err := windows.ChangeServiceConfig2(s.Handle, preShutdownInfo, (*byte)(unsafe.Pointer(&wait))); err != nil {
		return fmt.Errorf("can't set how long Windows waits for the service: %w", err)
	}
	return nil
}

func start(s *mgr.Service) error {
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("Windows can't start the service: %w", err)
	}
	for late := time.Now().Add(startWait); time.Now().Before(late); time.Sleep(200 * time.Millisecond) {
		now, err := s.Query()
		if err != nil {
			return err
		}
		switch now.State {
		case svc.Running:
			return nil
		case svc.Stopped:
			return errors.New("the service ended right after it started. The log in the data folder says why")
		}
	}
	return nil
}
