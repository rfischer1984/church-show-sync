package server

// Routing, errors and request extractors shared by every route.

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
)

// ------------------------------------------------------------------ routing

// HandlerFunc is a route handler: it writes its answer, or returns an *APIError (or any
// other error, which is logged and answered 500).
type HandlerFunc func(a *App, w http.ResponseWriter, r *http.Request) error

// Mux collects routes with net/http ServeMux-style patterns ("GET /v1/blobs/{hash}").
// It matches them the way axum's router does: the path first, a static segment winning
// over a {param} at the same place whatever the method (so `GET /v1/blobs/info` is 405, not a
// lookup of a hash called "info"); then the method, with 405 and an empty body when it isn't
// one the path has; and the JSON 404 fallback.
type Mux struct {
	paths []*muxPath
}

// muxPath is one registered path with the handler for each of its methods.
type muxPath struct {
	path     string
	segs     []string
	params   []string // the {name} at each segment, "" for a static one
	methods  []string // in the order registered, for Allow
	handlers map[string]http.Handler
}

// Handle registers a handler for a pattern "METHOD /path".
func (m *Mux) Handle(pattern string, h http.Handler) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		panic("routes need a method: " + pattern)
	}
	var p *muxPath
	for _, q := range m.paths {
		if q.path == path {
			p = q
		}
	}
	if p == nil {
		p = &muxPath{path: path, segs: segments(path), handlers: map[string]http.Handler{}}
		for _, seg := range p.segs {
			name := ""
			if strings.HasPrefix(seg, "{") {
				name = strings.Trim(seg, "{}")
			}
			p.params = append(p.params, name)
		}
		m.paths = append(m.paths, p)
	}
	if _, dup := p.handlers[method]; dup {
		panic("route registered twice: " + pattern)
	}
	p.methods = append(p.methods, method)
	p.handlers[method] = h
}

// HandleFunc registers a plain http.HandlerFunc.
func (m *Mux) HandleFunc(pattern string, h http.HandlerFunc) { m.Handle(pattern, h) }

// Route registers an API handler.
func (m *Mux) Route(a *App, pattern string, h HandlerFunc) { m.Handle(pattern, a.handle(h)) }

func segments(p string) []string { return strings.Split(strings.TrimPrefix(p, "/"), "/") }

func allowHeader(methods []string) string {
	all := append([]string{}, methods...)
	if slices.Contains(all, "GET") && !slices.Contains(all, "HEAD") {
		all = append(all, "HEAD")
	}
	return strings.Join(all, ",")
}

// match is the registered path that answers reqSegs the way axum's router (matchit) picks:
// of the paths that match, the one whose first differing segment is static rather than a
// {param}. Paths aren't cleaned first: a {param} matches "." or "..", or nothing at all
// unless it's the last segment (then the route checks the value and answers 400).
func (m *Mux) match(reqSegs []string) *muxPath {
	var best *muxPath
	for _, p := range m.paths {
		if len(p.segs) != len(reqSegs) {
			continue
		}
		ok := true
		for i, seg := range p.segs {
			if p.params[i] != "" && reqSegs[i] == "" && i == len(p.segs)-1 || p.params[i] == "" && seg != reqSegs[i] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if best == nil {
			best = p
			continue
		}
		for i := range p.segs {
			if (p.params[i] == "") != (best.params[i] == "") {
				if p.params[i] == "" {
					best = p
				}
				break
			}
		}
	}
	return best
}

func requestSegments(r *http.Request) []string {
	segs := segments(r.URL.EscapedPath())
	for i, s := range segs {
		if u, err := url.PathUnescape(s); err == nil {
			segs[i] = u
		}
	}
	return segs
}

// Router is every route the server answers, except on Local Connections (LocalRouter).
func Router(a *App) http.Handler {
	m := &Mux{}
	registerApp(m, a)
	registerSetup(m, a)
	registerTeamsAdmin(m, a)
	registerAdminPages(m, a)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limitBodyTime(w, r, strangerBodyTime, 0)
		m.ServeHTTP(w, r)
	})
}

// registerApp is the routes that aren't only for the admin page.
func registerApp(m *Mux, a *App) {
	registerAPI(m, a)
	registerTeams(m, a)
	registerSharesAdmin(m, a)
	registerTeamServices(m, a)
	registerResumable(m, a)
	registerTeamTemplates(m, a)
}

func (m *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segs := requestSegments(r)
	p := m.match(segs)
	if p == nil {
		writeError(w, &APIError{http.StatusNotFound, nothingThere})
		return
	}
	h := p.handlers[r.Method]
	if h == nil && r.Method == "HEAD" {
		h = p.handlers["GET"]
	}
	if h == nil {
		w.Header().Set("Allow", allowHeader(p.methods))
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	for i, name := range p.params {
		if name != "" {
			r.SetPathValue(name, segs[i])
		}
	}
	h.ServeHTTP(w, r)
}

// ------------------------------------------------------------------ errors and extractors

// APIError is an answer with a status and a message an app can show as is: `{"error": msg}`.
type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string { return e.Msg }

func apiErr(code int, msg string) *APIError { return &APIError{code, msg} }

const nothingThere = "There's nothing at that address."

const internalError = "The sync server had a problem. Try again in a moment; if it keeps happening, tell the server's admin."

func writeError(w http.ResponseWriter, e *APIError) {
	writeJSON(w, e.Code, ErrorBody{Error: e.Msg})
}

// writeJSON writes v as JSON with a status.
func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := marshalJSON(v)
	if err != nil {
		slog.Error("writing JSON: " + err.Error())
		code = http.StatusInternalServerError
		b, _ = marshalJSON(ErrorBody{Error: internalError})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

// handle adapts a HandlerFunc: unexpected failures are logged in full; the device gets a
// plain message.
func (a *App) handle(h HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				slog.Error(fmt.Sprintf("panic: %v", p))
				writeError(w, apiErr(http.StatusInternalServerError, internalError))
			}
		}()
		err := h(a, w, r)
		if err == nil {
			return
		}
		var e *APIError
		if errors.As(err, &e) {
			writeError(w, e)
			return
		}
		slog.Error(err.Error())
		writeError(w, apiErr(http.StatusInternalServerError, internalError))
	}
}

