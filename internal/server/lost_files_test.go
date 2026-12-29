package server

// Lost Files while the Second Copy can't be looked in.

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// lostOnServer is a server with a Second Copy and a file that's gone from everywhere else.
func lostOnServer(t *testing.T) (a *App, folder string, hash BlobHash) {
	t.Helper()
	a, folder = secondCopyApp(t, "usb")
	hash = storeFile(t, a, "a picture")
	hourlyCheck(a)
	holds(t, inCopy(folder, hash), "a picture")
	remove(t, a.Blobs.Path(hash), inBackups(a, hash))
	return a, folder, hash
}

func backUpAndCheck(t *testing.T, a *App) {
	t.Helper()
	if _, err := RunBackup(a); err != nil {
		t.Fatal(err)
	}
	hourlyCheck(a)
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func oneLost(t *testing.T, a *App, unchecked bool) {
	t.Helper()
	lost := a.BackupStatus(mainBackups).Lost
	if len(lost) != 1 || lost[0].Searching || lost[0].Unchecked != unchecked {
		t.Fatalf("lost: %+v, want one with unchecked %v", lost, unchecked)
	}
}

const (
	mayBeLost = "ann@x.org: 1 uploaded file may be lost"
	isLost    = "ann@x.org: 1 uploaded file is lost"
)

func TestFileMayBeInAnUnpluggedSecondCopy(t *testing.T) {
	a, folder, hash := lostOnServer(t)
	o := emailApp(t, a, "ann@x.org")
	rename(t, folder, folder+"-away")
	backUpAndCheck(t, a)
	oneLost(t, a, true)
	o.after(0, mayBeLost)
	for _, words := range []string{"The Second Copy couldn't be checked", "Connect", "by itself"} {
		if !strings.Contains(o.lostText, words) {
			t.Fatalf("the email doesn't say %q: %s", words, o.lostText)
		}
	}
	if strings.Contains(o.lostText, "in any backup folder") {
		t.Fatalf("nobody knows that: %s", o.lostText)
	}
	backUpAndCheck(t, a)
	oneLost(t, a, true)
	o.after(0, "ann@x.org: The Second Copy is failing")

	rename(t, folder+"-away", folder)
	hourlyCheck(a)
	if s := a.BackupStatus(mainBackups); len(s.Lost) != 0 || len(s.BackupOnly) != 1 {
		t.Fatalf("the Second Copy had it: %+v", s)
	}
	holds(t, inBackups(a, hash), "a picture")
	o.after(0, "ann@x.org: The Second Copy is working again")
}

func TestFileThatTurnsOutToBeLost(t *testing.T) {
	a, folder, hash := lostOnServer(t)
	o := emailApp(t, a, "ann@x.org")
	remove(t, inCopy(folder, hash))
	rename(t, folder, folder+"-away")
	backUpAndCheck(t, a)
	oneLost(t, a, true)
	o.after(0, mayBeLost)
	rename(t, folder+"-away", folder)
	hourlyCheck(a)
	oneLost(t, a, false)
	o.after(0) // they were told of the file

	// It was looked for, so unplugging the drive doesn't bring the doubt back.
	rename(t, folder, folder+"-away")
	backUpAndCheck(t, a)
	oneLost(t, a, false)
}

func TestLostFileWhenTheSecondCopyHasNoneIsLost(t *testing.T) {
	a, folder, hash := lostOnServer(t)
	o := emailApp(t, a, "ann@x.org")
	remove(t, inCopy(folder, hash))
	backUpAndCheck(t, a)
	oneLost(t, a, false)
	o.after(0, isLost)
}

// The drive is there, but this folder on it can't be opened.
func TestFileMayBeInASecondCopyThatFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user can't open")
	}
	a, folder, hash := lostOnServer(t)
	shut := filepath.Dir(inCopy(folder, hash))
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o755) })
	backUpAndCheck(t, a)
	oneLost(t, a, true)
	if err := os.Chmod(shut, 0o755); err != nil {
		t.Fatal(err)
	}
	hourlyCheck(a)
	if s := a.BackupStatus(mainBackups); len(s.Lost) != 0 {
		t.Fatalf("the Second Copy had it: %+v", s.Lost)
	}
}

// Turning the Second Copy off leaves nowhere to look.
func TestFileIsLostWhenTheSecondCopyIsTurnedOff(t *testing.T) {
	a, folder, _ := lostOnServer(t)
	rename(t, folder, folder+"-away")
	backUpAndCheck(t, a)
	oneLost(t, a, true)
	a.Config.BackupCopyDir = ""
	hourlyCheck(a)
	oneLost(t, a, false)
}
