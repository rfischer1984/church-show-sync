package conformance

// The admin page's email settings (/v1/admin/email) and Send Test Email, against a small mail
// server on this computer.

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"io"
	"io/fs"
	"math/big"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const emailURL = "/v1/admin/email"
const mailUser, mailPassword = "sync@church.example", "mail pass-word 9731"

// mailbox is a mail server on this computer that keeps what it's sent. Set its fields before
// anything connects.
type mailbox struct {
	t    *testing.T
	ln   net.Listener
	port int
	// tls is its certificate: used from the first byte, or after STARTTLS when starttls is set.
	tls      *tls.Config
	starttls bool
	// auth is the ways to sign in it offers ("PLAIN" unless set; "-" for none).
	auth string
	// refuse is its answer to an email, in place of taking it.
	refuse string
	// slow is how long it takes to answer once it has an email, and slowBye to answer the goodbye.
	slow, slowBye time.Duration

	mu       sync.Mutex
	messages []mailed
	lines    []string // every line it was sent, signing in included
}

// mailed is one email as the mail server got it.
type mailed struct {
	from string
	to   []string
	raw  string
}

func (m mailed) read(t *testing.T) (mail.Header, string) {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(m.raw))
	if err != nil {
		t.Fatalf("the email can't be read: %v\n%s", err, m.raw)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil {
		t.Fatal(err)
	}
	return msg.Header, string(body)
}

func newMailbox(t *testing.T, set func(*mailbox)) *mailbox {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &mailbox{t: t, ln: ln, port: ln.Addr().(*net.TCPAddr).Port, auth: "PLAIN"}
	if set != nil {
		set(b)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go b.talk(conn)
		}
	}()
	return b
}

func (b *mailbox) talk(conn net.Conn) {
	defer func() { conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	secure := false
	if b.tls != nil && !b.starttls {
		conn, secure = tls.Server(conn, b.tls), true
	}
	r := bufio.NewReader(conn)
	say := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
	say("220 mail.test ready")
	var m mailed
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		b.mu.Lock()
		b.lines = append(b.lines, line)
		b.mu.Unlock()
		verb, rest, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO":
			say("250-mail.test")
			if b.starttls && !secure {
				say("250-STARTTLS")
			}
			if b.auth != "-" {
				say("250-AUTH " + b.auth)
			}
			say("250 8BITMIME")
		case "STARTTLS":
			say("220 go ahead")
			conn, secure = tls.Server(conn, b.tls), true
			r = bufio.NewReader(conn)
		case "AUTH":
			way, coded, _ := strings.Cut(rest, " ")
			if !slices.Contains(strings.Fields(b.auth), way) {
				say("504 not that way")
				continue
			}
			given := unbase64(coded)
			if way == "LOGIN" {
				for _, ask := range []string{"Username:", "Password:"} {
					say("334 " + base64.StdEncoding.EncodeToString([]byte(ask)))
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					given += "\x00" + unbase64(strings.TrimSpace(line))
				}
			}
			if given != "\x00"+mailUser+"\x00"+mailPassword {
				say("535 bad sign-in " + strings.ReplaceAll(given, "\x00", " "))
				continue
			}
			say("235 ok")
		case "MAIL":
			m = mailed{from: address(rest)}
			say("250 ok")
		case "RCPT":
			m.to = append(m.to, address(rest))
			say("250 ok")
		case "DATA":
			say("354 go on")
			var raw strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				raw.WriteString(strings.TrimPrefix(l, "."))
			}
			if b.refuse != "" {
				say(b.refuse)
				continue
			}
			m.raw = raw.String()
			b.mu.Lock()
			b.messages = append(b.messages, m)
			b.mu.Unlock()
			time.Sleep(b.slow)
			say("250 taken")
		case "QUIT":
			time.Sleep(b.slowBye)
			say("221 bye")
			return
		default:
			say("502 what")
		}
	}
}

func unbase64(s string) string {
	b, _ := base64.StdEncoding.DecodeString(s)
	return string(b)
}

func address(s string) string {
	_, s, _ = strings.Cut(s, "<")
	s, _, _ = strings.Cut(s, ">")
	return s
}

func (b *mailbox) got() []mailed {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.messages)
}

