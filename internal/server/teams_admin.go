package server

// The Admin page and its team management routes. The routes
// that change a team are under /v1/admin/teams….

import (
	_ "embed"
	"net/http"
)

//go:embed static/admin.html
var adminPage []byte

func registerTeamsAdmin(m *Mux, a *App) {
	m.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; frame-ancestors 'none'")
		_, _ = w.Write(adminPage)
	})
	registerTeamRoutes(m, a, "/v1/admin/teams", accessAdminPage, false)
}
