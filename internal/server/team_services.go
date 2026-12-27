package server

// The Church Show Team Library HTTP API. The Planner's own save routes
// (/v1/planner/teams/…) belong to the Planner app and aren't part of this server.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
)

// ServiceBytes is the request size for the Team Library: service bodies and their hash
// lists can exceed the ordinary JSON request limit.
const ServiceBytes = BodyBytes + Refs*68 + 8192

func registerTeamServices(m *Mux, a *App) {
	m.Route(a, "GET /v1/admin/team-services", adminTeamServices)
	m.Route(a, "HEAD /v1/blobs/{hash}/team-attachment", teamAttachment)
	m.Route(a, "GET /v1/teams/{team}/services", listTeamServices)
	m.Route(a, "POST /v1/teams/{team}/services", createTeamService)
	m.Route(a, "GET /v1/teams/{team}/services/{service}", getTeamService)
	m.Route(a, "PUT /v1/teams/{team}/services/{service}", updateTeamService)
	m.Route(a, "DELETE /v1/teams/{team}/services/{service}", deleteTeamService)
	m.Route(a, "POST /v1/teams/{team}/services/{service}/move", moveTeamService)
	m.Route(a, "GET /v1/teams/{team}/services/{service}/permissions", serviceHandler(teamServicesPermissions))
	m.Route(a, "PUT /v1/teams/{team}/services/{service}/permissions", grantPermission)
	m.Route(a, "POST /v1/teams/{team}/services/{service}/owner", transferService)
	m.Route(a, "GET /v1/teams/{team}/services/{service}/activity", serviceHandler(teamServicesActivity))
	m.Route(a, "GET /v1/teams/{team}/services/{service}/comments", serviceHandler(teamServicesComments))
	m.Route(a, "POST /v1/teams/{team}/services/{service}/comments", postComment)
	m.Route(a, "POST /v1/teams/{team}/services/{service}/comments/read", readComments)
	m.Route(a, "GET /v1/teams/{team}/services/{service}/versions", serviceHandler(teamServicesVersions))
	m.Route(a, "POST /v1/teams/{team}/services/{service}/versions/{revision}/restore", restoreVersion)
}

// serviceErr turns a Problem into its answer.
func serviceErr(err error) error {
	var p *Problem
	if !errors.As(err, &p) {
		return err
	}
	code := map[problemKind]int{problemForbidden: 403, problemNotFound: 404, problemInvalid: 400, problemConflict: 409}[p.Kind]
	return apiErr(code, p.Error())
}

