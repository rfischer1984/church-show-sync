package server

// The HTTP API. Every request except /health, /v1/hello, /v1/proof, /v1/login, /v1/setup and
// the update routes needs `Authorization: Bearer <token>`; the token decides the user and the
// app. This file has the core routes and personal sync; accounts, files and releases have
// their own files.

import (
	"fmt"
	"net/http"
	"slices"
)

func registerAPI(m *Mux, a *App) {
	m.Route(a, "GET /health", health)
	m.Route(a, "POST /v1/login", loginHandler)
	m.Route(a, "POST /v1/logout", logout)
	m.Route(a, "GET /v1/me", me)
	m.Route(a, "GET /v1/server", serverInfo)
	m.Route(a, "GET /v1/proof", proveAddress)
	m.Route(a, "POST /v1/password", password)
	m.Route(a, "DELETE /v1/devices/{id}", removeDevice)
	m.Route(a, "GET /v1/spaces", listSpaces)
	m.Route(a, "GET /v1/changes", changes)
	m.Route(a, "GET /v1/wait", waitForSignal)
	m.Route(a, "POST /v1/push", push)
	m.Route(a, "POST /v1/blobs/info", blobInfo)
	m.Route(a, "GET /v1/blobs/{hash}", getBlob)
	m.Route(a, "HEAD /v1/blobs/{hash}", headBlob)
	m.Route(a, "PUT /v1/blobs/{hash}", putBlob)
	m.Route(a, "GET /v1/updates/{app}/{platform}", checkUpdate)
	m.Route(a, "GET /v1/releases/{app}/{platform}/{version}/download", downloadRelease)
	m.Route(a, "GET /v1/admin/accounts", listAccounts)
	m.Route(a, "POST /v1/admin/accounts", addAccount)
	m.Route(a, "PATCH /v1/admin/accounts/{id}", changeAccount)
	m.Route(a, "POST /v1/admin/accounts/{id}/password", resetPassword)
	m.Route(a, "GET /v1/admin/releases", listReleases)
	m.Route(a, "POST /v1/admin/releases", publishRelease)
	m.Route(a, "POST /v1/admin/releases/bundle", publishBundle)
	m.Route(a, "DELETE /v1/admin/releases/{app}/{platform}/{version}", removeRelease)
}

// ------------------------------------------------------------------ sync

func listSpaces(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var out Spaces
	err = a.DB.Run(func(c *Conn) (err error) {
		if out.Epoch, err = dbEpoch(c); err != nil {
			return err
		}
		out.Spaces, err = spacesSpaces(c, s.User.ID)
		return err
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, out)
	return nil
}

func changes(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var q ChangesQuery
	if err := queryArgs(r, &q); err != nil {
		return err
	}
	limit := ChangesDefault
	if q.Limit != nil {
		limit = min(max(*q.Limit, 1), ChangesMax)
	}
	var ch *Changes
	if err := a.DB.Run(func(c *Conn) (err error) {
		ch, err = recordsChanges(c, s.User.ID, s.App, q.Space, q.Since, limit)
		return
	}); err != nil {
		return err
	}
	if ch == nil {
		return apiErr(http.StatusForbidden, "You don't have access to that folder.")
	}
	writeJSON(w, 200, ch)
	return nil
}

// push checks and applies each op on its own: one bad op doesn't block the others, and the
// database is free for other devices between ops.
func push(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var req RawPushRequest
	if err := decodeJSON(r, &req, PushBytes); err != nil {
		return err
	}
	if len(req.Ops) > OpsPerPush {
		return apiErr(http.StatusBadRequest, fmt.Sprintf("Send at most %d changes at a time.", OpsPerPush))
	}
	refs := 0
	for _, o := range req.Ops {
		if list, ok := o.Get("refs").V.([]any); ok {
			refs += len(list)
		}
	}
	if refs > RefsPerPush {
		return apiErr(http.StatusBadRequest, fmt.Sprintf("These changes use more than %d files; send fewer at a time.", RefsPerPush))
	}
	quota := a.QuotaFor(&s.User)
	use := newStorageUse()
	results := make([]OpResult, 0, len(req.Ops))
	// Changes before one that fails are saved, so they're signalled however this ends.
	var changed []ID
	defer func() {
		if len(changed) > 0 {
			a.signalSpaces(s.App, s.DeviceID, changed)
		}
	}()
	for _, raw := range req.Ops {
		var opID *ID
		if s, ok := raw.Get("op_id").V.(string); ok && isID(s) {
			id := ID(s)
			opID = &id
		}
		var op Op
		var valid *ValidOp
		perr := fromValue(raw.V, &op)
		if perr == nil {
			valid, perr = ParseValidOp(op)
		}
		var result OpResult
		switch {
		case perr == nil:
			if err := a.DB.Run(func(c *Conn) (err error) {
				var spaces []ID
				result, spaces, err = recordsPush(c, s, valid, quota, use)
				for _, space := range spaces {
					if !slices.Contains(changed, space) {
						changed = append(changed, space)
					}
				}
				return
			}); err != nil {
				return err
			}
		case opID != nil:
			result = OpResult{OpID: *opID, Outcome: outcomeInvalid(perr.Error())}
		default:
			return apiErr(http.StatusBadRequest, "Every change needs an op_id: "+perr.Error())
		}
		results = append(results, result)
	}
	writeJSON(w, 200, PushResponse{Results: results})
	return nil
}
