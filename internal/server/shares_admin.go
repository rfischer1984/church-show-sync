package server

// The Admin page's Sharing routes: which Church Show media folders each
// person shares, and with whom. Sharing is only set up here, never in the app.

import "net/http"

func registerSharesAdmin(m *Mux, a *App) {
	m.Route(a, "GET /v1/admin/shares", listShares)
	m.Route(a, "POST /v1/admin/shares", shareFolder)
	m.Route(a, "GET /v1/admin/accounts/{id}/folders", accountFolders)
	m.Route(a, "DELETE /v1/admin/shares/{space}/folders/{folder}", unshareFolder)
	m.Route(a, "PUT /v1/admin/shares/{space}/members/{user}", addShareMember)
	m.Route(a, "DELETE /v1/admin/shares/{space}/members/{user}", removeShareMember)
}

func listShares(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	var out []ShareInfo
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = sharesList(c); return }); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func accountFolders(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	id, err := pathArg(r, "id", ParseID)
	if err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	user, err := foundUser(a, id)
	if err != nil {
		return err
	}
	var out []FolderInfo
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = sharesFolders(c, user.ID); return }); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func shareFolder(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var req NewShare
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	owner, err := foundUser(a, req.OwnerID)
	if err != nil {
		return err
	}
	var space ID
	if err := a.DB.Run(func(c *Conn) (err error) { space, err = sharesShare(c, owner.ID, owner.Name, req.FolderID); return }); err != nil {
		return err
	}
	a.signalSpaces(sharesApp, s.DeviceID, []ID{space})
	writeJSON(w, http.StatusOK, ShareCreated{SpaceID: space})
	return nil
}

// sharePath reads the two ids of a share address after the session, as Rust's extractors do.
func sharePath(a *App, r *http.Request, second string) (*Session, ID, ID, error) {
	s, err := session(a, r)
	if err != nil {
		return nil, "", "", err
	}
	space, err := pathArg(r, "space", ParseID)
	if err != nil {
		return nil, "", "", err
	}
	other, err := pathArg(r, second, ParseID)
	if err != nil {
		return nil, "", "", err
	}
	return s, space, other, requireAdmin(s)
}

func unshareFolder(a *App, w http.ResponseWriter, r *http.Request) error {
	s, space, folder, err := sharePath(a, r, "folder")
	if err != nil {
		return err
	}
	if err := a.DB.Run(func(c *Conn) error { return sharesUnshare(c, space, folder, &s.User) }); err != nil {
		return err
	}
	a.signalSpaces(sharesApp, s.DeviceID, []ID{space})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func addShareMember(a *App, w http.ResponseWriter, r *http.Request) error {
	s, space, id, err := sharePath(a, r, "user")
	if err != nil {
		return err
	}
	user, err := foundUser(a, id)
	if err != nil {
		return err
	}
	if err := a.DB.Run(func(c *Conn) error { return sharesAddMember(c, space, user.ID) }); err != nil {
		return err
	}
	a.signalSpaces(sharesApp, s.DeviceID, []ID{space})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func removeShareMember(a *App, w http.ResponseWriter, r *http.Request) error {
	s, space, user, err := sharePath(a, r, "user")
	if err != nil {
		return err
	}
	if err := a.DB.Run(func(c *Conn) error { return sharesRemoveMember(c, space, user) }); err != nil {
		return err
	}
	a.signalSpaces(sharesApp, s.DeviceID, []ID{space}, user)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
