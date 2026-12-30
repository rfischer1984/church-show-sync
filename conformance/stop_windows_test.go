package conformance

import (
	"os/exec"
	"syscall"
)

const programEnding = ".exe"

var (
	createRemoteThread = syscall.NewLazyDLL("kernel32.dll").NewProc("CreateRemoteThread")
	ctrlRoutine        = syscall.NewLazyDLL("kernelbase.dll").NewProc("CtrlRoutine")
)

// interrupt asks a server to stop, as Ctrl-Break does. The usual call for that only reaches programs
// in the same console, and under Wine it doesn't reach a Go program at all. So this does what Windows
// itself does next: it starts a thread in the server that runs CtrlRoutine, which calls the
// program's own handlers. The function is at the same address in every program.
func interrupt(c *exec.Cmd) error {
	const mayStartThreads = 0x0002 | 0x0400 | 0x0008 | 0x0020 | 0x0010
	p, err := syscall.OpenProcess(mayStartThreads, false, uint32(c.Process.Pid))
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(p)
	if err := ctrlRoutine.Find(); err != nil {
		return err
	}
	thread, _, err := createRemoteThread.Call(uintptr(p), 0, 0, ctrlRoutine.Addr(), syscall.CTRL_BREAK_EVENT, 0, 0)
	if thread == 0 {
		return err
	}
	return syscall.CloseHandle(syscall.Handle(thread))
}
