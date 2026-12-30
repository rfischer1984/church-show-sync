package opener

// The part that needs an administrator, and how it gives what it found to the part that asked.
//
// The Setup Code goes through a named pipe that the asking part makes first. Its name can't be
// guessed, and only that person and administrators can open it. So the code is in no file that
// others can read, and not on this program's command line.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"suitesync/internal/installation"
)

const (
	adminPart  = "admin-part"
	startFirst = "start"
	pipeStart  = `\\.\pipe\church-show-sync-`
	// startTime is how long a server that was just started gets.
	startTime = time.Minute
	foundMax  = 1 << 14
)

// found is what the administrator's part says. Problem is for people.
type found struct {
	Code    string `json:"code,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// ask runs the administrator's part and gives what it says.
func (d Desktop) ask(start bool) (found, error) {
	var got found
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return got, err
	}
	key := hex.EncodeToString(b)
	pipe, err := makePipe(pipeStart + key)
	if err != nil {
		return got, fmt.Errorf("making a pipe: %w", err)
	}
	type answer struct {
		b   []byte
		err error
	}
	said := make(chan answer, 1)
	go func() {
		f := os.NewFile(uintptr(pipe), "pipe")
		defer f.Close()
		if err := windows.ConnectNamedPipe(pipe, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			said <- answer{nil, err}
			return
		}
		b, err := io.ReadAll(io.LimitReader(f, foundMax))
		said <- answer{b, err}
	}()
	args := []string{adminPart, key}
	if start {
		args = append(args, startFirst)
	}
	if err := d.AsAdmin(args...); err != nil {
		return got, err // the program ends soon, and the pipe with it
	}
	select {
	case a := <-said:
		if a.err != nil {
			return got, a.err
		}
		return got, json.Unmarshal(a.b, &got)
	case <-time.After(2 * time.Second):
		return got, errors.New("the administrator's part ended without an answer")
	}
}

func makePipe(name string) (windows.Handle, error) {
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return 0, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + me.User.Sid.String() + ")(A;;GA;;;BA)")
	if err != nil {
		return 0, err
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(sizeOf(sa))
	return windows.CreateNamedPipe(path, windows.PIPE_ACCESS_INBOUND|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 0, foundMax, 0, &sa)
}

// AdminPart does the administrator's part when these are its arguments, and is true then.
func AdminPart(args []string) (bool, error) {
	if len(args) == 0 || args[0] != adminPart {
		return false, nil
	}
	start := len(args) == 3 && args[2] == startFirst
	if len(args) != 2 && !start || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(args[1]) {
		return true, errors.New("these aren't the arguments of the administrator's part")
	}
	pipe, err := openPipe(pipeStart + args[1])
	if err != nil {
		return true, err
	}
	defer pipe.Close()
	b, err := json.Marshal(lookAsAdmin(start))
	if err != nil {
		return true, err
	}
	_, err = pipe.Write(b)
	return true, err
}

// openPipe opens the asking part's pipe without letting it act as this administrator, which a pipe
// otherwise allows.
func openPipe(name string) (*os.File, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), "pipe"), nil
}

// lookAsAdmin starts the server if it should, and reads the Setup Code if the server has no accounts.
// The data folder is always the installed server's. Nothing here comes from the environment, because
// the person who asked can choose what's in it.
func lookAsAdmin(start bool) found {
	data := installation.DataFolder()
	if _, err := os.Stat(data); errors.Is(err, fs.ErrNotExist) {
		return found{Problem: "The server's data folder isn't there: " + data + ". Put it back, or run the installer again to make an empty one."}
	}
	now, err := serviceNow()
	if err == nil && start && now.State != svc.Running {
		var problem string
		if now, problem, err = startServer(data); problem != "" {
			return found{Problem: problem}
		}
	}
	if err != nil {
		return found{Problem: "Windows didn't start the server: " + err.Error()}
	}
	if now.State != svc.Running {
		return found{Problem: "The server isn't running. Open Church Show Sync again to start it."}
	}
	s, err := findServer(now.ProcessId)
	if err != nil {
		return found{Problem: "The server is running, but it doesn't answer: " + err.Error()}
	}
	if !s.needed {
		return found{}
	}
	b, err := os.ReadFile(filepath.Join(data, installation.SetupCodeFile))
	code := strings.TrimSpace(string(b))
	if err != nil || !regexp.MustCompile(`^[A-Z0-9-]{12,20}$`).MatchString(code) {
		return found{Problem: "The Setup Code can't be read. The server makes a new one each time it starts, so restart the computer and try again."}
	}
	return found{Code: code}
}

// startServer starts the service and waits until it runs or ends. A problem is for people.
func startServer(data string) (now svc.Status, problem string, err error) {
	s, err := openService(windows.SERVICE_START | windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return now, "", err
	}
	defer windows.CloseServiceHandle(s)
	began := time.Now()
	if err := windows.StartService(s, 0, nil); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		if errors.Is(err, windows.ERROR_SERVICE_DISABLED) {
			return now, "The server is turned off in Windows. Open Services, find Church Show Sync, and set its startup type to Automatic. Then try again.", nil
		}
		return now, "", err
	}
	if now, err = settled(startTime); err != nil {
		return now, "", err
	}
	switch now.State {
	case svc.Running:
		return now, "", nil
	case svc.Stopped:
		if why := newestProblem(endOf(filepath.Join(data, installation.LogFolder, installation.LogFile)), began); why != "" {
			return now, why, nil
		}
		return now, "It gave no reason in its log. Open Event Viewer and look in Windows Logs, Application, for Church Show Sync.", nil
	}
	return now, "It's still starting. After an update this can take some minutes. Open Church Show Sync again in a moment.", nil
}

// endOf is the newest part of a log, or "".
func endOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const most = 256 << 10
	if info, err := f.Stat(); err == nil && info.Size() > most {
		if _, err := f.Seek(-most, io.SeekEnd); err != nil {
			return ""
		}
	}
	b, _ := io.ReadAll(io.LimitReader(f, most))
	return string(b)
}
