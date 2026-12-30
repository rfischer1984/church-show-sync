package server

// A server that an installer put on this computer has other defaults than one in Docker. Commands
// in a terminal use them too, so `suite-sync backup` finds the same data. What makes a program the
// installed one is that this computer's service runs it (installedDefaults), so nothing has to be
// kept in step with that.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// installed is the defaults of an installed server.
type installed struct {
	data string
	addr string
	// name is what computers call the server until an admin names it.
	name string
}

// DataFolder is where the server's data is. SYNC_DATA says so, or else the installed server's
// default, or else it's the folder "data" here.
func DataFolder() string {
	if s := os.Getenv("SYNC_DATA"); strings.TrimSpace(s) != "" {
		return s
	}
	if d := installedDefaults(); d != nil {
		return d.data
	}
	return "data"
}

// checkInstalledFolder is an error when the installed server's folder isn't there. The server
// doesn't make it, because the installer also sets who can open it.
func checkInstalledFolder(data string) error {
	if _, err := os.Stat(data); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the server's data folder isn't there: %s. Run the installer again to make it, or put the folder back", data)
	}
	return nil
}