// signIns is how many times something tried to sign in.
func (b *mailbox) signIns() (n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, l := range b.lines {
		if strings.HasPrefix(l, "AUTH") {
			n++
		}
	}
	return n
}

// settings is the email settings that reach this mail server, with some changed.
func (b *mailbox) settings(change M) M {
	v := M{"host": "127.0.0.1", "port": b.port, "security": "none", "user": mailUser, "password": mailPassword, "from": "sync@church.example"}
	for k, x := range change {
		if x == nil {
			delete(v, k)
		} else {
			v[k] = x
		}
	}
	return v
}

func (s *setSetup) saveEmail(body M) any {
	s.t.Helper()
	r := s.json("PUT", emailURL, s.adminPage, body)
	expect(s.t, r, 200, "save email settings")
	return r.V
}

func (s *setSetup) testEmail() Res {
	s.t.Helper()
	return s.call("POST", emailURL+"/test", s.adminPage, nil)
}

func TestSendTestEmail(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	s.account("sam@x.org", "Sam", true)
	eq(t, get(s.call("GET", emailURL, s.adminPage, nil).V, "host"), "")
	errorIs(t, s.testEmail(), 409, "Email isn't set up yet. Fill in the mail server and save first.")

	v := s.saveEmail(box.settings(nil))
	eq(t, get(v, "host"), "127.0.0.1")
	eq(t, get(v, "port"), box.port)
	eq(t, get(v, "security"), "none")
	eq(t, get(v, "user"), mailUser)
	eq(t, get(v, "from"), "sync@church.example")
	eq(t, get(v, "password_saved"), true)
	eq(t, get(v, "updated_by"), "Admin")

	r := s.testEmail()
	expect(t, r, 200, "test email")
	eq(t, r.V, M{"sent_to": "admin@x.org"})
	// Only the admin who pressed it gets it, not the other admin.
	got := box.got()
	eq(t, len(got), 1)
	eq(t, got[0].from, "sync@church.example")
	eq(t, got[0].to, []string{"admin@x.org"})
	h, body := got[0].read(t)
	eq(t, h.Get("Subject"), "Test email from Church Show Sync")
	eq(t, h.Get("To"), "<admin@x.org>")
	eq(t, h.Get("From"), `"Church Show Sync" <sync@church.example>`)
	if when, err := h.Date(); err != nil || time.Since(when) > time.Minute {
		t.Fatalf("the date is %v, %v", when, err)
	}
	if !strings.Contains(body, "Email from your sync server works.") {
		t.Fatalf("the email says: %s", body)
	}

	// It still works after a restart.
	s.restart()
	expect(t, s.testEmail(), 200, "test email after a restart")
	eq(t, len(box.got()), 2)
}

func TestEmailRefusesOtherApps(t *testing.T) {
	s := setNew(t)
	patPage := s.login("pat@x.org", "suite-admin", "Admin page")
	for _, route := range [][2]string{{"GET", emailURL}, {"PUT", emailURL}, {"POST", emailURL + "/test"}} {
		method, uri := route[0], route[1]
		errorIs(t, s.json(method, uri, "", M{}), 401, "Sign in first.")
		errorIs(t, s.json(method, uri, patPage, M{}), 403, "Only the server's admin can do that.")
		errorIs(t, s.json(method, uri, s.admin, M{}), 403, "This app can't use that address. Use the server's admin page.")
	}
}

