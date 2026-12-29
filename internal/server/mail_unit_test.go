package server

import (
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"testing"
	"time"
)

// A mail server that takes the connection and never says anything.
func TestMailTimeLimit(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := int64(ln.Addr().(*net.TCPAddr).Port)
	for _, security := range []string{mailPlain, mailTLS} {
		m := &mailSettings{mailLogin: mailLogin{Host: "127.0.0.1", Port: port}, Security: security, From: "sync@church.example"}
		start := time.Now()
		err = m.deliver("", "admin@x.org", nil, 200*time.Millisecond)
		if err == nil || !strings.HasPrefix(err.Error(), "127.0.0.1 took too long to answer.") {
			t.Fatalf("%s: %v", security, err)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Fatalf("%s: gave up after %v", security, took)
		}
	}
}

func TestMailSubjectStaysOneHeader(t *testing.T) {
	for subject, want := range map[string]string{
		"Backup failed\r\nBcc: other@x.org\r\n\r\nHello": "Backup failed Bcc: other@x.org Hello",
		"Sauvegarde \u00e9chou\u00e9e\nBcc: other@x.org": "Sauvegarde \u00e9chou\u00e9e Bcc: other@x.org",
	} {
		b, err := mailMessage("sync@church.example", "admin@x.org", subject, "The body.", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		msg, err := mail.ReadMessage(strings.NewReader(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		if msg.Header.Get("Bcc") != "" {
			t.Fatalf("the subject added a header:\n%s", b)
		}
		got, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
}

func TestLoginAuthKeepsThePassword(t *testing.T) {
	for _, c := range []struct {
		host   string
		server smtp.ServerInfo
		ok     bool
	}{
		{"smtp.church.example", smtp.ServerInfo{Name: "smtp.church.example", TLS: true}, true},
		{"smtp.church.example", smtp.ServerInfo{Name: "smtp.church.example"}, false},
		{"smtp.church.example", smtp.ServerInfo{Name: "other.example", TLS: true}, false},
		{"localhost", smtp.ServerInfo{Name: "localhost"}, true},
	} {
		if _, _, err := (&loginAuth{host: c.host}).Start(&c.server); (err == nil) != c.ok {
			t.Errorf("%s to %+v: %v", c.host, c.server, err)
		}
	}
}
