package server

// Church Show team and membership endpoints. The Admin page uses the same
// handlers under /v1/admin/teams (teams_admin.go) with accessAdminPage.

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

func registerTeams(m *Mux, a *App) {
	registerTeamRoutes(m, a, "/v1/teams", accessChurchShow, true)
}

// registerTeamRoutes adds the team routes under prefix for one kind of caller. Only Church
// Show has the short /{team}/candidates alias.
func registerTeamRoutes(m *Mux, a *App, prefix string, access teamsAccess, alias bool) {
	m.Route(a, "GET "+prefix, teamsHandler(access, teamsListHandler))
	m.Route(a, "POST "+prefix, teamsHandler(access, teamsCreateHandler))
	m.Route(a, "GET "+prefix+"/{team}/members", teamsHandler(access, rosterHandler(false)))
	m.Route(a, "GET "+prefix+"/{team}/members/candidates", teamsHandler(access, rosterHandler(true)))
	if alias {
		m.Route(a, "GET "+prefix+"/{team}/candidates", teamsHandler(access, rosterHandler(true)))
	}
	m.Route(a, "PUT "+prefix+"/{team}/members/{user}", teamsHandler(access, setMemberHandler))
	m.Route(a, "DELETE "+prefix+"/{team}/members/{user}", teamsHandler(access, removeMemberHandler))
}

type teamsFunc func(a *App, w http.ResponseWriter, r *http.Request, s *Session, access teamsAccess) error

// teamsHandler checks the session first (it's the first extractor in Rust), then hands over.
func teamsHandler(access teamsAccess, f teamsFunc) HandlerFunc {
	return func(a *App, w http.ResponseWriter, r *http.Request) error {
		s, err := session(a, r)
		if err != nil {
			return err
		}
		return f(a, w, r, s, access)
	}
}

func requireTeamApp(s *Session, access teamsAccess) error {
	expected := Name("churchshow")
	if access == accessAdminPage {
		expected = "suite-admin"
	}
	if s.App != expected {
		return apiErr(http.StatusForbidden, "This app can't use that team address.")
	}
	return nil
}

func teamsListHandler(a *App, w http.ResponseWriter, r *http.Request, s *Session, access teamsAccess) error {
	if err := requireTeamApp(s, access); err != nil {
		return err
	}
	var out *Teams
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = teamsList(c, s.User.ID, access); return }); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

type teamCreate struct {
	Name string `json:"name"`
}

func teamsCreateHandler(a *App, w http.ResponseWriter, r *http.Request, s *Session, access teamsAccess) error {
	var req teamCreate
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	if err := requireTeamApp(s, access); err != nil {
		return err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) {
		return apiErr(http.StatusBadRequest, "Enter a team name of up to 80 characters.")
	}
	var team *Team
	if err := a.DB.Run(func(c *Conn) (err error) { team, err = teamsCreate(c, s.User.ID, access, name); return }); err != nil {
		return err
	}
	a.signalTeams(s.DeviceID, []ID{team.ID}, s.User.ID)
	writeJSON(w, http.StatusCreated, team)
	return nil
}

func rosterHandler(candidates bool) teamsFunc {
	return func(a *App, w http.ResponseWriter, r *http.Request, s *Session, access teamsAccess) error {
		team, err := pathArg(r, "team", ParseID)
		if err != nil {
			return err
		}
		if err := requireTeamApp(s, access); err != nil {
			return err
		}
		var out *TeamMembers
		if err := a.DB.Run(func(c *Conn) (err error) {
			out, err = teamsRoster(c, team, s.User.ID, access, candidates)
			return
		}); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	}
}

type setMember struct {
	Lead bool `json:"lead"`
}

func setMemberHandler(a *App, w http.ResponseWriter, r *http.Request, s *Session, access teamsAccess) error {
	team, user, err := teamAndUser(r)
	if err != nil {
		return err
	}
	var req setMember
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	return changeMember(a, w, s, access, team, user, &req.Lead)
}

func removeMemberHandler(a *App, w http.ResponseWriter, r *http.Request, s *Session, access teamsAccess) error {
	team, user, err := teamAndUser(r)
	if err != nil {
		return err
	}
	return changeMember(a, w, s, access, team, user, nil)
}

func teamAndUser(r *http.Request) (ID, ID, error) {
	team, err := pathArg(r, "team", ParseID)
	if err != nil {
		return "", "", err
	}
	user, err := pathArg(r, "user", ParseID)
	return team, user, err
}

// changeMember: the Rust server also tells its rehearsal relay when someone leaves a team;
// this server has no relay (it belongs to the Planner app).
func changeMember(a *App, w http.ResponseWriter, s *Session, access teamsAccess, team, user ID, role *bool) error {
	if err := requireTeamApp(s, access); err != nil {
		return err
	}
	if err := a.DB.Run(func(c *Conn) error { return teamsChangeMember(c, team, s.User.ID, access, user, role) }); err != nil {
		return err
	}
	a.signalTeams(s.DeviceID, []ID{team}, user)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
