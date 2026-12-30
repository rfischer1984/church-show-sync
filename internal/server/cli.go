package server

// What the command-line tool (cmd/suite-sync) does with the data, one call per
// command.

import (
	"fmt"
	"strings"
)

func CLIAddUser(a *App, email, name, hash string, admin bool) (User, error) {
	var u User
	err := a.DB.Run(func(c *Conn) (err error) {
		u, err = accountsCreateUser(c, normalizeEmail(email), strings.TrimSpace(name), hash, admin)
		return
	})
	if err == nil {
		a.Config.removeSetupCode()
	}
	return u, err
}

func CLIUsers(a *App) ([]User, error) {
	var list []User
	err := a.DB.Run(func(c *Conn) (err error) { list, err = accountsUsers(c); return })
	return list, err
}

// CLIFind is the account for an email, or "there's no account for …".
func CLIFind(a *App, email string) (*User, error) {
	email = normalizeEmail(email)
	var u *User
	if err := a.DB.Run(func(c *Conn) (err error) { u, _, err = accountsUserByEmail(c, email); return }); err != nil {
		return nil, err
	}
	if u == nil {
		return nil, fmt.Errorf("there's no account for %s", email)
	}
	return u, nil
}

func CLISetPassword(a *App, id ID, hash string) error {
	return a.DB.Run(func(c *Conn) error { return accountsSetPassword(c, id, hash, nil) })
}

func CLISetDisabled(a *App, id ID, off bool) error {
	return a.DB.Run(func(c *Conn) error { return accountsSetDisabled(c, id, off) })
}

func CLIReleases(a *App, app *Name) ([]Release, error) {
	var list []Release
	err := a.DB.Run(func(c *Conn) (err error) { list, err = releasesList(c, app); return })
	return list, err
}

func CLIRemoveRelease(a *App, app, platform Name, version Version) (bool, error) {
	var ok bool
	err := a.DB.Run(func(c *Conn) (err error) { ok, err = releasesRemove(c, app, platform, version); return })
	return ok, err
}
