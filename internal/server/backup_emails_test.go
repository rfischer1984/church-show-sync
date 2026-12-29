package server

// When the admins are emailed: what an hour, a day or a full disk changes. The emails themselves
// are in conformance/backup_emails_test.go.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

const (
	aMinute = 60
	anHour  = 60 * aMinute
)

// outbox stands in for the mail server. It turns down the addresses in down.
type outbox struct {
	t     *testing.T
	a     *App
	at    int64
	down  map[string]bool
	sent  []string // "address: subject", since the last look
	tries int
	text  string // of the newest one sent
	// lostText is the text of the newest one about lost files.
	lostText string
}

// emailApp is a server with email set up and these admins.
func emailApp(t *testing.T, a *App, admins ...string) *outbox {
	t.Helper()
	o := &outbox{t: t, a: a, at: now(), down: map[string]bool{}}
	for _, email := range admins {
		if _, err := CLIAddUser(a, email, email, "x", true); err != nil {
			t.Fatal(err)
		}
	}
	o.email(true)
	return o
}

func (o *outbox) email(on bool) {
	o.t.Helper()
	if err := o.a.DB.Run(func(c *Conn) error {
		if !on {
			return mailClear(c)
		}
		return mailPut(c, &mailSettings{mailLogin: mailLogin{Host: "localhost", Port: 25}, Security: mailPlain, From: "sync@church.example"})
	}); err != nil {
		o.t.Fatal(err)
	}
}

// after is a look this many seconds later. want is exactly what's sent then, in any order.
func (o *outbox) after(seconds int64, want ...string) {
	o.t.Helper()
	o.at += seconds
	o.sent, o.tries = nil, 0
	o.a.emailRound(nil, o.at, func(to, subject, text string) error {
		o.tries++
		if o.down[to] {
			return errors.New("mailbox full")
		}
		o.sent, o.text = append(o.sent, to+": "+subject), text
		if strings.Contains(subject, "lost") {
			o.lostText = text
		}
		return nil
	})
	slices.Sort(o.sent)
	slices.Sort(want)
	if !slices.Equal(o.sent, want) {
		o.t.Fatalf("sent %q, want %q", o.sent, want)
	}
}

// restart forgets everything that's only in memory.
func (o *outbox) restart() { o.a.emails = newEmailer() }

func (o *outbox) failure() *EmailFailure { return o.a.emails.failure(o.a.DB) }

var errDisk = errors.New("open /srv/backups/blobs/ab: permission denied")

func (o *outbox) works(place backupPlace) {
	o.a.backupWorked(place, "sync-1.sqlite", o.at, fileReview{})
}

const (
	failing      = "ann@x.org: Backups are failing"
	stillFailing = "ann@x.org: Backups are still failing"
	working      = "ann@x.org: Backups are working again"
)

func TestFailureEmailsOverDays(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org")
	o.works(mainBackups)
	o.after(0)
	a.backupFailed(mainBackups, errDisk)
	o.after(0)
	o.works(mainBackups)
	o.after(0) // a lone failure that recovers

	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	o.after(0, failing)
	if !strings.Contains(o.text, errDisk.Error()) || !strings.Contains(o.text, "2 tries") {
		t.Fatalf("the email says: %s", o.text)
	}
	for range 23 {
		a.backupFailed(mainBackups, errDisk)
		o.after(anHour)
	}
	o.after(59 * aMinute)
	o.restart()
	o.after(0)
	o.after(aMinute, stillFailing)
	o.after(23 * anHour)
	o.after(anHour, stillFailing)
	o.works(mainBackups)
	o.after(0, working)
	o.restart()
	o.after(48 * anHour)
}

// The first try after a start may work, so a reminder waits for it.
func TestReminderWaitsAfterAStart(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org")
	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	o.after(0, failing)
	o.restart()
	a.emails.began = o.at + 48*anHour
	o.after(48 * anHour)
	o.after(10*aMinute, stillFailing)
}

