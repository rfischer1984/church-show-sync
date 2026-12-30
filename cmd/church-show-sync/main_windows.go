// Command church-show-sync is "Church Show Sync" in the Windows Start menu: it opens the server's
// admin page in the browser (internal/opener). It's a program of its own because one for the
// terminal, as suite-sync is, always opens a black window. Build it with -ldflags "-H windowsgui".
//
// rsrc_windows_amd64.syso has its icon and its manifest. tools/windows-resources makes it.
package main

import (
	"os"
	"runtime"

	"golang.org/x/sys/windows"

	"suitesync/internal/opener"
)

func main() {
	runtime.LockOSThread()
	// Windows's shell wants this before it opens something.
	_ = windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if is, err := opener.AdminPart(os.Args[1:]); is {
		if err != nil {
			os.Exit(1) // the part that asked says that something went wrong
		}
		return
	}
	screen := opener.Screen()
	if opener.HasBothRights() {
		screen.Say("Open this without Run as administrator", "The browser would get an administrator's rights too. Open Church Show Sync from the Start menu in the usual way. Windows asks for permission when it's needed.", "")
		return
	}
	opener.Open(screen)
}
