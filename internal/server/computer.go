package server

// What an admin should know about the computer an installed server runs on: that it's set to sleep,
// and that Windows keeps other computers out because it takes the network for a public one. How it's
// found out is in computer_*.go.

import (
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"
)

// ComputerInfo says yes only to what's sure. With Docker it's all false.
type ComputerInfo struct {
	Installed bool `json:"installed"`
	// Name is what Church Show calls the server.
	Name string `json:"name"`
	// Sleeps: the computer goes to sleep by itself while it's plugged in.
	Sleeps bool `json:"sleeps"`
	// PublicNetwork: the church's network is public to Windows, and its firewall is on for those.
	PublicNetwork bool `json:"public_network"`
}

// computerTime is how long the page waits for Windows to answer.
const computerTime = 5 * time.Second

// computerLook has one look at a time, so ones that hang don't pile up.
var computerLook sync.Mutex

func adminComputer(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	info := ComputerInfo{Installed: a.Config.Installed}
	if info.Installed {
		info.Name = a.serverName()
		look := info
		found := make(chan ComputerInfo, 1)
		go func() {
			computerLook.Lock()
			defer computerLook.Unlock()
			guarded("looking at the computer's settings", func() {
				look.Sleeps = sure("whether this computer goes to sleep", computerSleeps)
				look.PublicNetwork = sure("whether the network is public", onlyPublicNetworks)
			})
			found <- look
		}()
		select {
		case info = <-found:
		case <-time.After(computerTime):
			slog.Warn("Windows didn't say how this computer is set up")
		}
	}
	writeJSON(w, http.StatusOK, info)
	return nil
}

// ownNetwork is a network that the page shows an address of.
type ownNetwork struct {
	// router: it has one, so it isn't one that a program made inside this computer.
	router bool
	public bool
}

// othersKeptOut: Windows takes every network that other computers could use for a public one. The
// ones with a router count, or all of them when none has one. Programs that make virtual computers
// or private tunnels add networks too, and those say nothing about the church's.
func othersKeptOut(networks []ownNetwork) bool {
	routed := slices.DeleteFunc(slices.Clone(networks), func(n ownNetwork) bool { return !n.router })
	if len(routed) > 0 {
		networks = routed
	}
	return len(networks) > 0 && !slices.ContainsFunc(networks, func(n ownNetwork) bool { return !n.public })
}

// sure is false when it can't be found out.
func sure(what string, look func() (bool, error)) bool {
	yes, err := look()
	if err != nil {
		slog.Warn("couldn't find out " + what + ": " + err.Error())
	}
	return yes && err == nil
}
