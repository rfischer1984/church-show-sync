package server

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Whatever this computer's settings are, Windows has to say. The service's own account is tried in
// conformance/service_windows_test.go.
func TestWindowsSaysHowTheComputerIsSetUp(t *testing.T) {
	if windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil {
		t.Skip("Wine has no power plans")
	}
	sleeps, err := computerSleeps()
	if err != nil {
		t.Error(err)
	}
	public, err := onlyPublicNetworks()
	if err != nil {
		t.Error(err)
	}
	n, others, err := connectedNetworks()
	if err != nil {
		t.Error(err)
	}
	t.Logf("sleeps: %v. Only public networks: %v (%d public, %d others)", sleeps, public, n, others)
}

func TestSecondCopyOnADriveTheServerCantSee(t *testing.T) {
	all, err := windows.GetLogicalDrives()
	if err != nil {
		t.Fatal(err)
	}
	for letter := 'D'; letter <= 'Z'; letter++ {
		if all&(1<<(letter-'A')) != 0 {
			continue
		}
		err := checkSecondFolder(&Config{Data: t.TempDir()}, string(letter)+`:\Backups`)
		if err == nil || !strings.Contains(err.Error(), "sees no drive "+string(letter)+":") || !strings.Contains(err.Error(), `\\server\share`) {
			t.Fatal(err)
		}
		return
	}
	t.Skip("every letter has a drive")
}
