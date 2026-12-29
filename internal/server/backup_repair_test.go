package server

// Files that can't be put back into a backup folder, and what many hourly checks do to the older
// backups. The clock can't be moved, so the backups are made a day older instead (dayPasses).

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// storeFile uploads a file, as far as the server's data goes.
func storeFile(t *testing.T, a *App, text string) BlobHash {
	t.Helper()
	hash, err := sumOf(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Blobs.Put(hash, strings.NewReader(text), mib); err != nil {
		t.Fatal(err)
	}
	if err := a.DB.Run(func(c *Conn) error {
		_, err := c.Exec("INSERT INTO blobs(hash, size, created) VALUES(?1, ?2, ?3)", hash, len(text), now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return hash
}

func inBackups(a *App, hash BlobHash) string {
	return (&Blobs{root: filepath.Join(a.Config.BackupDir, "blobs")}).Path(hash)
}

func inCopy(folder string, hash BlobHash) string {
	return (&Blobs{root: filepath.Join(folder, "blobs")}).Path(hash)
}

// inTheWay puts a folder with something in it where a file is written, so writing it fails.
func inTheWay(t *testing.T, path string) (undo func()) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
}

func remove(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func holds(t *testing.T, path, text string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != text {
		t.Fatalf("%s holds %q, %v; want %q", path, b, err, text)
	}
}

// changeStatus edits a place's saved status.
func changeStatus(t *testing.T, a *App, place backupPlace, change func(*BackupStatus)) {
	t.Helper()
	a.backupStatus.mu.Lock()
	defer a.backupStatus.mu.Unlock()
	s := a.backupStatus.current(a.DB, place)
	change(&s)
	a.backupStatus.set(a.DB, place, s, "")
}

// dayPasses makes everything in the backup folders a day older.
func dayPasses(t *testing.T, a *App) {
	t.Helper()
	for _, place := range backupPlaces {
		dir := a.Config.BackupDir
		if place == secondCopyBackups {
			dir = a.Config.BackupCopyDir
		}
		renamed := map[string]string{}
		for _, b := range allBackups(dir) { // oldest first, so no name is taken
			name := filepath.Base(b.path)
			for _, k := range backupKinds {
				made, ok := k.made(name)
				if !ok {
					continue
				}
				older := k.prefix + strconv.FormatInt(int64(made[0])-day, 10)
				if made[1] > 0 {
					older += "-" + strconv.Itoa(made[1])
				}
				renamed[name] = older + ".sqlite"
				to := filepath.Join(dir, renamed[name])
				then := b.modified().Add(-24 * time.Hour)
				if err := os.Rename(b.path, to); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(to, then, then); err != nil {
					t.Fatal(err)
				}
			}
		}
		changeStatus(t, a, place, func(s *BackupStatus) {
			checked := map[string]checkResult{}
			for name, check := range s.Checked {
				if renamed[name] != "" {
					checked[renamed[name]] = check
				}
			}
			s.Checked = checked
			for _, at := range []*int64{s.LastCheck, s.LastGood} {
				if at != nil {
					*at -= day
				}
			}
		})
	}
}

// daysKept is how many backups a folder has, and of how many different days.
func daysKept(t *testing.T, dir string) (backups, days int) {
	t.Helper()
	seen := map[int64]bool{}
	for _, b := range backupsIn(dir, &nightlyBackups) {
		made, ok := nightlyBackups.made(filepath.Base(b.path))
		if !ok {
			t.Fatalf("%s has no time", b.path)
		}
		backups++
		seen[int64(made[0])/day] = true
	}
	return backups, len(seen)
}

// aWeekOfBackups is a server with a Second Copy and a backup from each of the last seven days.
func aWeekOfBackups(t *testing.T) (a *App, folder string) {
	t.Helper()
	a, folder = secondCopyApp(t, "usb")
	a.Config.BackupKeep = 7
	for i := range 7 {
		if i > 0 {
			dayPasses(t, a)
		}
		hourlyCheck(a)
	}
	wantWeek(t, a.Config.BackupDir)
	wantWeek(t, folder)
	return a, folder
}

func wantWeek(t *testing.T, dir string) {
	t.Helper()
	if backups, days := daysKept(t, dir); backups != 7 || days != 7 {
		t.Fatalf("%s has %d backups of %d days, want 7 of 7", dir, backups, days)
	}
}

func shownFailure(a *App) *BackupFailure { return backupsInfo(a).Status[mainBackups].Failure }

// A file only the Second Copy has, which the backup folder can't take back.
func TestRescueThatFailsLeavesTheNightlyBackupsAlone(t *testing.T) {
	a, folder := aWeekOfBackups(t)
	o := emailApp(t, a, "ann@x.org")
	hash := storeFile(t, a, "a picture")
	dayPasses(t, a)
	hourlyCheck(a)
	remove(t, a.Blobs.Path(hash), inBackups(a, hash))
	undo := inTheWay(t, inBackups(a, hash)+".rescue.partial")

	tries := int64(0)
	for range 9 { // days
		dayPasses(t, a)
		var made *int64
		for hour := range 24 {
			hourlyCheck(a)
			if last := a.BackupStatus(mainBackups).LastGood; hour == 0 {
				made = last
			} else if *last != *made {
				t.Fatalf("another backup was made at hour %d", hour)
			}
			tries++
			if f := shownFailure(a); f == nil || f.Tries != tries || !strings.Contains(f.Reason, "from the Second Copy") {
				t.Fatalf("try %d: %+v", tries, f)
			}
			if tries == 1 {
				o.after(anHour)
			} else if tries == 2 {
				o.after(anHour, failing)
			}
		}
		wantWeek(t, a.Config.BackupDir)
		wantWeek(t, folder)
	}

	undo()
	hourlyCheck(a)
	if f := shownFailure(a); f != nil {
		t.Fatalf("the file is back: %+v", f)
	}
	holds(t, inBackups(a, hash), "a picture")
	o.after(0, working)
}

// A file that only an older backup needs, which can't be replaced in the backup folder.
func TestRepairOfAnOlderBackupIsTriedEveryHour(t *testing.T) {
	a, folder := aWeekOfBackups(t)
	ctx := context.Background()
	hash := storeFile(t, a, "a picture")
	dayPasses(t, a)
	hourlyCheck(a)
	if err := a.DB.Run(func(c *Conn) error { _, err := c.Exec("DELETE FROM blobs"); return err }); err != nil {
		t.Fatal(err)
	}
	dayPasses(t, a)
	hourlyCheck(a)
	old := filepath.Base(backupsIn(a.Config.BackupDir, &nightlyBackups)[5].path) // yesterday's
	remove(t, inBackups(a, hash))
	undo := inTheWay(t, inBackups(a, hash)+".partial")
	before := len(allBackups(a.Config.BackupDir))

	weeklyOnce(ctx, a)
	check := *a.BackupStatus(mainBackups).LastCheck
	for try := int64(1); try <= 10; try++ {
		if f := shownFailure(a); f == nil || f.Tries != try {
			t.Fatalf("try %d: %+v", try, f)
		}
		if got := a.BackupStatus(mainBackups).backupCheck(old); got != backupNotChecked {
			t.Fatalf("a backup without one of its files is %s", got)
		}
		changeStatus(t, a, mainBackups, func(s *BackupStatus) { check--; s.LastCheck = &check })
		hourlyCheck(a)
		weeklyOnce(ctx, a)
		if s := a.BackupStatus(mainBackups); *s.LastCheck != check {
			t.Fatal("everything was reread again within the week")
		}
	}
	if n := len(allBackups(a.Config.BackupDir)); n != before {
		t.Fatalf("%d backups, want %d", n, before)
	}
	// Another backup by hand works, and isn't what ends the failure.
	if _, err := runBackup(a, &manualBackups); err != nil {
		t.Fatal(err)
	}
	if shownFailure(a) == nil {
		t.Fatal("an unrelated good backup cleared the failure")
	}

	undo()
	hourlyCheck(a)
	s := a.BackupStatus(mainBackups)
	if f := shownFailure(a); f != nil || s.backupCheck(old) != backupGood {
		t.Fatalf("the file is back: %+v, %s", f, s.backupCheck(old))
	}
	holds(t, inBackups(a, hash), "a picture")
	if _, err := os.Stat(folder); err != nil {
		t.Fatal(err)
	}
}

// The same in the Second Copy.
func TestRepairInTheSecondCopyIsTriedEveryHour(t *testing.T) {
	a, folder := aWeekOfBackups(t)
	hash := storeFile(t, a, "a picture")
	dayPasses(t, a)
	hourlyCheck(a)
	if err := a.DB.Run(func(c *Conn) error { _, err := c.Exec("DELETE FROM blobs"); return err }); err != nil {
		t.Fatal(err)
	}
	dayPasses(t, a)
	hourlyCheck(a)
	oldest := backupsIn(folder, &nightlyBackups)[0].path
	good, err := os.ReadFile(oldest)
	if err != nil {
		t.Fatal(err)
	}
	remove(t, inCopy(folder, hash))
	write(t, oldest, strings.Repeat("x", len(good)))
	undoFile := inTheWay(t, inCopy(folder, hash)+".partial")
	undoBackup := inTheWay(t, oldest+".partial")
	run := a.secondCopy.begin()
	a.checkSecondCopy(context.Background(), run)
	a.secondCopy.end(run)
	failure := func() *BackupFailure { return backupsInfo(a).Status[secondCopyBackups].Failure }
	for try := int64(1); try <= 4; try++ {
		if f := failure(); f == nil || f.Tries != try {
			t.Fatalf("try %d: %+v", try, f)
		}
		hourlyCheck(a)
	}
	undoFile()
	hourlyCheck(a)
	holds(t, inCopy(folder, hash), "a picture")
	if failure() == nil {
		t.Fatal("the damaged backup is still there")
	}
	undoBackup()
	hourlyCheck(a)
	holds(t, oldest, string(good))
	if s := a.BackupStatus(secondCopyBackups); failure() != nil || s.backupCheck(filepath.Base(oldest)) != backupGood {
		t.Fatalf("all is repaired: %+v", s)
	}
}

// Whatever makes extra backups, they don't push out those of other days.
func TestExtraBackupsNeverPushOutOlderDays(t *testing.T) {
	a, folder := aWeekOfBackups(t)
	for check := range 8 * 8 {
		if check%8 == 0 {
			dayPasses(t, a)
		}
		made, err := RunBackup(a)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.copyBackups(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{a.Config.BackupDir, folder} {
			wantWeek(t, dir)
			if !exists(filepath.Join(dir, filepath.Base(made))) {
				t.Fatalf("%s doesn't have the newest one", dir)
			}
		}
	}
}

// The Second Copy has backups of days the main folder hasn't. An extra one that would be removed
// there again isn't copied at every check.
func TestSecondCopyDoesntCopyWhatItWouldRemove(t *testing.T) {
	a, folder := aWeekOfBackups(t)
	for i, b := range backupsIn(a.Config.BackupDir, &nightlyBackups) {
		if i < 5 {
			remove(t, b.path)
		}
	}
	for range 2 {
		if _, err := RunBackup(a); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := a.copyBackups(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	c, err := a.openCopyFolder(context.Background(), nil, folder)
	if err != nil {
		t.Fatal(err)
	}
	defer c.root.Close()
	before, _ := os.Stat(folder)
	then := time.Now().Add(-time.Hour)
	if err := os.Chtimes(folder, then, then); err != nil {
		t.Fatal(err)
	}
	before, _ = os.Stat(folder)
	if err := a.copyBackups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(folder); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("a backup was copied and removed again")
	}
	wantWeek(t, folder)
}

// Backups that fail don't put off the weekly check, and it doesn't reread everything each hour.
func TestWeeklyCheckRunsWhileBackupsFail(t *testing.T) {
	a := testApp(t)
	ctx := context.Background()
	kept := storeFile(t, a, "a picture")
	nightlyOnce(a)
	weeklyOnce(ctx, a)
	stuck := storeFile(t, a, "a video")
	undo := inTheWay(t, inBackups(a, stuck)+".partial")
	aged := func(days int64) {
		t.Helper()
		changeStatus(t, a, mainBackups, func(s *BackupStatus) { at := now() - days*day; s.LastCheck = &at })
	}
	hour := func() {
		t.Helper()
		if _, err := runBackup(a, &manualBackups); err == nil {
			t.Fatal("the backup should fail")
		}
		nightlyOnce(a)
		weeklyOnce(ctx, a)
	}
	hour()
	write(t, inBackups(a, kept), "a pictuRe")
	aged(6)
	hour()
	holds(t, inBackups(a, kept), "a pictuRe")
	aged(7)
	hour()
	holds(t, inBackups(a, kept), "a picture")
	if s := a.BackupStatus(mainBackups); s.Failure == nil || now()-*s.LastCheck > 60 {
		t.Fatalf("backups fail, and the check is done: %+v", s)
	}

	// Within the week nothing is reread.
	write(t, inBackups(a, kept), "a pictuRe")
	for range 5 {
		hour()
	}
	holds(t, inBackups(a, kept), "a pictuRe")

	// The file that can't be written was in no backup, so there's nothing left to repair.
	undo()
	nightlyOnce(a)
	if f := shownFailure(a); f != nil {
		t.Fatalf("backups work again: %+v", f)
	}
}

// A check that can't be done at all is tried again after a day, not every hour.
func TestWeeklyCheckThatFailsWaitsADay(t *testing.T) {
	a := testApp(t)
	ctx := context.Background()
	kept := storeFile(t, a, "a picture")
	nightlyOnce(a)
	blobs := filepath.Join(a.Config.BackupDir, "blobs")
	if err := os.Rename(blobs, blobs+"-away"); err != nil {
		t.Fatal(err)
	}
	write(t, blobs, "not a folder")
	weeklyOnce(ctx, a)
	remove(t, blobs)
	if err := os.Rename(blobs+"-away", blobs); err != nil {
		t.Fatal(err)
	}
	weeklyOnce(ctx, a)
	if a.BackupStatus(mainBackups).LastCheck != nil {
		t.Fatal("it was tried again at the next hourly check")
	}
	a.checkFailed = a.checkFailed.Add(-25 * time.Hour)
	weeklyOnce(ctx, a)
	if a.BackupStatus(mainBackups).LastCheck == nil {
		t.Fatal("a day later it should be done")
	}
	holds(t, inBackups(a, kept), "a picture")
}
