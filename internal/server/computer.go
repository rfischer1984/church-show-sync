package server

// What an admin should know about the computer an installed server runs on: that it's set to sleep,
// and that Windows keeps other computers out because it takes the network for a public one. How it's
// found out is in computer_*.go.

import (
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// ComputerInfo says yes only to what's sure. With Docker it's all false.
type ComputerInfo struct {
	Installed bool `json:"installed"`
	// Sleeps: the computer goes to sleep by itself while it's plugged in.
	Sleeps bool `json:"sleeps"`
	// PublicNetwork: every network it's on is public to Windows, and its firewall is on for those.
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
		found := make(chan ComputerInfo, 1)
		go func() {
			look := ComputerInfo{Installed: true}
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

// sure is false when it can't be found out.
func sure(what string, look func() (bool, error)) bool {
	yes, err := look()
	if err != nil {
		slog.Warn("couldn't find out " + what + ": " + err.Error())
	}
	return yes && err == nil
}
