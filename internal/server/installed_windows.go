package server

import (
	"os"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"suitesync/internal/installation"
)

const (
	ServiceName  = installation.ServiceName
	ServiceTitle = installation.Title
)

// installedDefaults is nil unless this computer's service runs this program.
func installedDefaults() *installed {
	if !isServiceProgram() {
		return nil
	}
	d := &installed{data: installation.DataFolder(), addr: "127.0.0.1:8099"}
	d.name, _ = os.Hostname()
	return d
}

// isServiceProgram reads the service's command from the registry, because anybody may do that. The
// service manager doesn't let everyone ask.
func isServiceProgram() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+ServiceName, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	command, kind, err := k.GetStringValue("ImagePath")
	if err != nil {
		return false
	}
	if kind == registry.EXPAND_SZ {
		if command, err = registry.ExpandString(command); err != nil {
			return false
		}
	}
	args, err := windows.DecomposeCommandLine(command)
	if err != nil || len(args) == 0 {
		return false
	}
	own, err := os.Executable()
	if err != nil {
		return false
	}
	is, err := os.Stat(own)
	if err != nil {
		return false
	}
	service, err := os.Stat(args[0])
	return err == nil && os.SameFile(is, service)
}
