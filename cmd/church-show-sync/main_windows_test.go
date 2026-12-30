package main

import (
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"suitesync/internal/opener"
)

// The window needs what's in the .syso file, and tests of this folder have that too.
func TestWindowWithAButton(t *testing.T) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	find, send := user32.NewProc("FindWindowW"), user32.NewProc("PostMessageW")
	title, err := windows.UTF16PtrFromString("Church Show Sync")
	if err != nil {
		t.Fatal(err)
	}
	const (
		pressButton = 0x400 + 102 // TDM_CLICK_BUTTON, which the older kind of window doesn't know
		ours, close = 100, 8
	)
	for _, press := range []struct {
		button uintptr
		want   bool
	}{{ours, true}, {close, false}} {
		chose := make(chan bool, 1)
		go func() { chose <- opener.Screen().Say("The server isn't running", "It was stopped.", "Start it") }()
		for until := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if window, _, _ := find.Call(0, uintptr(unsafe.Pointer(title))); window != 0 {
				_, _, _ = send.Call(window, pressButton, press.button, 0)
			}
			select {
			case got := <-chose:
				if got != press.want {
					t.Fatalf("button %d: %v", press.button, got)
				}
			default:
				if time.Now().Before(until) {
					continue
				}
				t.Fatal("the window doesn't take its button")
			}
			break
		}
	}
}
