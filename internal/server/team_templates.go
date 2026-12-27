package server

// The Team template routes Church Show calls (GET/POST/PUT/DELETE under
// /v1/teams/{team}/templates).

import (
	"errors"
	"net/http"
	"strconv"
)

func registerTeamTemplates(m *Mux, a *App) {
	m.Route(a, "GET /v1/teams/{team}/templates", listTemplates)
	m.Route(a, "POST /v1/teams/{team}/templates", createTemplate)
	m.Route(a, "GET /v1/teams/{team}/templates/{template}", getTemplate)
	m.Route(a, "PUT /v1/teams/{team}/templates/{template}", updateTemplate)
	m.Route(a, "DELETE /v1/teams/{team}/templates/{template}", deleteTemplate)
}

// templateErr turns a Problem into its answer, in template wording.
func templateErr(err error) error {
	var p *Problem
	if !errors.As(err, &p) {
		return err
	}
	switch p.Kind {
	case problemForbidden:
		return apiErr(http.StatusForbidden, "You don't have permission to do that with this team's templates.")
	case problemNotFound:
		return apiErr(http.StatusNotFound, "That service template couldn't be found.")
	case problemInvalid:
		return apiErr(http.StatusBadRequest, p.Text)
	}
	return apiErr(http.StatusConflict, p.Text)
}

func templatePath(a *App, r *http.Request) (*Session, ID, ID, error) {
	s, err := session(a, r)
	if err != nil {
		return nil, "", "", err
	}
	team, err := pathArg(r, "team", ParseID)
	if err != nil {
		return nil, "", "", err
	}
	id, err := pathArg(r, "template", ParseID)
	return s, team, id, err
}

func listTemplates(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	team, err := pathArg(r, "team", ParseID)
	if err != nil {
		return err
	}
	var out *Templates
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = templatesList(c, s, team); return }); err != nil {
		return templateErr(err)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func getTemplate(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := templatePath(a, r)
	if err != nil {
		return err
	}
	var out *Template
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = templatesGet(c, s, team, id); return }); err != nil {
		return templateErr(err)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func createTemplate(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	team, err := pathArg(r, "team", ParseID)
	if err != nil {
		return err
	}
	var req struct {
		OperationID ID                `json:"operation_id"`
		Name        string            `json:"name"`
		Sections    []TemplateSection `json:"sections"`
		Weekly      *Weekly           `json:"weekly"`
	}
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	draft := Draft{Name: req.Name, Sections: req.Sections, Weekly: req.Weekly}
	var out string
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = templatesCreate(c, s, team, req.OperationID, draft); return }); err != nil {
		return templateErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(out))
	return nil
}

func updateTemplate(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := templatePath(a, r)
	if err != nil {
		return err
	}
	var draft Draft
	if err := decodeJSON(r, &draft, RequestBytes); err != nil {
		return err
	}
	var out *Template
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = templatesUpdate(c, s, team, id, draft); return }); err != nil {
		return templateErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	writeJSON(w, http.StatusOK, out)
	return nil
}

func deleteTemplate(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := templatePath(a, r)
	if err != nil {
		return err
	}
	if err := a.DB.Run(func(c *Conn) error { return templatesDelete(c, s, team, id) }); err != nil {
		return templateErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	w.WriteHeader(http.StatusNoContent)
	return nil
}
