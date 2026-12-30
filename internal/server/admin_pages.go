package server

// Routes behind the admin page's Devices, Shows, Service Mode (service_mode.go), Sync Activity
// (activity.go) and Settings (settings.go, mail_settings.go, local_settings.go, backups_admin.go, second_copy.go, update_check.go, computer.go) pages. They
// answer only an admin signed in on the admin page itself (requireAdminPage), and they read
// nothing from personal libraries beyond whether an account has one. The Rust server doesn't have these routes.

import (
	"errors"
	"net/http"
)

func registerAdminPages(m *Mux, a *App) {
	m.Route(a, "GET /v1/admin/devices", adminDevicesList)
	m.Route(a, "GET /v1/admin/devices/{id}", adminDeviceDetails)
	m.Route(a, "DELETE /v1/admin/devices/{id}", adminDeviceSignOut)
	m.Route(a, "GET /v1/admin/shows", adminShowsList)
	m.Route(a, "GET /v1/admin/shows/{team}/{id}", adminShowDetails)
	m.Route(a, "GET /v1/admin/service-mode", adminServiceMode)
	m.Route(a, "POST /v1/admin/service-mode", adminServiceModeStart)
	m.Route(a, "DELETE /v1/admin/service-mode", adminServiceModeEnd)
	m.Route(a, "GET /v1/admin/activity", adminActivity)
	m.Route(a, "GET /v1/admin/settings", adminSettings)
	m.Route(a, "PUT /v1/admin/settings", adminSettingsSave)
	m.Route(a, "GET /v1/admin/email", adminEmail)
	m.Route(a, "PUT /v1/admin/email", adminEmailSave)
	m.Route(a, "POST /v1/admin/email/test", adminEmailTest)
	m.Route(a, "GET /v1/admin/local", adminLocal)
	m.Route(a, "PUT /v1/admin/local", adminLocalSave)
	m.Route(a, "GET /v1/admin/backups", adminBackups)
	m.Route(a, "POST /v1/admin/backups", adminBackupNow)
	m.Route(a, "GET /v1/admin/backups/{name}", adminBackupDownload)
	m.Route(a, "PUT /v1/admin/second-copy", adminSecondCopySave)
	m.Route(a, "GET /v1/admin/server-version", adminServerVersion)
	m.Route(a, "GET /v1/admin/computer", adminComputer)
}

const noSuchDevice = "That computer isn't signed in."

// deviceErr is serviceErr with the Devices page's wording for a computer that isn't there.
func deviceErr(err error) error {
	if errors.Is(err, errNotFound) {
		return apiErr(http.StatusNotFound, noSuchDevice)
	}
	return serviceErr(err)
}

// answerRead writes what read finds as JSON, or turns its error into an answer with errs.
func answerRead[T any](a *App, w http.ResponseWriter, errs func(error) error, read func(c *Conn) (T, error)) error {
	var out T
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = read(c); return }); err != nil {
		return errs(err)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func adminDevicesList(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	return answerRead(a, w, deviceErr, devicesAdminList)
}

func adminDeviceDetails(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	id, err := pathArg(r, "id", ParseID)
	if err != nil {
		return err
	}
	return answerRead(a, w, deviceErr, func(c *Conn) (*AdminDeviceDetails, error) { return devicesAdminDetails(c, id) })
}

// adminDeviceSignOut signs out any computer, the admin page's own included.
func adminDeviceSignOut(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	id, err := pathArg(r, "id", ParseID)
	if err != nil {
		return err
	}
	var owner ID
	if err := a.DB.Run(func(c *Conn) (err error) { owner, err = devicesAdminSignOut(c, id, &s.User); return }); err != nil {
		return deviceErr(err)
	}
	a.mayHaveSignedOut(owner)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func adminShowsList(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	return answerRead(a, w, serviceErr, showsAdminList)
}

func adminShowDetails(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	team, err := pathArg(r, "team", ParseID)
	if err != nil {
		return err
	}
	id, err := pathArg(r, "id", ParseID)
	if err != nil {
		return err
	}
	return answerRead(a, w, serviceErr, func(c *Conn) (*AdminShowDetails, error) { return showsAdminDetails(c, team, id) })
}
