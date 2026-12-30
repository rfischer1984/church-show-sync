package main

import (
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"
)

// started runs a service whose server is run, until Windows would see it running.
func started(t *testing.T, run func(ready func() <-chan struct{}) error) (ask chan svc.ChangeRequest, said chan svc.Status, code chan uint32) {
	t.Helper()
	ask, said, code = make(chan svc.ChangeRequest), make(chan svc.Status, 100), make(chan uint32, 1)
	go func() {
		_, c := service{run}.Execute(nil, ask, said)
		code <- c
	}()
	if now := <-said; now.State != svc.StartPending || now.Accepts != 0 || now.WaitHint == 0 {
		t.Fatalf("first it's starting: %+v", now)
	}
	return ask, said, code
}

func TestWindowsAsksTheServiceToStop(t *testing.T) {
	for _, how := range []svc.Cmd{svc.Stop, svc.Shutdown, svc.PreShutdown} {
		finish := make(chan struct{})
		ask, said, code := started(t, func(ready func() <-chan struct{}) error {
			<-ready()
			<-finish
			return nil
		})
		if now := <-said; now.State != svc.Running || now.Accepts != svc.AcceptStop|svc.AcceptShutdown|svc.AcceptPreShutdown {
			t.Fatalf("%v: running: %+v", how, now)
		}
		ask <- svc.ChangeRequest{Cmd: svc.Interrogate}
		if now := <-said; now.State != svc.Running {
			t.Fatalf("%v: asked how it is: %+v", how, now)
		}
		ask <- svc.ChangeRequest{Cmd: how}
		for n := range uint32(3) { // while an upload finishes
			if now := <-said; now.State != svc.StopPending || now.CheckPoint != n || now.WaitHint <= uint32(statusTime.Milliseconds()) {
				t.Fatalf("%v: stopping: %+v", how, now)
			}
		}
		close(finish)
		if c := <-code; c != 0 {
			t.Fatalf("%v: ended with %d", how, c)
		}
	}
}

func TestServiceThatEndsByItself(t *testing.T) {
	for _, up := range []bool{false, true} {
		_, _, code := started(t, func(ready func() <-chan struct{}) error {
			if up {
				ready()
			}
			return errors.New("no")
		})
		select {
		case c := <-code:
			if c == 0 {
				t.Fatal("Windows would think that all is well, and not start it again")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("it's still there")
		}
	}
}
