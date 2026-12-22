package web

import (
	"net/http"
	"strings"

	"github.com/rossetv/archive/internal/authz"
)

// Route is one registered endpoint.
type Route struct {
	Method  string
	Pattern string // path pattern as ServeMux reads it, e.g. /api/documents/{id}
	Perm    authz.Perm
	Public  bool // needs no sign-in
	// Recovery lets a recovery session use the route; other routes refuse it.
	Recovery bool
	Handler  http.HandlerFunc
}

// Key names the route the way sweep tables do: "GET /api/documents/{id}".
func (r Route) Key() string { return r.Method + " " + r.Pattern }

// Registry collects the routes of every area.
type Registry struct{ routes []Route }

// Handle registers a route for signed-in callers holding perm (0 means any
// signed-in user).
func (r *Registry) Handle(method, pattern string, perm authz.Perm, h http.HandlerFunc) {
	r.routes = append(r.routes, Route{Method: method, Pattern: pattern, Perm: perm, Handler: h})
}

// HandleRecovery is Handle for a route a recovery session may also use: those
// that regain sign-in, and nothing else.
func (r *Registry) HandleRecovery(method, pattern string, perm authz.Perm, h http.HandlerFunc) {
	r.routes = append(r.routes, Route{Method: method, Pattern: pattern, Perm: perm, Recovery: true, Handler: h})
}

// HandlePublic registers a route that needs no sign-in, such as password login.
func (r *Registry) HandlePublic(method, pattern string, h http.HandlerFunc) {
	r.routes = append(r.routes, Route{Method: method, Pattern: pattern, Public: true, Handler: h})
}

// Routes returns what has been registered.
func (r *Registry) Routes() []Route { return r.routes }

// Area registers the routes of one part of the API.
type Area func(*Registry)

// Areas holds one registration func per part of the API; nil means none yet.
type Areas struct {
	Session, Library, Document, Bulk, Upload, Values, Activity, Trash, Auth, Settings Area
}

// Routes runs every area's registration and returns the registry.
func Routes(a Areas) *Registry {
	r := &Registry{}
	for _, f := range []Area{a.Session, a.Library, a.Document, a.Bulk, a.Upload, a.Values, a.Activity, a.Trash, a.Auth, a.Settings} {
		if f != nil {
			f(r)
		}
	}
	return r
}

func validRoute(rt Route) bool {
	return rt.Handler != nil && strings.HasPrefix(rt.Pattern, "/") && rt.Method != ""
}
