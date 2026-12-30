package installation

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const (
	// ServiceName is the Windows service's name. The installer makes the service with it.
	ServiceName = "ChurchShowSync"
	// Title is its name for people, also in the event log and as the data folder's name.
	Title = "Church Show Sync"
)

// DataFolder is where an installed server's data is.
func DataFolder() string {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		base = os.Getenv("ProgramData")
	}
	return filepath.Join(base, Title)
}