func TestSecondCopyHasItsOwnEmails(t *testing.T) {
	a, _ := secondCopyApp(t, "usb")
	o := emailApp(t, a, "ann@x.org")
	for _, place := range backupPlaces {
		o.works(place)
	}
	const copyFailing = "ann@x.org: The Second Copy is failing"
	a.backupFailed(secondCopyBackups, errDisk)
	a.backupFailed(secondCopyBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	o.after(0, copyFailing)
	a.backupFailed(mainBackups, errDisk)
	o.after(anHour, failing)
	o.works(secondCopyBackups)
	o.after(0, "ann@x.org: The Second Copy is working again")

	// Turning it off isn't a recovery.
	a.backupFailed(secondCopyBackups, errDisk)
	a.backupFailed(secondCopyBackups, errDisk)
	o.after(0, copyFailing)
	folder := a.Config.BackupCopyDir
	a.Config.BackupCopyDir = ""
	_ = a.copyBackups(context.Background())
	o.after(0)
	a.Config.BackupCopyDir = folder
	o.works(secondCopyBackups)
	o.after(0)
}

func TestOnlyAdminsWhoMissedAnEmailGetItAgain(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org", "bob@x.org")
	o.down["ann@x.org"] = true
	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	o.after(0, "bob@x.org: Backups are failing")
	first := o.failure()
	if first == nil || first.To != "ann@x.org" || first.Reason != "mailbox full" {
		t.Fatalf("the page says: %+v", first)
	}
	// Tried again after 5, 10, 20 and 40 minutes, then every hour.
	tries := []int64{}
	for minute := int64(1); minute <= 200; minute++ {
		if o.after(aMinute); o.tries > 0 {
			tries = append(tries, minute)
		}
	}
	if !slices.Equal(tries, []int64{5, 15, 35, 75, 135, 195}) {
		t.Fatalf("tried at minutes %v", tries)
	}
	if f := o.failure(); f == nil || f.Since != first.Since {
		t.Fatalf("failing since %d: %+v", first.Since, f)
	}
	o.restart()
	if o.failure() == nil {
		t.Fatal("a restart forgot that email doesn't work")
	}
	delete(o.down, "ann@x.org")
	o.after(anHour, failing)
	if f := o.failure(); f != nil {
		t.Fatalf("an email was sent since: %+v", f)
	}
	o.after(anHour)

	// The wait ends when the settings change or a test email works.
	o.works(mainBackups)
	o.down["ann@x.org"] = true
	o.after(0, "bob@x.org: Backups are working again")
	delete(o.down, "ann@x.org")
	o.after(aMinute)
	a.emails.tested(a.DB, "bob@x.org", nil)
	o.after(0, working)
}

// Nobody is told that a failure is over when they weren't told of it.
func TestNoRecoveryEmailWithoutAFailureEmail(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org", "bob@x.org")
	o.down["bob@x.org"] = true
	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	o.after(0, failing)
	delete(o.down, "bob@x.org")
	o.works(mainBackups)
	o.after(anHour, working)
}

func TestTurningEmailOnDuringAFailure(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org")
	o.email(false)
	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	o.after(0)
	o.email(true)
	o.after(anHour, failing)
	// What ended while email was off is old news.
	o.email(false)
	o.works(mainBackups)
	o.after(0)
	o.email(true)
	o.after(0)
}

func TestAccountsThatGetNoEmail(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org", "off@x.org")
	if _, err := CLIAddUser(a, "pat@x.org", "Pat", "x", false); err != nil {
		t.Fatal(err)
	}
	off, err := CLIFind(a, "off@x.org")
	if err != nil {
		t.Fatal(err)
	}
	if err := CLISetDisabled(a, off.ID, true); err != nil {
		t.Fatal(err)
	}
	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	o.after(0, failing)
}

// A full disk that can't save what was sent doesn't make it be sent again.
func TestEmailsAreRememberedWhenTheyCantBeSaved(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org")
	pragma := func(q string) {
		t.Helper()
		if err := a.DB.Run(func(c *Conn) error { return c.ExecBatch(q) }); err != nil {
			t.Fatal(err)
		}
	}
	pragma("PRAGMA query_only = 1")
	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	o.after(0, failing)
	o.after(anHour)
	pragma("PRAGMA query_only = 0")
	o.after(aMinute) // saves it
	a.backupFailed(mainBackups, errDisk)
	o.restart()
	o.after(aMinute)
}

func TestLostFilesAreEmailedOnce(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org")
	one, two, three := testHash("a1"), testHash("a2"), testHash("a3")
	lost := func(searching bool, hashes ...BlobHash) {
		var r fileReview
		for _, h := range hashes {
			r.lost = append(r.lost, TroubledFile{Hash: h, Size: 9, Name: "file-" + string(h[:2]) + ".png", Where: "Easter (Worship)"})
		}
		a.backupStatus.mu.Lock()
		defer a.backupStatus.mu.Unlock()
		s := a.backupStatus.current(a.DB, mainBackups)
		at := o.at
		s.LastGood = &at
		s.reviewed(r, s.doubtful(), searching)
		a.backupStatus.set(a.DB, mainBackups, s, "")
	}
	lost(true, one, two)
	o.after(0)
	lost(false, one, two)
	o.after(0, "ann@x.org: 2 uploaded files are lost")
	if !strings.Contains(o.text, "- file-a1.png, Easter (Worship) (9 bytes)\n- file-a2.png") {
		t.Fatalf("the email says: %s", o.text)
	}
	o.restart()
	o.after(72 * anHour)
	lost(false, one, two, three)
	o.after(0, "ann@x.org: 1 uploaded file is lost")
	if strings.Contains(o.text, "file-a1") {
		t.Fatalf("only the new one belongs in it: %s", o.text)
	}
	// One that came back and is lost again is news.
	lost(false, two, three)
	o.after(0)
	lost(false, one, two, three)
	o.after(0, "ann@x.org: 1 uploaded file is lost")
}

func TestLowSpaceIsEmailedOnce(t *testing.T) {
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org")
	free := map[string]int64{a.Config.BackupDir: 100 * gb}
	fakeDisks(t, free)
	nightlyOnce(a) // makes the backup folder
	look := func(has int64) {
		if free[a.Config.BackupDir] = has; has < 0 {
			delete(free, a.Config.BackupDir)
		}
		a.checkMainSpace()
	}
	const low = "ann@x.org: The backup disk is low on space"
	o.after(0)
	look(5)
	o.after(0, low)
	for _, has := range []int64{-1, 5, 100 * gb, 5, 100 * gb} {
		look(has)
		o.after(anHour)
	}
	o.restart()
	o.after(23 * anHour)
	look(5) // room for less than a day
	o.after(0)
	look(100 * gb)
	o.after(0)
	o.after(24 * anHour)
	look(5)
	o.after(0, low)
}

func TestOneEmailForASharedDisk(t *testing.T) {
	for _, first := range backupPlaces {
		a := testApp(t)
		o := emailApp(t, a, "ann@x.org")
		measure := func(place backupPlace, disk string) {
			a.spaceMeasured(place, &spaceMeasure{folder: "/" + string(place), disk: disk, free: 5, total: 500 * gb, need: gb})
		}
		// One is measured, and emailed about, before the other.
		subject := map[backupPlace]string{mainBackups: "ann@x.org: The backup disk is low on space", secondCopyBackups: "ann@x.org: The Second Copy disk is low on space"}
		measure(first, "one")
		o.after(0, subject[first])
		for _, place := range backupPlaces {
			measure(place, "one")
		}
		o.after(0)

		// Both at once.
		o.a = testApp(t)
		a = o.a
		o = emailApp(t, a, "ann@x.org")
		for _, place := range backupPlaces {
			measure(place, "one")
		}
		o.after(0, subject[mainBackups])
		if !strings.Contains(o.text, "the next backup and its Second Copy need about 2.2 GB") {
			t.Fatalf("the email says: %s", o.text)
		}
		o.restart()
		o.after(48 * anHour)
	}
	// Two disks are two emails.
	a := testApp(t)
	o := emailApp(t, a, "ann@x.org")
	for _, place := range backupPlaces {
		a.spaceMeasured(place, &spaceMeasure{folder: "/" + string(place), disk: string(place), free: 5, total: 500 * gb})
	}
	o.after(0, "ann@x.org: The backup disk is low on space", "ann@x.org: The Second Copy disk is low on space")
}

// The server going down doesn't wait for the emails that are left.
func TestStoppingSendsNoMoreEmails(t *testing.T) {
	a := testApp(t)
	emailApp(t, a, "ann@x.org", "bob@x.org")
	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	stop := make(chan struct{})
	sent := 0
	a.emailRound(stop, now(), func(_, _, _ string) error { sent++; close(stop); return nil })
	if sent != 1 {
		t.Fatalf("%d emails sent, want 1", sent)
	}
}

// Backups go on while an email is being sent to a mail server that doesn't answer.
func TestSendingHoldsNoBackupUp(t *testing.T) {
	a := testApp(t)
	emailApp(t, a, "ann@x.org")
	a.backupFailed(mainBackups, errDisk)
	a.backupFailed(mainBackups, errDisk)
	a.emailRound(nil, now(), func(_, _, _ string) error {
		if _, err := RunBackup(a); err != nil { // hangs if sending holds a lock
			t.Error(err)
		}
		if a.emails.failure(a.DB) != nil {
			t.Error("nothing has failed")
		}
		return nil
	})
	if a.BackupStatus(mainBackups).Failure != nil {
		t.Fatal("the backup didn't count")
	}
}