// isJSONContentType is axum's check: application/json, or application/<anything>+json.
func isJSONContentType(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		return false
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	typ, sub, ok := strings.Cut(mt, "/")
	return ok && typ == "application" && (sub == "json" || strings.HasSuffix(sub, "+json"))
}

// decodeJSON reads a JSON body of at most limit bytes into v; a bad body gets the same
// `{"error"}` shape as every other error.
func decodeJSON(r *http.Request, v any, limit int64) error {
	if !isJSONContentType(r) {
		return apiErr(http.StatusBadRequest, "The request isn't in the expected form: Expected request with `Content-Type: application/json`")
	}
	if r.ContentLength > limit {
		return apiErr(http.StatusRequestEntityTooLarge, "That request is too big.")
	}
	data, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, limit))
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return apiErr(http.StatusRequestTimeout, "The request took too long to arrive. Try again.")
	}
	if err != nil {
		return apiErr(http.StatusRequestEntityTooLarge, "That request is too big.")
	}
	if err := decodeJSONBytes(data, v); err != nil {
		return apiErr(http.StatusBadRequest, "The request isn't in the expected form: "+err.Error())
	}
	return nil
}

// queryArgs reads the query string into v.
func queryArgs(r *http.Request, v any) error {
	if err := decodeQuery(r.URL.RawQuery, v); err != nil {
		return apiErr(http.StatusBadRequest, "The address isn't in the expected form: Failed to deserialize query string: "+err.Error())
	}
	return nil
}

// pathArg reads and checks one path value.
func pathArg[T any](r *http.Request, name string, parse func(string) (T, error)) (T, error) {
	v, err := parse(r.PathValue(name))
	if err != nil {
		var zero T
		return zero, apiErr(http.StatusBadRequest, "The address isn't in the expected form: Invalid URL: "+err.Error())
	}
	return v, nil
}

func visibleASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if (s[i] < 32 && s[i] != '\t') || s[i] == 127 || s[i] >= 128 {
			return false
		}
	}
	return true
}

// session is who the request is from, by its bearer token.
func session(a *App, r *http.Request) (*Session, error) {
	return authenticated(a, r, requestSeen(a, r))
}

// listeningSession is session for a request that only waits for a signal, or asks about the
// server. It isn't recorded as
// a check-in: Ready and Up to date on the admin page mean a computer fetched since a change,
// not that it was told about one.
func listeningSession(a *App, r *http.Request) (*Session, error) {
	return authenticated(a, r, nil)
}

func authenticated(a *App, r *http.Request, seen *deviceSeen) (*Session, error) {
	h := r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(h, "Bearer ")
	token = strings.TrimSpace(token)
	if !visibleASCII(h) || !ok || token == "" || len(token) > 200 {
		callerRefused(r)
		return nil, apiErr(http.StatusUnauthorized, "Sign in first.")
	}
	th := tokenHash(token)
	var s *Session
	if err := a.DB.Run(func(c *Conn) (err error) { s, err = accountsAuthenticate(c, th, seen); return }); err != nil {
		return nil, err
	}
	if s == nil {
		callerRefused(r)
		return nil, apiErr(http.StatusUnauthorized, "This device was signed out. Sign in again.")
	}
	callerSignedIn(r, s)
	return s, nil
}

func headerValue(r *http.Request, k string) *string {
	v, ok := r.Header[http.CanonicalHeaderKey(k)]
	if !ok || len(v) == 0 || len(v[0]) > 2000 || !visibleASCII(v[0]) {
		return nil
	}
	return &v[0]
}

// clientIP is the key sign-in limits use for the caller (see clientAddr).
func clientIP(a *App, r *http.Request) string {
	return LimitKey(clientAddr(a, r))
}

// clientAddr is the caller's address (see Config.ClientIP): a forwarded address counts only
// from a trusted proxy or Cloudflare. 0.0.0.0 when the peer's address can't be read.
func clientAddr(a *App, r *http.Request) netip.Addr {
	peer := netip.IPv4Unspecified()
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		peer = ap.Addr()
	}
	forwarded, cloudflare := headerValue(r, "x-forwarded-for"), headerValue(r, "cf-connecting-ip")
	ip := a.Config.ClientIP(peer, forwarded, cloudflare)
	if (forwarded != nil || cloudflare != nil) && ip == peer.Unmap() {
		warnUntrustedProxy(peer)
	}
	return ip
}

var warned atomic.Bool

// warnUntrustedProxy: a proxy that isn't in SYNC_TRUSTED_PROXIES makes every visitor share
// its address, so 50 failed sign-ins from anyone would block sign-in for everyone. Say so
// once in the log.
func warnUntrustedProxy(peer netip.Addr) {
	if !warned.Swap(true) {
		p := peer.String()
		slog.Warn(fmt.Sprintf("A request from %s carried a forwarded address, but %s isn't in SYNC_TRUSTED_PROXIES, so sign-in limits count every visitor behind it as one. If %s is your reverse proxy, add it (or its range) to SYNC_TRUSTED_PROXIES.", p, p, p))
	}
}
