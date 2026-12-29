package conformance

// The emails to the admins about backups, as the mail server gets them. When reminders and
// retries are due is in internal/server/backup_emails_test.go.

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waitFor waits until this many emails came in all, and gives them as "address: subject".
func (b *mailbox) waitFor(n int) []string {
	b.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for len(b.got()) < n && time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
	}
	out := []string{}
	for _, m := range b.got() {
		h, _ := m.read(b.t)
		out = append(out, strings.Join(m.to, ",")+": "+h.Get("Subject"))
	}
	if len(out) != n {
		b.t.Fatalf("%d emails, want %d: %q", len(out), n, out)
	}
	return out
}

func (b *mailbox) text(i int) string {
	b.t.Helper()
	_, text := b.got()[i].read(b.t)
	return text
}

func (s *setSetup) failingBackUp() {
	s.t.Helper()
	expect(s.t, s.call("POST", backupsURL, s.adminPage, nil), 500, "Back Up Now")
}

// emailTrouble is why the last email failed, as the page shows it, or nil.
func (s *setSetup) emailTrouble() any {
	s.t.Helper()
	r := s.call("GET", emailURL, s.adminPage, nil)
	expect(s.t, r, 200, "email settings")
	return get(r.V, "failure", "reason")
}

func TestAdminsAreEmailedWhenBackupsFailAndRecover(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	s.account("off@x.org", "Off", true)
	s.cli("", "user", "disable", "off@x.org")
	s.account("sam@x.org", "Sam", true)
	s.saveEmail(box.settings(nil))
	s.firstBackup()
	_, hash := s.upload(s.pat, []byte("a picture"))
	unblock := blockFolder(t, filepath.Dir(s.backupFile(hash)))

	// A lone failure that recovers sends nothing; two in a row send one email to each admin.
	s.failingBackUp()
	unblock()
	s.backUp()
	s.remove(s.backupFile(hash))
	unblock = blockFolder(t, filepath.Dir(s.backupFile(hash)))
	s.failingBackUp()
	s.failingBackUp()
	eq(t, box.waitFor(2), []string{"admin@x.org: Backups are failing", "sam@x.org: Backups are failing"})
	reason := s.status(s.backups(), "failure").(map[string]any)["reason"].(string)
	for _, words := range []string{"Reason: " + reason, "(2 tries)", "Last good backup: ", "press Back Up Now"} {
		if !strings.Contains(box.text(0), words) {
			t.Fatalf("the email doesn't say %q: %s", words, box.text(0))
		}
	}

	// More failures send nothing: here, from the command beside the server, or after a restart.
	s.failingBackUp()
	cmd := exec.Command(serverBin, "backup")
	cmd.Env = s.env()
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the command should fail: %s", out)
	}
	s.restart()
	s.backupsWhen("another try", func(v any) bool { return get(v, "status", "main", "failure", "tries") == 5.0 })
	s.failingBackUp()

	unblock()
	s.backUp()
	eq(t, box.waitFor(4)[2:], []string{"admin@x.org: Backups are working again", "sam@x.org: Backups are working again"})
	s.restart()
	s.backUp()
	expect(t, s.testEmail(), 200, "test email")
	box.waitFor(5) // only the test is new
}

func TestSecondCopyFailureIsEmailed(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	s.saveEmail(box.settings(nil))
	dir, _ := s.onDrive("a picture")
	move(t, dir, dir+"-away")
	for tries := 1.0; tries <= 2; tries++ {
		s.backUp()
		s.backupsWhen("a failed copy", func(v any) bool {
			n, _ := get(v, "status", "second_copy", "failure", "tries").(float64)
			return n >= tries && get(v, "second_copy", "running") == false
		})
	}
	eq(t, box.waitFor(1), []string{"admin@x.org: The Second Copy is failing"})
	move(t, dir+"-away", dir)
	s.backUp()
	eq(t, box.waitFor(2)[1], "admin@x.org: The Second Copy is working again")
}

func TestLostFilesAreInOneEmail(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	s.saveEmail(box.settings(nil))
	s.backupsWhen("the first check", checked)
	for _, text := range []string{"one", "two"} {
		_, hash := s.upload(s.pat, []byte(text))
		s.remove(s.liveFile(hash))
	}
	s.backUp()
	eq(t, box.waitFor(1), []string{"admin@x.org: 2 uploaded files are lost"})
	if n := strings.Count(box.text(0), "- Not in use now. Uploaded by Pat Lee (3 bytes)"); n != 2 {
		t.Fatalf("the email names %d files: %s", n, box.text(0))
	}
	s.restart()
	_, hash := s.upload(s.pat, []byte("three"))
	s.remove(s.liveFile(hash))
	s.backUp()
	eq(t, box.waitFor(2)[1], "admin@x.org: 1 uploaded file is lost")
}

// lostFile makes the server email about a Lost File, and waits until the mail server has the email.
func (s *setSetup) lostFile(box *mailbox) {
	s.t.Helper()
	s.saveEmail(box.settings(nil))
	s.backupsWhen("the first check", checked)
	_, hash := s.upload(s.pat, []byte("one"))
	s.remove(s.liveFile(hash))
	s.backUp()
	eq(s.t, box.waitFor(1), []string{"admin@x.org: 1 uploaded file is lost"})
}

