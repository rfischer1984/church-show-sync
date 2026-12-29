package server

// Making the first admin in the browser. While the server has no accounts, the admin page shows
// a setup form instead of sign-in. The Setup Code in the server's log proves that the person
// filling it in runs the server.

import (
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode"
)

// setupCodeChars leaves out characters that look like another one: 0 and O, 1, I and L, 2 and Z,
// 5 and S, 8 and B, U and V. Twelve of them can be picked in more than 10^16 ways.
// The Server Code (identity.go) uses them too, so they can't change.
const setupCodeChars = "ACDEFGHJKMNPQRTWXY34679"

func registerSetup(m *Mux, a *App) {
	m.Route(a, "GET /v1/setup", setupNeeded)
	m.Route(a, "POST /v1/setup", setUp)
}

// OfferSetup makes a Setup Code and writes it to the log when the server has no accounts. Only
// `serve` calls it, once, before the first request. The code is kept nowhere else.
func OfferSetup(a *App) error {
	if any, err := anyAccount(a); err != nil || any {
		return err
	}
	a.setupCode = dashed(randomText(setupCodeChars, 12))
	slog.Info(fmt.Sprintf("This server has no accounts yet. To make the first admin, open /admin on your server's address and type this Setup Code: %s", a.setupCode))
	return nil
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
	writeJSON(w, http.StatusOK, SetupNeeded{Needed: open})
	return nil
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
	if !a.Limiter.AttemptFrom(ip) {
		return authErr(authWait, "Too many tries. Wait 15 minutes and try again.")
	}
	if subtle.ConstantTimeCompare([]byte(plainCode(req.Code)), []byte(plainCode(a.setupCode))) != 1 {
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
	made.Token = token
	writeJSON(w, http.StatusCreated, made)
	return nil
}
