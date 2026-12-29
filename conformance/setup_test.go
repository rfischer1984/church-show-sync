package conformance

// Making the first admin in the browser (/v1/setup) with the Setup Code from the server's log.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

const setupURL = "/v1/setup"

var setupCodeLine = regexp.MustCompile(`Setup Code: ([0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{4})`)

// setupCode is the Setup Code in the server's log.
func (s *T) setupCode() string {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if m := setupCodeLine.FindStringSubmatch(s.log.String()); m != nil {
			return m[1]
		}
	}
	s.t.Fatalf("no Setup Code in the log:\n%s", s.log)
	return ""
}

func firstAdmin(email, code string) M {
	return M{"name": "Pat Lee", "email": email, "password": PW, "code": code}
}

func TestSetupMakesTheFirstAdminAndSignsIn(t *testing.T) {
	s := newT(t)
	r := s.call("GET", setupURL, "", nil)
	expect(t, r, 200, "is setup needed")
	eq(t, r.V, M{"needed": true}, "nothing else is told")

	r = s.json("POST", setupURL, "", firstAdmin(" Pat@X.org ", s.setupCode()))
	expect(t, r, 201, "make the first admin")
	eq(t, get(r.V, "user", "email"), "pat@x.org")
	eq(t, get(r.V, "user", "name"), "Pat Lee")
	eq(t, get(r.V, "user", "admin"), true)
	token := get(r.V, "token").(string)
	expect(t, s.call("GET", "/v1/admin/devices", token, nil), 200, "the admin page works with the new sign-in")
	s.personal(token)
	s.login("pat@x.org", "churchshow", "Sanctuary")

	eq(t, s.call("GET", setupURL, "", nil).V, M{"needed": false})
}

const (
	setupDone = "This server already has an account. Sign in instead."
	wrongCode = "That Setup Code isn't right. Use the newest one in the server's log."
)

func TestSetupTwiceAtOnceMakesOneAccount(t *testing.T) {
	s := newT(t)
	code := s.setupCode()
	emails := []string{"pat@x.org", "sam@x.org", "kim@x.org", "pat@x.org"}
	answers := make(chan Res, len(emails))
	for _, email := range emails {
		body, _ := json.Marshal(firstAdmin(email, code))
		req, _ := http.NewRequest("POST", "http://"+s.addr+setupURL, strings.NewReader(string(body)))
		req.Header.Set("content-type", "application/json")
		go func() { answers <- send(req) }()
	}
	made := 0
	for range emails {
		if r := <-answers; r.Code == 201 {
			made++
		} else {
			errorIs(t, r, 409, setupDone)
		}
	}
	eq(t, made, 1, "requests that made an account")
	eq(t, len(strings.Split(strings.TrimSpace(s.cli("", "user", "list")), "\n")), 1, "accounts")
}

func TestSetupNeedsTheCodeFromThisStart(t *testing.T) {
	s := newT(t)
	old := s.setupCode()
	s.restart()
	code := s.setupCode()
	if old == code {
		t.Fatal("the same code after a restart")
	}
	for _, wrong := range []string{old, "", " - ", code[:13], code + "A", "ACDE-FGHJ-KMNP"} {
		errorIs(t, s.json("POST", setupURL, "", firstAdmin("pat@x.org", wrong)), 403, wrongCode)
	}
	expect(t, s.json("POST", setupURL, "", M{"name": "Pat", "email": "pat@x.org", "password": PW}), 400, "no code at all")
	eq(t, s.call("GET", setupURL, "", nil).V, M{"needed": true})

	// Case, spaces and dashes don't matter.
	typed := " " + strings.ToLower(strings.ReplaceAll(code, "-", " ")) + "\u2013 "
	expect(t, s.json("POST", setupURL, "", firstAdmin("pat@x.org", typed)), 201, "the code as someone might type it")
}

func TestSetupUsesTheAccountRules(t *testing.T) {
	s := newT(t)
	code := s.setupCode()
	with := func(field, value string) Res {
		b := firstAdmin("pat@x.org", code)
		b[field] = value
		return s.json("POST", setupURL, "", b)
	}
	errorIs(t, with("name", " "), 400, "Give the account a name (up to 80 characters).")
	errorIs(t, with("email", "pat"), 400, "Enter an email address like name@example.org.")
	errorIs(t, with("password", "short"), 400, "Use at least 10 characters for the password.")
	eq(t, s.call("GET", setupURL, "", nil).V, M{"needed": true})
}

func TestSetupStaysClosedOnceThereIsAnAccount(t *testing.T) {
	s := newT(t)
	code := s.setupCode()
	closed := func(when string) {
		t.Helper()
		eq(t, s.call("GET", setupURL, "", nil).V, M{"needed": false}, when)
		errorIs(t, s.json("POST", setupURL, "", firstAdmin("sam@x.org", code)), 409, setupDone)
	}
	// The command can make the first account beside the running server.
	s.userAs("pat@x.org", true)
	closed("after user add")
	s.cli("", "user", "disable", "pat@x.org")
	closed("with every account turned off")
	s.restart()
	closed("after a restart")
	if strings.Contains(s.log.String(), "Setup Code") {
		t.Fatalf("a Setup Code was offered with an account present:\n%s", s.log)
	}
}

func TestWrongSetupCodesOnlyStopTheirOwnAddress(t *testing.T) {
	s := newT(t, "SYNC_TRUSTED_PROXIES=127.0.0.1")
	from := func(ip, code string) Res {
		b, _ := json.Marshal(firstAdmin("pat@x.org", code))
		return s.do("POST", setupURL, "", strings.NewReader(string(b)), "x-forwarded-for", ip)
	}
	for range perAddress {
		errorIs(t, from("203.0.113.9", "ACDE-FGHJ-KMNP"), 403, wrongCode)
	}
	errorIs(t, from("203.0.113.9", s.setupCode()), 429, "Too many tries. Wait 15 minutes and try again.")
	expect(t, from("198.51.100.7", s.setupCode()), 201, "the owner, from another address")
}

func TestTheSetupCodeIsInNoAnswer(t *testing.T) {
	s := newT(t)
	code := s.setupCode()
	secret := func(r Res) Res {
		t.Helper()
		body := strings.ToUpper(string(r.Bytes))
		for _, form := range []string{code, strings.ReplaceAll(code, "-", "")} {
			if strings.Contains(body, form) {
				t.Fatalf("an answer has the Setup Code: %s", r.Bytes)
			}
		}
		for _, values := range r.Header {
			if strings.Contains(strings.ToUpper(strings.Join(values, " ")), code) {
				t.Fatalf("a header has the Setup Code: %v", r.Header)
			}
		}
		return r
	}
	for _, path := range []string{"/health", "/admin", setupURL, "/v1/me", "/v1/admin/settings"} {
		secret(s.call("GET", path, "", nil))
	}
	secret(s.json("POST", setupURL, "", firstAdmin("pat@x.org", "ACDE-FGHJ-KMNP")))
	secret(s.json("POST", setupURL, "", M{"code": code}))
	secret(s.json("POST", setupURL, "", M{"name": "", "email": "pat@x.org", "password": PW, "code": code}))
	token := get(secret(s.json("POST", setupURL, "", firstAdmin("pat@x.org", code))).V, "token").(string)
	for _, path := range []string{setupURL, "/v1/me", "/v1/admin/accounts", "/v1/admin/settings", "/v1/admin/activity", "/v1/admin/backups", "/v1/admin/devices"} {
		expect(t, secret(s.call("GET", path, token, nil)), 200, path)
	}
	secret(s.json("POST", setupURL, "", firstAdmin("sam@x.org", code)))
}