func TestStoppingRemembersTheEmailThatWasJustSent(t *testing.T) {
	for name, set := range map[string]func(*mailbox){
		"a slow answer":  func(b *mailbox) { b.slow = 2 * time.Second },
		"a slow goodbye": func(b *mailbox) { b.slowBye = 20 * time.Second },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := setNew(t)
			box := newMailbox(t, set)
			s.lostFile(box)
			s.restart()
			expect(t, s.testEmail(), 200, "test email")
			eq(t, box.waitFor(2)[1], "admin@x.org: Test email from Church Show Sync", "the first email isn't sent again")
		})
	}
}

// The server can't know whether that email arrived, so it sends it again.
func TestStoppingDoesntWaitForADeadMailServer(t *testing.T) {
	t.Parallel()
	s := setNew(t)
	box := newMailbox(t, func(b *mailbox) { b.slow = time.Minute })
	s.lostFile(box)
	start := time.Now()
	s.stop()
	if d := time.Since(start); d > 7*time.Second {
		t.Fatalf("stopping took %v", d)
	}
	s.start()
	eq(t, box.waitFor(2)[1], "admin@x.org: 1 uploaded file is lost")
}

func TestLowDiskSpaceIsEmailed(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	s.saveEmail(box.settings(nil))
	s.firstBackup()
	_, hash := s.upload(s.pat, []byte("a video"))
	blockFolder(t, filepath.Dir(s.backupFile(hash))) // so the huge file is never copied
	s.stop()
	const huge = 8 << 40
	if err := os.Truncate(s.liveFile(hash), huge); err != nil {
		t.Skipf("this disk can't hold a file with a hole: %v", err)
	}
	s.exec("UPDATE blobs SET size = ?1 WHERE hash = ?2", int64(huge), hash)
	s.start()
	eq(t, box.waitFor(1), []string{"admin@x.org: The backup disk is low on space"})
	s.restart()
	s.backupsWhen("the warning after a restart", func(v any) bool { return get(v, "low_space", "main") != nil })
	expect(t, s.testEmail(), 200, "test email")
	box.waitFor(2) // only the test is new
}

func TestBrokenMailServerShowsAndIsTriedAgain(t *testing.T) {
	s := setNew(t)
	full := newMailbox(t, func(b *mailbox) { b.refuse = "552 mailbox full" })
	s.saveEmail(full.settings(nil))
	eq(t, s.emailTrouble(), nil)
	s.firstBackup()
	_, hash := s.upload(s.pat, []byte("a picture"))
	unblock := blockFolder(t, filepath.Dir(s.backupFile(hash)))
	s.failingBackUp()
	s.failingBackUp()
	const why = "127.0.0.1 refused the email: 552 mailbox full"
	deadline := time.Now().Add(15 * time.Second)
	for s.emailTrouble() == nil && time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
	}
	eq(t, s.emailTrouble(), why)
	s.restart()
	eq(t, s.emailTrouble(), why, "it's saved")
	s.backupsWhen("another try", func(v any) bool { return get(v, "status", "main", "failure", "tries") == 3.0 })

	// Settings that work send what's still due at once.
	box := newMailbox(t, nil)
	s.saveEmail(box.settings(nil))
	box.waitFor(1)
	for s.emailTrouble() != nil && time.Now().Before(deadline.Add(15*time.Second)) {
		time.Sleep(30 * time.Millisecond)
	}
	eq(t, s.emailTrouble(), nil)
	unblock()
	s.backUp()
	box.waitFor(2)

	// Send Test Email counts too, both ways.
	s.saveEmail(full.settings(nil))
	errorIs(t, s.testEmail(), 422, why)
	eq(t, s.emailTrouble(), why)
	s.saveEmail(box.settings(nil))
	expect(t, s.testEmail(), 200, "test email")
	eq(t, s.emailTrouble(), nil)
}

// A mail server that takes the connection and says nothing holds up neither a backup nor stopping.
func TestSilentMailServerHoldsNothingUp(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	connected := make(chan net.Conn, 10)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connected <- conn
		}
	}()
	s := setNew(t)
	s.saveEmail(M{"host": "127.0.0.1", "port": ln.Addr().(*net.TCPAddr).Port, "security": "none", "user": "", "from": "sync@church.example"})
	s.firstBackup()
	_, hash := s.upload(s.pat, []byte("a picture"))
	unblock := blockFolder(t, filepath.Dir(s.backupFile(hash)))
	s.failingBackUp()
	s.failingBackUp()
	select {
	case conn := <-connected:
		defer conn.Close()
	case <-time.After(15 * time.Second):
		t.Fatal("no email was tried")
	}
	start := time.Now()
	unblock()
	s.backUp()
	s.stop()
	if took := time.Since(start); took > 8*time.Second {
		t.Fatalf("a backup and stopping took %v", took)
	}
}
