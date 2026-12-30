package server

// The Settings page's Email card: the church's mail server, so the server can email its
// admins, and Send Test Email. Email is optional: with no mail server saved, nothing is sent.
//
// The password never goes in an answer, a log line, an activity line or the database. It's in
// its own file in the data folder (mailPasswordFile), which backups don't copy, together with
// the mail server, port and user name it was typed for. It's only ever used for those, so
// settings that change another way, such as by a restore, can't send it to a different server.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// How the connection to the mail server is encrypted. mailPlain (not at all) is only for a
// mail server on this computer (onThisComputer).
const (
	mailTLS      = "tls"
	mailSTARTTLS = "starttls"
	mailPlain    = "none"
)

// mailLogin is who signs in where: what the password was typed for.
type mailLogin struct {
	Host string `json:"host"`
	Port int64  `json:"port"`
	User string `json:"user"`
}

// mailSettings is the saved email settings. User is "" for a mail server that needs no sign-in.
type mailSettings struct {
	mailLogin
	Security  string
	From      string
	Updated   int64
	UpdatedBy string
}

// EmailInfo is the email settings as the page shows them. Host is "" when email isn't set up.
// PasswordSaved is false when User needs a password and it has to be typed again.
type EmailInfo struct {
	Host          string `json:"host"`
	Port          int64  `json:"port"`
	Security      string `json:"security"`
	User          string `json:"user"`
	From          string `json:"from"`
	PasswordSaved bool   `json:"password_saved"`
	Updated       *int64 `json:"updated,omitempty"`
	UpdatedBy     string `json:"updated_by,omitempty"`
	// Failure is null unless the newest email couldn't be sent.
	Failure *EmailFailure `json:"failure"`
}

// EmailSave is a save's body: every setting. An empty host turns email off. Password is left
// out to keep the saved one. It's a Value so a wrong one isn't repeated in the error.
type EmailSave struct {
	Host     string `json:"host"`
	Port     int64  `json:"port"`
	Security string `json:"security"`
	User     string `json:"user"`
	Password *Value `json:"password"`
	From     string `json:"from"`
}

// EmailTested is Send Test Email's answer.
type EmailTested struct {
	SentTo string `json:"sent_to"`
}

// ------------------------------------------------------------------ the password file

const mailPasswordFile = "mail-password.json"

type savedMailPassword struct {
	mailLogin
	Password string `json:"password"`
}

