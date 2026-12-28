// Package web is the HTTP layer: security headers, sign-in, forgery checks,
// the route registry and the web shell.
package web

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/limits"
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
	// DropLimit wraps everything at or under /drop; nil means no limit.
	DropLimit func(http.Handler) http.Handler
	// DropReadDeadline is the time a body without a sign-in has to arrive; zero,
	// as outside tests, means limits.DropReadDeadline.
	DropReadDeadline time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Server is the HTTP handler.
type Server struct {
	auth     *auth.Service
	settings *settings.Store
	verifier Verifier
	seclog   *seclog.Log
	shell    *shellFiles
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

// New builds the handler: every registered route, /healthz, the shell, a JSON
// 404 for unknown /api paths and the door in front of /drop.
func New(d Deps, reg *Registry) http.Handler {
	s := &Server{auth: d.Auth, settings: d.Settings, verifier: d.Verifier, seclog: d.SecLog, shell: newShellFiles(d.Static), clock: d.Now, mux: http.NewServeMux()}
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
	if d.DropReadDeadline == 0 {
		d.DropReadDeadline = limits.DropReadDeadline
	}
	return ReadWithin(d.DropReadDeadline, s.protect(dropDoor(d, compress(s.mux))))
}

// AskAnew ends the use of an upload link, and DeadLink answers for one that
// takes no file.
const (
	AskAnew  = "ask once for a new link; if that fails too, skip this file and report it"
	DeadLink = "this upload link is unknown, used or expired; look in Archive whether the file is there, and if it is not, " + AskAnew
)

// UnderDrop says whether a request is for /drop, anything below it or a whole
// link sent as an address, its # escaped, in any spelling. A router in front of
// New must send these to it untouched.
func UnderDrop(u *url.URL) bool {
	for _, p := range []string{u.Path, path.Clean(u.Path)} {
		if p == "/drop" || strings.HasPrefix(p, "/drop/") || strings.HasPrefix(p, "/drop#") {
			return true
		}
	}
	return false
}

// dropDoor lets only POST /drop through to next, and keeps everything below it
// from reaching the shell or being redirected to it.
func dropDoor(d Deps, next http.Handler) http.Handler {
	var route http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The escaped path is what the mux matches.
		switch {
		case r.URL.EscapedPath() != "/drop" && r.Method == http.MethodPost:
			// Most likely a link's code put in the address.
			Error(w, http.StatusNotFound, DeadLink)
		case r.URL.EscapedPath() != "/drop":
			Error(w, http.StatusNotFound, "not found")
		case r.Method != http.MethodPost:
			w.Header().Set("Allow", http.MethodPost)
			Error(w, http.StatusMethodNotAllowed, "method not allowed")
		default:
			next.ServeHTTP(w, r)
		}
	})
	if d.DropLimit != nil {
		route = d.DropLimit(route)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !UnderDrop(r.URL) {
			next.ServeHTTP(w, r)
			return
		}
		// The link is the whole of the permission: a cookie sent along must not sign anyone in.
		r.Header.Del("Cookie")
		w.Header().Set("Cache-Control", "no-store")
		// The upload handler gives itself longer once a link is claimed.
		route.ServeHTTP(w, r)
	})
}

// ReadWithin gives every body a short time to arrive, so that an unknown sender
// cannot hold a connection. It is lifted for someone signed in.
func ReadWithin(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// With no body the server is already reading for a hang-up, and a deadline would look like one.
		if r.ContentLength != 0 {
			setReadDeadline(w, time.Now().Add(d))
		}
		next.ServeHTTP(w, r)
	})
}

// LiftReadDeadline lets the rest of a body take as long as it needs.
func LiftReadDeadline(w http.ResponseWriter) { setReadDeadline(w, time.Time{}) }

func setReadDeadline(w http.ResponseWriter, t time.Time) {
	err := http.NewResponseController(w).SetReadDeadline(t)
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		slog.Error("web: set read deadline", "err", err)
	}
}

// fallback answers what no route claimed: a JSON 404 under /api, the shell for
// other GETs.
func (s *Server) fallback(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/"):
		Error(w, http.StatusNotFound, "not found")
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		s.shell.ServeHTTP(w, r)
	default:
		w.Header().Set("Allow", "GET, HEAD")
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
