//go:build !windows

package conformance

import (
	"os"
	"os/exec"
)

const programEnding = ""

// interrupt asks a server to stop, as Ctrl-C does.
func interrupt(c *exec.Cmd) error { return c.Process.Signal(os.Interrupt) }
