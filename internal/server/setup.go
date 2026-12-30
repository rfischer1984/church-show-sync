package server

// Making the first admin in the browser. While the server has no accounts, the admin page shows
// a setup form instead of sign-in. The Setup Code in the server's log proves that the person
// filling it in runs the server.
//
// An installed server writes the code to a file in the data folder instead, which only the server
// and administrators can open. The Start menu's program reads it there (internal/opener).

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"suitesync/internal/installation"
)

// setupCodeChars leaves out characters that look like another one: 0 and O, 1, I and L, 2 and Z,
// 5 and S, 8 and B, U and V. Twelve of them can be picked in more than 10^16 ways.
// The Server Code (identity.go) uses them too, so they can't change.
const setupCodeChars = "ACDEFGHJKMNPQRTWXY34679"

func registerSetup(m *Mux, a *App) {
	m.Route(a, "GET /v1/setup", setupNeeded)
	m.Route(a, "POST /v1/setup", setUp)
}

// OfferSetup makes a Setup Code and writes it to the log, or to an installed server's file, when the
// server has no accounts. Only `serve` calls it, once, before the first request. Each start has its
// own code, so one from an old file or log never works.
func OfferSetup(a *App) error {
	a.Config.removeSetupCode()
	if any, err := anyAccount(a); err != nil || any {
		return err
	}
	a.setupCode = dashed(randomText(setupCodeChars, 12))
	if a.Config.Installed {
		err := writeSetupCode(a.Config.setupCodeFile(), a.setupCode)
		if err == nil {
			slog.Info("This server has no accounts yet. To make the first admin, open Church Show Sync in the Start menu. The Setup Code is in " + a.Config.setupCodeFile())
			return nil
		}
		slog.Warn("couldn't write the file with the Setup Code: " + err.Error())
	}
	slog.Info(fmt.Sprintf("This server has no accounts yet. To make the first admin, open /admin on your server's address and type this Setup Code: %s", a.setupCode))
	return nil
}

func (c *Config) setupCodeFile() string {
	return filepath.Join(c.Data, installation.SetupCodeFile)
}

// writeSetupCode makes a new file, so it has the folder's list of who may open it.
func writeSetupCode(path, code string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(code + "\n")
	return errors.Join(err, f.Close())
}

// removeSetupCode removes an installed server's file with the code, if it's there.
func (c *Config) removeSetupCode() {
	if !c.Installed {
		return
	}
	if err := removeFile(c.setupCodeFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("couldn't remove the file with the Setup Code, which is of no more use: " + err.Error())
	}
}

// dashed is a code of 12 characters as people read it.
func dashed(s string) string { return s[0:4] + "-" + s[4:8] + "-" + s[8:12] }

// setupOpen is whether the first admin can still be made. It looks each time, because `user add`
// can make an account beside the running server.
func setupOpen(a *App) (bool, error) {
	if a.setupCode == "" {
		return false, nil
	}
	any, err := anyAccount(a)
	return !any, err
}

func anyAccount(a *App) (any bool, err error) {
	err = a.DB.Run(func(c *Conn) (err error) { any, err = accountsAny(c); return })
	return any, err
}

func setupNeeded(a *App, w http.ResponseWriter, r *http.Request) error {
	open, err := setupOpen(a)
	if err != nil {
		return err
	}
	answer := SetupNeeded{Needed: open}
	// The name is only for the page on this computer. Another site can lead its own name here.
	if open && a.Config.Installed && isLoopbackHost(r.Host) {
		answer.ServerName = a.serverName()
	}
	writeJSON(w, http.StatusOK, answer)
	return nil
}

func isLoopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && ip.IsLoopback()
}

// plainCode is a typed code without its spaces and dashes, in capitals.
func plainCode(code string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.Is(unicode.Dash, r) {
			return -1
		}
		return r
	}, code))
}

func setUp(a *App, w http.ResponseWriter, r *http.Request) error {
	ip := clientIP(a, r)
	done := apiErr(http.StatusConflict, "This server already has an account. Sign in instead.")
	var req SetupRequest
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	open, err := setupOpen(a)
	if err != nil {
		return err
	}
	if !open {
		return done
	}
	name, err := checkName(req.Name)
	if err != nil {
		return err
	}
	email, err := checkEmail(req.Email)
	if err != nil {
		return err
	}
	if err := CheckNewPassword(req.Password); err != nil {
		return authErr(authBad, err.Error())
	}
	named := LocalSave{Name: req.ServerName}
	if !a.Config.Installed {
		named.Name = nil
	}
	if err := named.check(); err != nil {
		return err
	}
	if !a.Limiter.AttemptFrom(ip) {
		return authErr(authWait, "Too many tries. Wait 15 minutes and try again.")
	}
	if subtle.ConstantTimeCompare([]byte(plainCode(req.Code)), []byte(plainCode(a.setupCode))) != 1 {
		if a.Config.Installed {
			return authErr(authRefused, "That Setup Code isn't right. It changes each time the server starts. Close this page and open Church Show Sync in the Start menu again.")
		}
		return authErr(authRefused, "That Setup Code isn't right. Use the newest one in the server's log.")
	}
	hash, err := hashSlow(a, req.Password)
	if err != nil {
		return err
	}
	token := newToken()
	var made *LoginResponse
	if err := a.DB.Run(func(c *Conn) (err error) {
		made, err = accountsCreateFirstAdmin(c, email, name, hash, tokenHash(token))
		return
	}); err != nil {
		return err
	}
	if made == nil {
		return done
	}
	a.Config.removeSetupCode()
	if named.Name != nil && *named.Name != a.serverName() {
		if err := a.saveLocal(&named, &made.User); err != nil {
			// The account is made, and Settings has the name too.
			slog.Error("couldn't save the server's name: " + err.Error())
		}
	}
	made.Token = token
	writeJSON(w, http.StatusCreated, made)
	return nil
}
