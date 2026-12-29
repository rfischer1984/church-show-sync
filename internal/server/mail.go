package server

// Sending email through the church's mail server (mail_settings.go has its settings), with
// Go's own mail library.

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	// mailConnectTime is how long connecting to the mail server may take.
	mailConnectTime = 10 * time.Second
	// mailTotalTime is how long one email may take, connecting included.
	mailTotalTime = 30 * time.Second
)

var (
	// errEmailOff: no mail server is saved.
	errEmailOff = apiErr(http.StatusConflict, "Email isn't set up yet. Fill in the mail server and save first.")
	// errMailPassword: the saved settings need a password this server doesn't have for them.
	errMailPassword = apiErr(http.StatusConflict, "The mail password isn't saved for this mail server. Type it again and save.")
)

// SendEmail sends one plain-text email to one address with the saved settings. It takes up to
// mailTotalTime, so never call it inside DB.Run. errEmailOff means email isn't set up. A
// problem with the mail server is an *APIError whose text can be shown to an admin; it never
// has the password in it.
func (a *App) SendEmail(to, subject, text string) error {
	var m *mailSettings
	var password string
	if err := a.DB.Run(func(c *Conn) (err error) {
		if m, err = mailRow(c); err != nil || m == nil {
			return err
		}
		password, err = mailPassword(a.Config, m.mailLogin)
		return err
	}); err != nil {
		return err
	}
	if m == nil {
		return errEmailOff
	}
	if m.User != "" && password == "" {
		return errMailPassword
	}
	message, err := mailMessage(m.From, to, subject, text, time.Now())
	if err != nil {
		return err
	}
	return m.deliver(password, to, message)
}

// mailProblem is an answer about the mail server, fit to show an admin.
func mailProblem(format string, args ...any) error {
	return apiErr(http.StatusUnprocessableEntity, fmt.Sprintf(format, args...))
}

// deliver hands a finished message to the mail server.
func (m *mailSettings) deliver(password, to string, message []byte) error {
	deadline := time.Now().Add(mailTotalTime)
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(m.Host, strconv.FormatInt(m.Port, 10)), mailConnectTime)
	if err != nil {
		return mailProblem("Couldn't connect to %s on port %d. Check the mail server and port.", m.Host, m.Port)
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if m.Security == mailPlain {
		// Checked when it was saved too; a name can point somewhere else since.
		if addr, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !addr.IP.IsLoopback() {
			return mailProblem("%s isn't on the same computer as the sync server, so nothing was sent without encryption. Choose TLS or STARTTLS.", m.Host)
		}
	}
	secure := &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12}
	if m.Security == mailTLS {
		tc := tls.Client(conn, secure)
		if err := tc.Handshake(); err != nil {
			return m.tlsProblem(err)
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		return m.problem(err)
	}
	// Some mail services turn away the library's own greeting, "localhost".
	if err := c.Hello(m.From[strings.LastIndexByte(m.From, '@')+1:]); err != nil {
		return m.problem(err)
	}
	if m.Security == mailSTARTTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return mailProblem("%s doesn't offer STARTTLS on this port, so nothing was sent. Check the port, or choose TLS.", m.Host)
		}
		if err := c.StartTLS(secure); err != nil {
			return m.tlsProblem(err)
		}
	}
	if m.User != "" {
		if _, ways := c.Extension("AUTH"); !slices.Contains(strings.Fields(strings.ToUpper(ways)), "PLAIN") {
			return mailProblem("%s doesn't accept sign-in with a user name and password on this port.", m.Host)
		}
		if err := c.Auth(smtp.PlainAuth("", m.User, password, m.Host)); err != nil {
			// Its words are left out: a mail server may repeat what it was sent.
			var reply *textproto.Error
			if errors.As(err, &reply) {
				return mailProblem("%s didn't accept the user name or password. Some mail services need an app password made just for this.", m.Host)
			}
			return m.problem(err)
		}
	}
	if err := c.Mail(m.From); err != nil {
		return m.problem(err)
	}
	if err := c.Rcpt(to); err != nil {
		return m.problem(err)
	}
	w, err := c.Data()
	if err != nil {
		return m.problem(err)
	}
	if _, err := w.Write(message); err != nil {
		return m.problem(err)
	}
	if err := w.Close(); err != nil {
		return m.problem(err)
	}
	// The mail server has the email now, so how the goodbye goes doesn't matter.
	_ = c.Quit()
	return nil
}

// problem puts a failed conversation with the mail server in words.
func (m *mailSettings) problem(err error) error {
	var reply *textproto.Error
	var timeout net.Error
	switch {
	case errors.As(err, &reply):
		said := []rune(oneLine(reply.Msg))
		return mailProblem("%s refused the email: %d %s", m.Host, reply.Code, string(said[:min(len(said), 300)]))
	case errors.As(err, &timeout) && timeout.Timeout():
		return mailProblem("%s took too long to answer. Check the port and security. Port 465 usually needs TLS, and port 587 STARTTLS.", m.Host)
	}
	return mailProblem("The connection to %s ended before the email was sent. Check the port and security. Port 465 usually needs TLS, and port 587 STARTTLS.", m.Host)
}

// tlsProblem puts a failure to encrypt the connection in words.
func (m *mailSettings) tlsProblem(err error) error {
	var cert *tls.CertificateVerificationError
	var timeout net.Error
	if errors.As(err, &cert) {
		return mailProblem("%s didn't show a certificate this server trusts, so nothing was sent. Check the mail server's name.", m.Host)
	}
	if errors.As(err, &timeout) && timeout.Timeout() {
		return m.problem(err)
	}
	return mailProblem("Couldn't start an encrypted connection to %s, so nothing was sent. Check the port and security. Port 465 usually needs TLS, and port 587 STARTTLS.", m.Host)
}

// oneLine is s with every run of spaces, line breaks and control characters as one space, so
// text put in a header can't start another one.
func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

// mailMessage is a plain-text email ready to send.
func mailMessage(from, to, subject, text string, at time.Time) ([]byte, error) {
	var b bytes.Buffer
	for _, h := range [][2]string{
		{"From", (&mail.Address{Name: "Church Show Sync", Address: from}).String()},
		{"To", (&mail.Address{Address: to}).String()},
		{"Subject", mime.QEncoding.Encode("utf-8", oneLine(subject))},
		{"Date", at.Format(time.RFC1123Z)},
		{"Message-ID", "<" + rand.Text() + from[strings.LastIndexByte(from, '@'):] + ">"},
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		b.WriteString(h[0] + ": " + oneLine(h[1]) + "\r\n")
	}
	b.WriteString("\r\n")
	q := quotedprintable.NewWriter(&b)
	if _, err := io.WriteString(q, text); err != nil {
		return nil, err
	}
	if err := q.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