func TestEmailSettingsAreChecked(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	const line = "sync@church.example\r\nBcc: other@x.org"
	for _, c := range []struct {
		change M
		want   string
	}{
		{M{"host": "smtp.church.example"}, "Email without encryption only works with a mail server on the same computer as the sync server. Choose TLS or STARTTLS."},
		{M{"host": "127.0.0.1.church.example"}, "Email without encryption only works with a mail server on the same computer as the sync server. Choose TLS or STARTTLS."},
		{M{"host": "http://smtp.church.example/"}, "Type the mail server's name, like smtp.example.org, with no spaces or port."},
		{M{"host": "smtp.church.example:587"}, "Type the mail server's name, like smtp.example.org, with no spaces or port."},
		{M{"host": "127.0.0.1\r\nx"}, "Type the mail server's name, like smtp.example.org, with no spaces or port."},
		{M{"port": 0}, "Port must be a whole number from 1 to 65,535."},
		{M{"port": 65536}, "Port must be a whole number from 1 to 65,535."},
		{M{"security": "ssl"}, "Security must be tls, starttls or none."},
		{M{"from": "sync"}, "Enter a From address like sync@example.org."},
		{M{"from": "Sync <sync@church.example>"}, "Enter a From address like sync@example.org."},
		{M{"from": line}, "Enter a From address like sync@example.org."},
		{M{"user": line}, "The user name can't have line breaks or other control characters."},
		{M{"password": "a\r\nb"}, "The mail password can't have line breaks or other control characters."},
		{M{"password": 97311379}, "The mail password must be text."},
		{M{"password": nil}, "Type the mail password."},
		{M{"password": ""}, "Type the mail password."},
		{M{"user": ""}, "Type the user name that goes with the mail password."},
	} {
		errorIs(t, s.json("PUT", emailURL, s.adminPage, box.settings(c.change)), 400, c.want)
	}
	eq(t, get(s.call("GET", emailURL, s.adminPage, nil).V, "host"), "", "nothing was saved")
}

func TestMailServerWithoutSignIn(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, func(b *mailbox) { b.auth = "-" })
	v := s.saveEmail(box.settings(M{"user": "", "password": nil}))
	eq(t, get(v, "password_saved"), false)
	expect(t, s.testEmail(), 200, "test email")
	eq(t, box.signIns(), 0)
}

// Microsoft 365 offers LOGIN and not PLAIN.
func TestMailServerWithOnlyLogin(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, func(b *mailbox) { b.auth = "LOGIN XOAUTH2" })
	s.saveEmail(box.settings(nil))
	expect(t, s.testEmail(), 200, "test email")
	eq(t, len(box.got()), 1)

	s.saveEmail(box.settings(M{"password": mailPassword + "x"}))
	r := s.testEmail()
	errorIs(t, r, 422, "127.0.0.1 didn't accept the user name or password. Some mail services need an app password made just for this.")
	eq(t, len(box.got()), 1)
}

func TestMailPasswordIsTypedAgainForAnotherServer(t *testing.T) {
	s := setNew(t)
	box, other := newMailbox(t, nil), newMailbox(t, nil)
	s.saveEmail(box.settings(nil))
	const again = "Type the mail password again. It's needed when the mail server, port or user name changes."
	for _, change := range []M{{"host": "localhost"}, {"port": other.port}, {"user": "else@church.example"}} {
		change["password"] = nil
		errorIs(t, s.json("PUT", emailURL, s.adminPage, box.settings(change)), 400, again)
	}
	v := s.call("GET", emailURL, s.adminPage, nil).V
	eq(t, get(v, "port"), box.port, "a refused change saves nothing")

	// The From address can change on its own.
	s.saveEmail(box.settings(M{"password": nil, "from": "office@church.example"}))
	expect(t, s.testEmail(), 200, "test email")
	eq(t, box.got()[0].from, "office@church.example")

	// Settings that changed without the page, as when a backup is restored, don't take the
	// password to the other server.
	s.exec("UPDATE mail_settings SET port = ?", other.port)
	eq(t, get(s.call("GET", emailURL, s.adminPage, nil).V, "password_saved"), false)
	errorIs(t, s.testEmail(), 409, "The mail password isn't saved for this mail server. Type it again and save.")
	eq(t, other.signIns(), 0)
}

func TestTurnEmailOff(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	s.saveEmail(box.settings(nil))
	v := s.saveEmail(M{"host": "", "port": 587, "security": "starttls", "user": "", "from": ""})
	eq(t, get(v, "host"), "")
	eq(t, get(v, "password_saved"), false)
	errorIs(t, s.testEmail(), 409, "Email isn't set up yet. Fill in the mail server and save first.")
	eq(t, filesWith(t, s.dir, mailPassword), []string{})
	eq(t, s.kindTexts("settings"), []string{"Admin turned email off", "Admin changed the email settings"})
}

