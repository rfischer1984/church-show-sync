package server

// Routes behind the admin page's Service Mode page (see db_service_mode.go). Like the other
// admin page routes, they answer only an admin signed in on the admin page itself.

import (
	"log/slog"
	"net/http"
	"time"
)

// ServiceModeQuery names a show to check while Service Mode is off: the page's suggested or
// picked show. GET and DELETE take it.
type ServiceModeQuery struct {
	Team    *ID `json:"team"`
	Service *ID `json:"service"`
}

type ServiceModeStart struct {
	Team    ID `json:"team"`
	Service ID `json:"service"`
}

// askedShow is the show the address names, or nil.
func askedShow(r *http.Request) (*showRef, error) {
	var q ServiceModeQuery
	if err := queryArgs(r, &q); err != nil {
		return nil, err
	}
	if (q.Team == nil) != (q.Service == nil) {
		return nil, apiErr(http.StatusBadRequest, "The address isn't in the expected form: give both team and service, or neither.")
	}
	if q.Team == nil {
		return nil, nil
	}
	return &showRef{*q.Team, *q.Service}, nil
}

func adminServiceMode(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	ask, err := askedShow(r)
	if err != nil {
		return err
	}
	set := a.Settings()
	return answerRead(a, w, serviceErr, func(c *Conn) (*ServiceMode, error) {
		return serviceModeState(c, now(), ask, set)
	})
}

func adminServiceModeStart(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	var body ServiceModeStart
	if err := decodeJSON(r, &body, RequestBytes); err != nil {
		return err
	}
	var out *ServiceMode
	set := a.Settings()
	if err := a.DB.Run(func(c *Conn) (err error) {
		out, err = serviceModeStart(c, showRef{body.Team, body.Service}, &s.User, now(), set)
		return
	}); err != nil {
		return serviceErr(err)
	}
	slog.Info("Service Mode started; automatic updates are paused",
		slog.String("by", s.User.Email), slog.String("show", out.Show.Name), slog.String("team", out.Show.TeamName),
		slog.String("until", time.Unix(out.Session.Ends, 0).Format(time.RFC3339)))
	a.followServiceMode()
	writeJSON(w, http.StatusOK, out)
	return nil
}

func adminServiceModeEnd(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	ask, err := askedShow(r)
	if err != nil {
		return err
	}
	var out *ServiceMode
	var wasOn bool
	set := a.Settings()
	if err := a.DB.Run(func(c *Conn) (err error) { out, wasOn, err = serviceModeEnd(c, now(), ask, &s.User, set); return }); err != nil {
		return serviceErr(err)
	}
	if wasOn {
		slog.Info("Service Mode ended; automatic updates are back on", slog.String("by", s.User.Email))
	}
	a.followServiceMode()
	writeJSON(w, http.StatusOK, out)
	return nil
}
