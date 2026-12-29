//go:build !windows

package server

// A drive that hangs without an error. A pipe in place of the marker file does the same: opening
// it waits until someone writes to it.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// hang makes the folder hang, and gives what lets the drive answer again.
func hang(t *testing.T, folder string) (answer func()) {
	t.Helper()
	marker := filepath.Join(folder, secondCopyMarker)
	saved, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(marker, 0o644); err != nil {
		t.Fatal(err)
	}
	answered := false
	answer = func() {
		if answered {
			return
		}
		answered = true
		real := marker + ".real"
		if err := os.WriteFile(real, saved, 0o644); err != nil {
			t.Fatal(err)
		}
		pipe, err := os.OpenFile(marker, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(real, marker); err != nil {
			t.Fatal(err)
		}
		if _, err := pipe.Write(saved); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond) // the reader has it open now, and gets its end next
		pipe.Close()
	}
	t.Cleanup(answer)
	return answer
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what + " didn't happen")
		}
	}
}

func minutes(a *App, n int) {
	for range n {
		_ = a.watchCopies()
	}
}

func (s *secondCopy) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.runs)
}

func TestCopyThatHangsShowsAsFailing(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	good := a.BackupStatus(secondCopyBackups).LastGood
	answer := hang(t, folder)
	if _, err := RunBackup(a); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go SecondCopies(a, stop)
	eventually(t, "the copy", func() bool { return a.secondCopy.count() == 1 && len(a.secondCopy.wake) == 0 })

	minutes(a, stuckMinutes-1)
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil || !secondCopyInfo(a).Running {
		t.Fatalf("too soon to say: %+v", s)
	}
	minutes(a, 2)
	s := a.BackupStatus(secondCopyBackups)
	if s.Failure == nil || s.Failure.Tries != 1 || !strings.Contains(s.Failure.Reason, "doesn't respond") || s.LastGood == nil || *s.LastGood != *good {
		t.Fatalf("after an hour: %+v", s)
	}
	if secondCopyInfo(a).Running {
		t.Fatal("it still says a copy is running")
	}

	// Another copy to that folder doesn't start. The main backup goes on.
	if _, err := RunBackup(a); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the look at the new backup", func() bool { return len(a.secondCopy.wake) == 0 && a.secondCopy.count() == 1 })
	minutes(a, stuckMinutes)
	if s := a.BackupStatus(secondCopyBackups); s.Failure == nil || s.Failure.Tries != 2 {
		t.Fatalf("after two hours: %+v", s)
	}

	answer()
	newest := snapshots(a.Config.BackupDir, &nightlyBackups)
	want := filepath.Base(newest[len(newest)-1].path)
	eventually(t, "the drive catching up", func() bool {
		return a.BackupStatus(secondCopyBackups).Failure == nil && exists(filepath.Join(folder, want)) && a.secondCopy.count() == 0
	})
}

// The weekly check hangs the same way, and is noticed the same way.
func TestCheckThatHangsShowsAsFailing(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	answer := hang(t, folder)
	run := a.secondCopy.begin()
	run.folder = folder
	go func() {
		defer a.secondCopy.end(run)
		a.checkSecondCopy(context.Background(), run)
	}()
	eventually(t, "the check", func() bool { return secondCopyInfo(a).Checking })

	// The main backup goes on, and so does its own check.
	addFile(t, a, testHash("ab"), 4) // its contents don't match its hash, so only the drive may have it
	if _, err := RunBackup(a); err != nil {
		t.Fatal(err)
	}
	weeklyOnce(context.Background(), a)
	s := a.BackupStatus(mainBackups)
	if s.Failure != nil || s.LastCheck == nil || len(s.Lost) != 1 || !s.Lost[0].Searching {
		t.Fatalf("the main backup during the drive's check: %+v", s)
	}
	minutes(a, stuckMinutes-1)
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil {
		t.Fatalf("too soon to say: %+v", s.Failure)
	}
	minutes(a, 2)
	if s := a.BackupStatus(secondCopyBackups); s.Failure == nil || !strings.Contains(s.Failure.Reason, "doesn't respond") {
		t.Fatalf("after an hour: %+v", s)
	}
	if secondCopyInfo(a).Checking {
		t.Fatal("it still says the check is on")
	}
	if s := a.BackupStatus(mainBackups); s.Failure != nil || len(s.Lost) != 1 || s.Lost[0].Searching {
		t.Fatalf("a drive that doesn't respond isn't available, so the file is lost: %+v", s)
	}

	stop := make(chan struct{})
	defer close(stop)
	go SecondCopies(a, stop)
	eventually(t, "the refused copy", func() bool { return len(a.secondCopy.wake) == 0 && a.secondCopy.count() == 1 })
	answer()
	eventually(t, "the drive catching up", func() bool {
		s := a.BackupStatus(secondCopyBackups)
		return s.Failure == nil && s.LastCheck != nil && a.secondCopy.count() == 0
	})
}

// A new backup is copied during a long check, in the check's own run.
func TestCheckCopiesANewBackupBetweenFiles(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	putHole(t, &Blobs{root: filepath.Join(folder, "blobs")}, testHash("ab"), 4) // a file to reread
	made, err := RunBackup(a)
	if err != nil {
		t.Fatal(err)
	}
	run := a.secondCopy.begin()
	run.folder = folder
	run.wanted = true
	a.checkSecondCopy(context.Background(), run)
	if s := a.BackupStatus(secondCopyBackups); s.LastCheck == nil || s.Failure != nil || !exists(filepath.Join(folder, filepath.Base(made))) {
		t.Fatalf("the new backup wasn't copied: %+v", s)
	}
	a.secondCopy.end(run)
	if a.secondCopy.count() != 0 {
		t.Fatal("the run is over")
	}
}

// A drive that never answers again doesn't keep an admin from using another one.
func TestAnotherFolderWorksWhileOneHangs(t *testing.T) {
	a, folder := secondCopyApp(t, "usb")
	hourlyCheck(a)
	answer := hang(t, folder)
	stop := make(chan struct{})
	defer close(stop)
	go SecondCopies(a, stop)
	eventually(t, "the copy", func() bool { return a.secondCopy.count() == 1 })
	minutes(a, stuckMinutes+1)

	other := filepath.Join(t.TempDir(), "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.chooseSecondFolder(other, false); err != nil {
		t.Fatal(err)
	}
	if err := a.saveSecondCopy(&other, true, false, &User{Name: "Admin"}); err != nil {
		t.Fatal(err)
	}
	a.secondCopy.due()
	eventually(t, "the copy to the other folder", func() bool { return a.BackupStatus(secondCopyBackups).LastGood != nil })
	minutes(a, stuckMinutes)
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil {
		t.Fatalf("the old folder doesn't matter now: %+v", s.Failure)
	}
	answer()
	eventually(t, "the old copy's end", func() bool { return a.secondCopy.count() == 0 })
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil || s.LastGood == nil {
		t.Fatalf("the old copy changed the new one's status: %+v", s)
	}
}

// A copy that's slow but moving is never taken for a stuck one.
func TestSlowCopyIsNotStuck(t *testing.T) {
	a, _ := secondCopyApp(t, "usb")
	run := a.secondCopy.begin()
	defer a.secondCopy.end(run)
	run.folder = a.Config.BackupCopyDir
	for range 10 {
		minutes(a, stuckMinutes-1)
		run.progress()
		minutes(a, 1)
	}
	if s := a.BackupStatus(secondCopyBackups); s.Failure != nil || !secondCopyInfo(a).Running {
		t.Fatalf("it was moving all the time: %+v", s)
	}
}