// filesWith is every file under dir that has text in it.
func filesWith(t *testing.T, dir, text string) []string {
	t.Helper()
	out := []string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		if strings.Contains(string(b), text) {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMailPasswordStaysPrivate(t *testing.T) {
	s := setNew(t)
	box := newMailbox(t, nil)
	answers := []Res{
		s.json("PUT", emailURL, s.adminPage, box.settings(nil)),
		s.testEmail(),
		// A mail server that repeats what it was sent doesn't put the password in an answer.
		s.json("PUT", emailURL, s.adminPage, box.settings(M{"password": mailPassword + "x"})),
		s.testEmail(),
		s.json("PUT", emailURL, s.adminPage, box.settings(nil)),
		s.call("GET", emailURL, s.adminPage, nil),
		s.call("GET", settingsURL, s.adminPage, nil),
		s.call("GET", activityURL, s.adminPage, nil),
		s.call("POST", backupsURL, s.adminPage, nil),
	}
	errorIs(t, answers[3], 422, "127.0.0.1 didn't accept the user name or password. Some mail services need an app password made just for this.")
	for i, r := range answers {
		if strings.Contains(string(r.Bytes), mailPassword) {
			t.Fatalf("answer %d has the mail password: %s", i, r.Bytes)
		}
	}
	s.cli("", "backup")
	s.stop()
	if strings.Contains(s.log.String(), mailPassword) {
		t.Fatalf("the log has the mail password:\n%s", s.log)
	}
	// Everything under the server's folder: the database, its log and both backups.
	eq(t, filesWith(t, s.dir, mailPassword), []string{"data/mail-password.json"})
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(s.dir, "data", "mail-password.json"))
		if err != nil {
			t.Fatal(err)
		}
		eq(t, info.Mode().Perm().String(), "-rw-------")
	}
}

func TestMailServerProblems(t *testing.T) {
	s := setNew(t)
	closed := newMailbox(t, nil)
	closed.ln.Close()
	s.saveEmail(closed.settings(nil))
	r := s.testEmail()
	expect(t, r, 422, "nothing there")
	if text := get(r.V, "error").(string); !strings.HasPrefix(text, "Couldn't connect to 127.0.0.1 on port ") {
		t.Fatal(text)
	}

	full := newMailbox(t, func(b *mailbox) { b.refuse = "552 mailbox full" })
	s.saveEmail(full.settings(nil))
	errorIs(t, s.testEmail(), 422, "127.0.0.1 refused the email: 552 mailbox full")

	other := newMailbox(t, func(b *mailbox) { b.auth = "XOAUTH2" })
	s.saveEmail(other.settings(nil))
	errorIs(t, s.testEmail(), 422, "127.0.0.1 doesn't accept sign-in with a user name and password on this port.")

	// No encryption when it was asked for: nothing is sent.
	plain := newMailbox(t, nil)
	s.saveEmail(plain.settings(M{"security": "starttls"}))
	errorIs(t, s.testEmail(), 422, "127.0.0.1 doesn't offer STARTTLS on this port, so nothing was sent. Check the port, or choose TLS.")
	eq(t, plain.signIns(), 0)
}

// certificate is one for 127.0.0.1 that only the file it's written to vouches for.
func certificate(t *testing.T) (*tls.Config, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mail.test"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}, file
}

func TestMailServerCertificate(t *testing.T) {
	conf, file := certificate(t)
	direct := newMailbox(t, func(b *mailbox) { b.tls = conf })
	upgraded := newMailbox(t, func(b *mailbox) { b.tls, b.starttls = conf, true })
	boxes := map[string]*mailbox{"tls": direct, "starttls": upgraded}

	t.Run("unknown", func(t *testing.T) {
		s := setNew(t)
		for security, box := range boxes {
			s.saveEmail(box.settings(M{"security": security}))
			errorIs(t, s.testEmail(), 422, "127.0.0.1 didn't show a certificate this server trusts, so nothing was sent. Check the mail server's name.")
			eq(t, box.signIns(), 0)
		}
	})
	t.Run("trusted", func(t *testing.T) {
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			t.Skip("SSL_CERT_FILE isn't used here")
		}
		s := setNew(t, "SSL_CERT_FILE="+file)
		for security, box := range boxes {
			s.saveEmail(box.settings(M{"security": security}))
			expect(t, s.testEmail(), 200, security)
			eq(t, len(box.got()), 1, security)
			eq(t, box.signIns(), 1, security)
		}
	})
}
