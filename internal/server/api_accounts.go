package server

// Signing in and out, the account's own devices and password, and the admin's account
// management.

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ------------------------------------------------------------------ accounts

func health(a *App, w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, 200, Health{OK: true, Version: VersionString})
	return nil
}

func loginHandler(a *App, w http.ResponseWriter, r *http.Request) error {
	ip := clientIP(a, r)
	var req LoginRequest
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	res, err := login(a, req, ip)
	if err != nil {
		return err
	}
	writeJSON(w, 200, res)
	return nil
}

func logout(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	if err := a.DB.Run(func(c *Conn) error { _, err := accountsDeleteDevice(c, s.User.ID, s.DeviceID); return err }); err != nil {
		return err
	}
	a.Signals.mayHaveSignedOut(s.User.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func me(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var devices []Device
	var used uint64
	err = a.DB.Run(func(c *Conn) (err error) {
		if devices, err = accountsDevices(c, s.User.ID); err != nil {
			return err
		}
		used, err = blobsStorageUsed(c, s.User.ID)
		return err
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, Me{User: s.User, DeviceID: s.DeviceID, App: s.App, Devices: devices, Storage: Storage{Used: used, Limit: a.QuotaFor(&s.User)}})
	return nil
}

func password(a *App, w http.ResponseWriter, r *http.Request) error {
	ip := clientIP(a, r)
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var req PasswordRequest
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	if err := changePassword(a, s, ip, req.Old, req.New); err != nil {
		return err
	}
	a.Signals.mayHaveSignedOut(s.User.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func removeDevice(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	id, err := pathArg(r, "id", ParseID)
	if err != nil {
		return err
	}
	var removed bool
	if err := a.DB.Run(func(c *Conn) (err error) { removed, err = accountsDeleteDevice(c, s.User.ID, id); return }); err != nil {
		return err
	}
	if !removed {
		return apiErr(http.StatusNotFound, "That device isn't signed in to your account.")
	}
	a.Signals.mayHaveSignedOut(s.User.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ------------------------------------------------------------------ account management

func listAccounts(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	var list []AccountInfo
	if err := a.DB.Run(func(c *Conn) (err error) { list, err = accountsAccounts(c); return }); err != nil {
		return err
	}
	writeJSON(w, 200, list)
	return nil
}

func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return "", apiErr(http.StatusBadRequest, "Give the account a name (up to 80 characters).")
	}
	return name, nil
}

// newPassword is a password to set: the one given (checked), or a new one to show the admin
// once. Returns the hash and the password to show (nil when it was given).
func newPassword(a *App, given *string) (string, *string, error) {
	var pw string
	var shown *string
	if given != nil && *given != "" {
		if err := CheckNewPassword(*given); err != nil {
			return "", nil, apiErr(http.StatusBadRequest, err.Error())
		}
		pw = *given
	} else {
		pw = GeneratePassword()
		p := pw
		shown = &p
	}
	hash, err := hashSlow(a, pw)
	if err != nil {
		return "", nil, err
	}
	return hash, shown, nil
}

func checkEmail(email string) (string, error) {
	email = normalizeEmail(email)
	at := strings.IndexByte(email, '@')
	if utf8.RuneCountInString(email) > EmailChars || at <= 0 || at == len(email)-1 || strings.IndexFunc(email, unicode.IsSpace) >= 0 {
		return "", apiErr(http.StatusBadRequest, "Enter an email address like name@example.org.")
	}
	return email, nil
}

func addAccount(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var req NewAccount
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	email, err := checkEmail(req.Email)
	if err != nil {
		return err
	}
	name, err := checkName(req.Name)
	if err != nil {
		return err
	}
	hash, shown, err := newPassword(a, req.Password)
	if err != nil {
		return err
	}
	var created *User
	err = a.DB.Run(func(c *Conn) error {
		existing, _, err := accountsUserByEmail(c, email)
		if err != nil || existing != nil {
			return err
		}
		u, err := accountsCreateUser(c, email, name, hash, req.Admin)
		created = &u
		return err
	})
	if err != nil {
		return err
	}
	if created == nil {
		return apiErr(http.StatusConflict, "That email already has an account.")
	}
	writeJSON(w, http.StatusCreated, AccountCreated{User: *created, Password: shown})
	return nil
}

// foundUser is the account with this id, or 404.
func foundUser(a *App, id ID) (*User, error) {
	var u *User
	if err := a.DB.Run(func(c *Conn) (err error) { u, err = accountsUser(c, id); return }); err != nil {
		return nil, err
	}
	if u == nil {
		return nil, apiErr(http.StatusNotFound, "There's no such account.")
	}
	return u, nil
}

// resetPassword resets someone's password and signs out all their devices.
func resetPassword(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	id, err := pathArg(r, "id", ParseID)
	if err != nil {
		return err
	}
	var req SetPassword
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	user, err := foundUser(a, id)
	if err != nil {
		return err
	}
	hash, shown, err := newPassword(a, req.Password)
	if err != nil {
		return err
	}
	if err := a.DB.Run(func(c *Conn) error { return accountsSetPassword(c, user.ID, hash, nil) }); err != nil {
		return err
	}
	a.Signals.mayHaveSignedOut(user.ID)
	writeJSON(w, 200, PasswordSet{Password: shown})
	return nil
}

// changeAccount turns an account off or on, makes it an admin or not, or renames it. The
// server always keeps at least one admin who can sign in.
func changeAccount(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	id, err := pathArg(r, "id", ParseID)
	if err != nil {
		return err
	}
	var req AccountChange
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	user, err := foundUser(a, id)
	if err != nil {
		return err
	}
	var name *string
	if req.Name != nil {
		n, err := checkName(*req.Name)
		if err != nil {
			return err
		}
		name = &n
	}
	losingAdmin := user.Admin && !user.Disabled && ((req.Disabled != nil && *req.Disabled) || (req.Admin != nil && !*req.Admin))
	var refused string
	var result *User
	err = a.DB.Run(func(c *Conn) error {
		if losingAdmin {
			n, err := accountsActiveAdmins(c)
			if err != nil {
				return err
			}
			if n <= 1 {
				refused = "This is the only admin. Make another account an admin first."
				return nil
			}
		}
		if name != nil {
			if err := accountsSetName(c, user.ID, *name); err != nil {
				return err
			}
			if err := sharesOwnerRenamed(c, user.ID, *name); err != nil {
				return err
			}
		}
		if req.Admin != nil {
			if err := accountsSetAdmin(c, user.ID, *req.Admin); err != nil {
				return err
			}
		}
		if req.Disabled != nil {
			if err := accountsSetDisabled(c, user.ID, *req.Disabled); err != nil {
				return err
			}
		}
		var err error
		result, err = accountsUser(c, user.ID)
		return err
	})
	if err != nil {
		return err
	}
	if refused != "" {
		return apiErr(http.StatusConflict, refused)
	}
	if result == nil {
		return apiErr(http.StatusNotFound, "There's no such account.")
	}
	a.Signals.mayHaveSignedOut(user.ID)
	if name != nil {
		a.signalOwnerRenamed(user.ID, s.DeviceID)
	}
	writeJSON(w, 200, result)
	return nil
}

// requireAdmin refuses anyone but the server's admins.
func requireAdmin(s *Session) error {
	if s.User.Admin {
		return nil
	}
	return apiErr(http.StatusForbidden, "Only the server's admin can do that.")
}

// notAdminPage is the answer to another app calling a route only the admin page may use.
const notAdminPage = "This app can't use that address. Use the server's admin page."

// requireAdminPage is the session of an admin signed in on the admin page itself (app
// "suite-admin"). The routes added since 0.20.0a use it; the older /v1/admin/* routes keep the
// Rust server's checks (requireAdmin, or the Team Library's own), which also let an admin's
// Church Show in.
func requireAdminPage(a *App, r *http.Request) (*Session, error) {
	s, err := session(a, r)
	if err != nil {
		return nil, err
	}
	if s.App != "suite-admin" {
		return nil, apiErr(http.StatusForbidden, notAdminPage)
	}
	if err := requireAdmin(s); err != nil {
		return nil, err
	}
	return s, nil
}
