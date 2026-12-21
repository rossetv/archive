// Package web is the HTTP layer: security headers, sign-in, forgery checks,
// the route registry and the web shell.
package web

import (
	"context"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

const csp = "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// freshWindow is how recent an Access token must be to count as a fresh sign-in.
const freshWindow = 5 * time.Minute

// Verifier checks Cloudflare Access tokens; *cfaccess.Verifier is the real one.
type Verifier interface {
	Verify(ctx context.Context, token, team, audience string) (cfaccess.Claims, error)
}

// Deps is what the server needs.
type Deps struct {
	Auth     *auth.Service
	Settings *settings.Store
	Verifier Verifier
	// SecLog is optional; when set, Cloudflare sign-ins and refusals are recorded.
	SecLog *seclog.Log
	// Static is the web shell's files at the site root: index.html, css/, js/.
	Static fs.FS
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Server is the HTTP handler.
type Server struct {
	auth     *auth.Service
	settings *settings.Store
	verifier Verifier
	seclog   *seclog.Log
	static   fs.FS
	clock    func() time.Time
	mux      *http.ServeMux
	access   accessSeen
}

func (s *Server) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// New builds the handler: every registered route, /healthz, the shell and a
// JSON 404 for unknown /api paths.
func New(d Deps, reg *Registry) http.Handler {
	s := &Server{auth: d.Auth, settings: d.Settings, verifier: d.Verifier, seclog: d.SecLog, static: d.Static, clock: d.Now, mux: http.NewServeMux()}
	for _, rt := range reg.Routes() {
		if !validRoute(rt) {
			panic("web: bad route " + rt.Key())
		}
		s.mux.Handle(rt.Key(), s.guard(rt))
	}
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	s.mux.HandleFunc("/", s.fallback)
	return s.protect(s.mux)
}

// fallback answers what no route claimed: a JSON 404 under /api, the shell for
// other GETs.
func (s *Server) fallback(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/"):
		Error(w, http.StatusNotFound, "not found")
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		s.shell(w, r)
	default:
		w.Header().Set("Allow", "GET, HEAD")
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// shell serves a shell file, or index.html for any other path so the
// browser's router can take it (/setup/{token}, /l/{token}, screens).
func (s *Server) shell(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if st, err := fs.Stat(s.static, name); name != "" && err == nil && !st.IsDir() {
		http.ServeFileFS(w, r, s.static, name) //nolint:gosec // name is cleaned and an fs.FS rejects escapes
		return
	}
	if strings.HasPrefix(name, "css/") || strings.HasPrefix(name, "js/") {
		http.NotFound(w, r)
		return
	}
	// index.html must revalidate so a new release is seen at once.
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, s.static, "index.html")
}