func teamAttachment(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	hash, err := pathArg(r, "hash", ParseBlobHash)
	if err != nil {
		return err
	}
	var allowed bool
	if err := a.DB.Run(func(c *Conn) (err error) { allowed, err = teamServicesCanAttachFor(c, s, hash); return }); err != nil {
		return serviceErr(err)
	}
	status := http.StatusNotFound
	if _, err := os.Stat(a.Blobs.Path(hash)); allowed && err == nil {
		status = http.StatusOK
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(status)
	return nil
}

func adminTeamServices(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var out *AdminServices
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = teamServicesAdminList(c, s); return }); err != nil {
		return serviceErr(err)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func listTeamServices(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	team, err := pathArg(r, "team", ParseID)
	if err != nil {
		return err
	}
	var out *Services
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = teamServicesList(c, team, s); return }); err != nil {
		return serviceErr(err)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// servicePath is the session, then the team and service ids, as Rust's extractors read them.
func servicePath(a *App, r *http.Request) (*Session, ID, ID, error) {
	s, err := session(a, r)
	if err != nil {
		return nil, "", "", err
	}
	team, err := pathArg(r, "team", ParseID)
	if err != nil {
		return nil, "", "", err
	}
	id, err := pathArg(r, "service", ParseID)
	return s, team, id, err
}

// serviceHandler is a GET that answers what f reads for one service.
func serviceHandler[T any](f func(c *Conn, team, id ID, s *Session) (T, error)) HandlerFunc {
	return func(a *App, w http.ResponseWriter, r *http.Request) error {
		s, team, id, err := servicePath(a, r)
		if err != nil {
			return err
		}
		var out T
		if err := a.DB.Run(func(c *Conn) (err error) { out, err = f(c, team, id, s); return }); err != nil {
			return serviceErr(err)
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	}
}

func getTeamService(a *App, w http.ResponseWriter, r *http.Request) error {
	return serviceHandler(teamServicesGet)(a, w, r)
}

type saveWire struct {
	OperationID ID           `json:"operation_id"`
	Body        portableWire `json:"body"`
	Refs        []BlobHash   `json:"refs"`
}

func (w saveWire) save() serviceSave {
	return serviceSave{OperationID: w.OperationID, Body: w.Body.portable(), Refs: newHashSet(w.Refs...)}
}

func createTeamService(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	team, err := pathArg(r, "team", ParseID)
	if err != nil {
		return err
	}
	var req struct {
		ID          ID           `json:"id"`
		OperationID ID           `json:"operation_id"`
		Body        portableWire `json:"body"`
		Refs        []BlobHash   `json:"refs"`
	}
	if err := decodeJSON(r, &req, ServiceBytes); err != nil {
		return err
	}
	save := saveWire{req.OperationID, req.Body, req.Refs}.save()
	out, err := teamServicesCreate(a.DB, a.Blobs, team, req.ID, s, save)
	if err != nil {
		return serviceErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	writeJSON(w, http.StatusCreated, out)
	return nil
}

func updateTeamService(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := servicePath(a, r)
	if err != nil {
		return err
	}
	var req struct {
		BaseRevision int64        `json:"base_revision"`
		OperationID  ID           `json:"operation_id"`
		Body         portableWire `json:"body"`
		Refs         []BlobHash   `json:"refs"`
	}
	if err := decodeJSON(r, &req, ServiceBytes); err != nil {
		return err
	}
	save := saveWire{req.OperationID, req.Body, req.Refs}.save()
	out, err := teamServicesUpdate(a.DB, a.Blobs, team, id, s, req.BaseRevision, save)
	if err != nil {
		return serviceErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	writeJSON(w, http.StatusOK, out)
	return nil
}

func deleteTeamService(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := servicePath(a, r)
	if err != nil {
		return err
	}
	if err := a.DB.Run(func(c *Conn) error { return teamServicesDelete(c, team, id, s) }); err != nil {
		return serviceErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func moveTeamService(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := servicePath(a, r)
	if err != nil {
		return err
	}
	var req struct {
		TeamID ID `json:"team_id"`
	}
	if err := decodeJSON(r, &req, ServiceBytes); err != nil {
		return err
	}
	var out *Service
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = teamServicesMove(c, team, id, req.TeamID, s); return }); err != nil {
		return serviceErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team, req.TeamID})
	writeJSON(w, http.StatusOK, out)
	return nil
}

func grantPermission(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := servicePath(a, r)
	if err != nil {
		return err
	}
	var req struct {
		UserID     ID             `json:"user_id"`
		Permission PermissionName `json:"permission"`
	}
	if err := decodeJSON(r, &req, ServiceBytes); err != nil {
		return err
	}
	p, _ := ParsePermission(string(req.Permission))
	if err := a.DB.Run(func(c *Conn) error { return teamServicesGrant(c, team, id, s, req.UserID, p) }); err != nil {
		return serviceErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func transferService(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := servicePath(a, r)
	if err != nil {
		return err
	}
	var req struct {
		UserID ID `json:"user_id"`
	}
	if err := decodeJSON(r, &req, ServiceBytes); err != nil {
		return err
	}
	var out *Service
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = teamServicesTransfer(c, team, id, s, req.UserID); return }); err != nil {
		return serviceErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	if out == nil {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func postComment(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := servicePath(a, r)
	if err != nil {
		return err
	}
	var req CommentDraft
	if err := decodeJSON(r, &req, ServiceBytes); err != nil {
		return err
	}
	var out *Comment
	if err := a.DB.Run(func(c *Conn) (err error) { out, err = teamServicesPostComment(c, team, id, s, req); return }); err != nil {
		return serviceErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	writeJSON(w, http.StatusCreated, out)
	return nil
}

func readComments(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := servicePath(a, r)
	if err != nil {
		return err
	}
	var req struct {
		Through Value `json:"through"`
	}
	if err := decodeJSON(r, &req, ServiceBytes); err != nil {
		return err
	}
	// `through` is a comment id or a cursor (an untagged enum in Rust: the id is tried first).
	var byID *ID
	var cursor int64
	untagged := apiErr(http.StatusBadRequest, "The request isn't in the expected form: Failed to deserialize the JSON body into the target type: data did not match any variant of untagged enum Through")
	switch t := req.Through.V.(type) {
	case string:
		cid, err := ParseID(t)
		if err != nil {
			return untagged
		}
		byID = &cid
	case json.Number:
		n, err := classifyNumber(string(t))
		switch {
		case err != nil || n.kind == numF64:
			return untagged
		case n.kind == numU64:
			if n.u > 1<<63-1 {
				return untagged
			}
			cursor = int64(n.u)
		default:
			cursor = n.i
		}
	default:
		return untagged
	}
	var moved bool
	if err := a.DB.Run(func(c *Conn) (err error) { moved, err = teamServicesReadComments(c, team, id, s, byID, cursor); return }); err != nil {
		return serviceErr(err)
	}
	// Only a new position, or two computers showing the same comments would signal each other forever.
	if moved {
		a.signalRead(s)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func restoreVersion(a *App, w http.ResponseWriter, r *http.Request) error {
	s, team, id, err := servicePath(a, r)
	if err != nil {
		return err
	}
	raw := r.PathValue("revision")
	revision, perr := strconv.ParseInt(raw, 10, 64)
	if perr != nil {
		return apiErr(http.StatusBadRequest, fmt.Sprintf("The address isn't in the expected form: Invalid URL: Cannot parse value at index 2 with value `%s` to a `i64`", rustDebug(raw)))
	}
	var req struct {
		OperationID ID `json:"operation_id"`
	}
	if err := decodeJSON(r, &req, ServiceBytes); err != nil {
		return err
	}
	var out *Service
	if err := a.DB.Run(func(c *Conn) (err error) {
		out, err = teamServicesRestore(c, team, id, s, revision, req.OperationID)
		return
	}); err != nil {
		return serviceErr(err)
	}
	a.signalTeams(s.DeviceID, []ID{team})
	writeJSON(w, http.StatusOK, out)
	return nil
}
