package opener

// The real screen: the browser, windows, and Windows's question for an administrator.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"suitesync/internal/installation"
)

func sizeOf[T any](v T) uintptr { return unsafe.Sizeof(v) }

// Screen is the Desktop of the person who runs this program.
func Screen() Desktop { return Desktop{Browse: browse, Say: say, AsAdmin: asAdmin} }

// HasBothRights: somebody chose Run as administrator, and could have run it without. What it opens
// would have those rights too, also the browser.
func HasBothRights() bool {
	const tokenElevationTypeFull = 2
	var kind, n uint32
	err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevationType, (*byte)(unsafe.Pointer(&kind)), uint32(unsafe.Sizeof(kind)), &n)
	return err == nil && kind == tokenElevationTypeFull
}

func browse(url string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

// ------------------------------------------------------------------ asking for an administrator

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	window     windows.HWND
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instance   windows.Handle
	idList     uintptr
	class      *uint16
	classKey   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

var shellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

func asAdmin(args ...string) error {
	own, err := os.Executable()
	if err != nil {
		return err
	}
	const keepProcess = 0x40 // SEE_MASK_NOCLOSEPROCESS
	info := shellExecuteInfo{mask: keepProcess, show: windows.SW_SHOWNORMAL}
	info.size = uint32(unsafe.Sizeof(info))
	for _, set := range []struct {
		to   **uint16
		text string
	}{{&info.verb, "runas"}, {&info.file, own}, {&info.parameters, windows.ComposeCommandLine(args)}, {&info.directory, filepath.Dir(own)}} {
		if *set.to, err = windows.UTF16PtrFromString(set.text); err != nil {
			return err
		}
	}
	if ok, _, err := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return ErrDeclined
		}
		return fmt.Errorf("Windows didn't ask for permission: %w", err)
	}
	if info.process == 0 {
		return errors.New("Windows didn't start the administrator's part")
	}
	defer windows.CloseHandle(info.process)
	const most = 3 * 60 * 1000 // milliseconds. It ends by itself long before.
	if event, err := windows.WaitForSingleObject(info.process, most); err != nil || event != windows.WAIT_OBJECT_0 {
		return errors.Join(errors.New("the administrator's part didn't end"), err)
	}
	return nil
}

// ------------------------------------------------------------------ windows

var taskDialogIndirect = windows.NewLazySystemDLL("comctl32.dll").NewProc("TaskDialogIndirect")

func say(title, text, button string) bool {
	if chosen, err := taskDialog(title, text, button); err == nil {
		return chosen
	}
	// Windows only has the other kind when the program's manifest is in it.
	body := title + "\n\n" + text
	kind := uint32(windows.MB_OK)
	if button != "" {
		body += "\n\n" + button + "?"
		kind = windows.MB_YESNO
	}
	words, err1 := windows.UTF16PtrFromString(clean(body))
	caption, err2 := windows.UTF16PtrFromString(installation.Title)
	if errors.Join(err1, err2) != nil {
		return false
	}
	const yes = 6
	chosen, _ := windows.MessageBox(0, words, caption, kind|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	return chosen == yes
}

func clean(s string) string { return strings.ReplaceAll(s, "\x00", "") }

// taskDialog shows a window with a button that has its own words. TASKDIALOGCONFIG has no gaps
// between its fields, so it's written byte by byte.
func taskDialog(title, text, button string) (bool, error) {
	if err := taskDialogIndirect.Find(); err != nil {
		return false, err
	}
	const (
		allowCancel = 0x8        // TDF_ALLOW_DIALOG_CANCELLATION: Esc and the X close it
		toContent   = 0x01000000 // TDF_SIZE_TO_CONTENT
		closeButton = 0x20       // TDCBF_CLOSE_BUTTON
		warning     = 0xffff     // TD_WARNING_ICON
		ours        = 100
	)
	var err error
	str := func(s string) unsafe.Pointer {
		p, e := windows.UTF16PtrFromString(clean(s))
		err = errors.Join(err, e)
		return unsafe.Pointer(p)
	}
	caption, head, body, label := str(installation.Title), str(title), str(text), str(button)
	if err != nil {
		return false, err
	}
	pointer := func(b []byte, p unsafe.Pointer) []byte {
		return binary.LittleEndian.AppendUint64(b, uint64(uintptr(p)))
	}
	four := binary.LittleEndian.AppendUint32
	buttons := pointer(four(nil, ours), label)
	count := uint32(0)
	if button != "" {
		count = 1
	}
	const size = 160
	b := make([]byte, 0, size)
	b = four(b, size)
	b = pointer(b, nil) // the window it belongs to
	b = pointer(b, nil) // where its texts and icons are, when they aren't here
	b = four(b, allowCancel|toContent)
	b = four(b, closeButton)
	b = pointer(b, caption)
	b = binary.LittleEndian.AppendUint64(b, warning)
	b = pointer(b, head)
	b = pointer(b, body)
	b = four(b, count)
	b = pointer(b, unsafe.Pointer(&buttons[0]))
	b = four(b, count*ours) // the button that Enter chooses; 0 is the first
	b = b[:size]            // and nothing else
	var chosen int32
	status, _, _ := taskDialogIndirect.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&chosen)), 0, 0)
	runtime.KeepAlive([]any{caption, head, body, label, buttons})
	if status != 0 {
		return false, fmt.Errorf("TaskDialogIndirect: 0x%x", uint32(status))
	}
	return chosen == ours, nil
}