// mailPassword is the password saved for this login, or "" when there's none.
func mailPassword(cfg *Config, login mailLogin) (string, error) {
	b, err := os.ReadFile(filepath.Join(cfg.Data, mailPasswordFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var saved savedMailPassword
	if json.Unmarshal(b, &saved) != nil {
		// The error could quote the file.
		return "", errors.New(mailPasswordFile + " in the data folder can't be read; type the mail password again on the Settings page")
	}
	if saved.mailLogin != login {
		return "", nil
	}
	return saved.Password, nil
}

func mailPasswordPut(cfg *Config, p savedMailPassword) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return savePrivate(cfg, mailPasswordFile, b)
}

// savePrivate writes a file in the data folder that only the server's user can read.
func savePrivate(cfg *Config, name string, b []byte) error {
	dest := filepath.Join(cfg.Data, name)
	tmp := dest + ".partial"
	_ = removeFile(tmp)
	if err := writePrivate(tmp, b); err != nil {
		_ = removeFile(tmp)
		return err
	}
	if err := renameFile(tmp, dest); err != nil {
		_ = removeFile(tmp)
		return err
	}
	return syncDir(cfg.Data)
}

func writePrivate(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return f.Close()
}

func mailPasswordClear(cfg *Config) error {
	file := filepath.Join(cfg.Data, mailPasswordFile)
	_ = removeFile(file + ".partial") // left by a save that was cut off
	err := removeFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// ------------------------------------------------------------------ checking a save

func hasControl(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

// mailHost reports whether s can be a mail server's name or IP address.
func mailHost(s string) bool {
	if _, ok := parseIP(s); ok {
		return true
	}
	return len(s) <= 253 && !strings.ContainsFunc(s, func(r rune) bool {
		return r != '.' && r != '-' && r != '_' && (r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r))
	})
}

// onThisComputer: connections to these names never leave this computer.
func onThisComputer(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// plainAddress reports whether s is just an email address, with no name or anything else.
func plainAddress(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= EmailChars && visibleASCII(s)
}

// checked is a save's settings with the password typed, "" when it was left out.
func (b *EmailSave) checked() (*mailSettings, string, error) {
	bad := func(msg string) (*mailSettings, string, error) { return nil, "", apiErr(http.StatusBadRequest, msg) }
	m := &mailSettings{Security: b.Security, From: strings.TrimSpace(b.From),
		mailLogin: mailLogin{Host: strings.ToLower(strings.TrimSpace(b.Host)), Port: b.Port, User: strings.TrimSpace(b.User)}}
	password := ""
	if b.Password != nil && b.Password.V != nil {
		var ok bool
		if password, ok = b.Password.V.(string); !ok {
			return bad("The mail password must be text.")
		}
	}
	switch {
	case !mailHost(m.Host):
		return bad("Type the mail server's name, like smtp.example.org, with no spaces or port.")
	case m.Port < 1 || m.Port > 65535:
		return bad("Port must be a whole number from 1 to 65,535.")
	case m.Security != mailTLS && m.Security != mailSTARTTLS && m.Security != mailPlain:
		return bad("Security must be tls, starttls or none.")
	case m.Security == mailPlain && !onThisComputer(m.Host):
		return bad("Email without encryption only works with a mail server on the same computer as the sync server. Choose TLS or STARTTLS.")
	case hasControl(m.User):
		return bad("The user name can't have line breaks or other control characters.")
	case hasControl(password):
		return bad("The mail password can't have line breaks or other control characters.")
	case m.User == "" && password != "":
		return bad("Type the user name that goes with the mail password.")
	case !plainAddress(m.From):
		return bad("Enter a From address like sync@example.org.")
	}
	return m, password, nil
}

// mailSave saves checked settings with the password typed ("" to keep the saved one) and
// records it. The password file is written last, inside the transaction, so a save that fails
// changes neither. If only the commit fails, the password doesn't match the settings and is
// asked for again.
func mailSave(c *Conn, cfg *Config, m *mailSettings, password string, by *User) error {
	return c.Tx(true, func() error {
		if m.User != "" && password == "" {
			before, err := mailRow(c)
			if err != nil {
				return err
			}
			if before == nil || before.User == "" {
				return apiErr(http.StatusBadRequest, "Type the mail password.")
			}
			saved, err := mailPassword(cfg, m.mailLogin)
			if err != nil {
				// Typing it again is what repairs it.
				slog.Warn("reading the mail password failed: " + err.Error())
			}
			if before.mailLogin != m.mailLogin || saved == "" {
				return apiErr(http.StatusBadRequest, "Type the mail password again. It's needed when the mail server, port or user name changes.")
			}
		}
		if err := mailPut(c, m); err != nil {
			return err
		}
		if err := activityRecord(c, m.Updated, storedEmailChanged, by.ID, activityDetail{By: by.Name}); err != nil {
			return err
		}
		switch {
		case m.User == "":
			return mailPasswordClear(cfg)
		case password != "":
			return mailPasswordPut(cfg, savedMailPassword{m.mailLogin, password})
		}
		return nil
	})
}

// mailOff forgets the mail server and its password.
func mailOff(c *Conn, cfg *Config, by *User) error {
	return c.Tx(true, func() error {
		before, err := mailRow(c)
		if err != nil {
			return err
		}
		if before != nil {
			if err := mailClear(c); err != nil {
				return err
			}
			if err := activityRecord(c, now(), storedEmailOff, by.ID, activityDetail{By: by.Name}); err != nil {
				return err
			}
		}
		return mailPasswordClear(cfg)
	})
}

// ------------------------------------------------------------------ routes

func adminEmail(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	return writeEmailInfo(a, w)
}

func writeEmailInfo(a *App, w http.ResponseWriter) error {
	failure := a.emails.failure(a.DB)
	return answerRead(a, w, serviceErr, func(c *Conn) (*EmailInfo, error) {
		m, err := mailRow(c)
		if err != nil {
			return nil, err
		}
		if m == nil {
			return &EmailInfo{Port: 587, Security: mailSTARTTLS}, nil
		}
		password, err := mailPassword(a.Config, m.mailLogin)
		if err != nil {
			slog.Warn("reading the mail password failed: " + err.Error())
		}
		return &EmailInfo{Host: m.Host, Port: m.Port, Security: m.Security, User: m.User, From: m.From,
			PasswordSaved: password != "", Updated: &m.Updated, UpdatedBy: m.UpdatedBy, Failure: failure}, nil
	})
}

func adminEmailSave(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	var body EmailSave
	if err := decodeJSON(r, &body, RequestBytes); err != nil {
		return err
	}
	save := func(c *Conn) error { return mailOff(c, a.Config, &s.User) }
	if strings.TrimSpace(body.Host) != "" {
		m, password, err := body.checked()
		if err != nil {
			return err
		}
		m.Updated, m.UpdatedBy = now(), s.User.Name
		save = func(c *Conn) error { return mailSave(c, a.Config, m, password, &s.User) }
	}
	if err := a.DB.Run(save); err != nil {
		return err
	}
	a.emails.settingsChanged()
	slog.Info("email settings changed", slog.String("by", s.User.Email))
	return writeEmailInfo(a, w)
}

// adminEmailTest sends a test email to the admin who asked, with the saved settings.
func adminEmailTest(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	err = a.SendEmail(s.User.Email, "Test email from Church Show Sync",
		"Email from your sync server works.\n\n"+s.User.Name+" sent this test from the Settings page.\n")
	a.emails.tested(a.DB, s.User.Email, err)
	if err != nil {
		slog.Warn("test email not sent: " + err.Error())
		return err
	}
	writeJSON(w, http.StatusOK, EmailTested{SentTo: s.User.Email})
	return nil
}
