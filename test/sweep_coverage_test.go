package test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/web"
)

var routeKey = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE) /\S*$`)

// parseFiles parses the Go files that match glob.
func parseFiles(t *testing.T, glob string) []*ast.File {
	t.Helper()
	paths, err := filepath.Glob(glob)
	must(t, err)
	if len(paths) == 0 {
		t.Fatalf("no files match %s", glob)
	}
	fset := token.NewFileSet()
	var out []*ast.File
	for _, p := range paths {
		f, err := parser.ParseFile(fset, p, nil, 0)
		must(t, err)
		out = append(out, f)
	}
	return out
}

// sweptRoutes lists every "METHOD /path" the web package's scope sweep names.
func sweptRoutes(t *testing.T) []string {
	t.Helper()
	var keys []string
	for _, f := range parseFiles(t, "../internal/web/sweep_*_test.go") {
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil && routeKey.MatchString(s) {
					keys = append(keys, s)
				}
			}
			return true
		})
	}
	return keys
}

// registeredRoutes lists what the web package registers: every area, with no
// dependencies, since registering a route calls nothing.
func registeredRoutes() []web.Route {
	areas := (&web.Docs{}).Areas()
	areas.Session = web.SessionArea(web.SessionDeps{})
	areas.Auth = web.AuthArea(web.AuthDeps{})
	areas.Settings = web.SettingsArea(web.SettingsDeps{})
	return web.Routes(areas).Routes()
}

// sweptTools lists the tools the MCP package's scope sweep has a row for.
func sweptTools(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, f := range parseFiles(t, "../internal/mcp/mcp_test.go") {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "sweepRows" {
				continue
			}
			// Only the rows of the returned map: each row's own arguments are keyed too.
			for _, st := range fn.Body.List {
				ret, ok := st.(*ast.ReturnStmt)
				if !ok || len(ret.Results) != 1 {
					continue
				}
				if cl, ok := ret.Results[0].(*ast.CompositeLit); ok {
					for _, e := range cl.Elts {
						if kv, ok := e.(*ast.KeyValueExpr); ok {
							if lit, ok := kv.Key.(*ast.BasicLit); ok && lit.Kind == token.STRING {
								s, _ := strconv.Unquote(lit.Value)
								names = append(names, s)
							}
						}
					}
				}
			}
		}
	}
	return names
}

// missing returns what is in want and not in have, sorted.
func missing(want, have []string) []string {
	var out []string
	for _, w := range want {
		if !slices.Contains(have, w) {
			out = append(out, w)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func TestEveryRegisteredRouteIsInTheScopeSweepAndAnswersInTheRunningApp(t *testing.T) {
	t.Parallel()
	routes, swept := registeredRoutes(), sweptRoutes(t)
	var registered []string
	for _, rt := range routes {
		registered = append(registered, rt.Key())
	}
	if len(registered) < 80 {
		t.Fatalf("only %d routes registered: the check is not seeing the areas", len(registered))
	}
	if m := missing(registered, swept); len(m) > 0 {
		t.Errorf("routes registered without a row in the scope sweep (internal/web/sweep_*_test.go): %v", m)
	}
	if m := missing(swept, registered); len(m) > 0 {
		t.Errorf("sweep rows for routes that are not registered: %v", m)
	}

	// The sweep covers the route table; this checks the running app mounts all of it.
	r := newRig(t)
	anon := r.browser()
	for _, rt := range routes {
		if rt.Public {
			continue
		}
		path := regexp.MustCompile(`\{[a-z]+\}`).ReplaceAllString(rt.Pattern, "1")
		if got := anon.do(rt.Method, path, nil, nil); got.Code != 401 {
			t.Errorf("%s answers %d to a visitor who is not signed in, want 401 (a 404 means the app does not mount it)", rt.Key(), got.Code)
		}
	}
}

func TestEveryMCPToolIsInTheScopeSweep(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	tools := r.connectClaude(r.signedIn(alex)).tools()
	if len(tools) < 10 {
		t.Fatalf("the app offers only %v", tools)
	}
	swept := sweptTools(t)
	if m := missing(tools, swept); len(m) > 0 {
		t.Errorf("MCP tools without a row in the scope sweep (internal/mcp/mcp_test.go): %v", m)
	}
	if m := missing(swept, tools); len(m) > 0 {
		t.Errorf("sweep rows for tools the app does not offer: %v", m)
	}
}

// mountedPublicRoutes lists the routes the app mounts itself, beside the web
// package's areas: the upload link and the OAuth endpoints.
func mountedPublicRoutes(t *testing.T) []string {
	t.Helper()
	var keys []string
	for _, f := range parseFiles(t, "../internal/app/app.go") {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "mountPublic" {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				cl, ok := n.(*ast.CompositeLit)
				if !ok || len(cl.Elts) < 2 {
					return true
				}
				var parts []string
				for _, e := range cl.Elts[:2] {
					lit, ok := e.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return true
					}
					s, _ := strconv.Unquote(lit.Value)
					parts = append(parts, s)
				}
				if routeKey.MatchString(parts[0] + " " + parts[1]) {
					keys = append(keys, parts[0]+" "+parts[1])
				}
				return true
			})
		}
	}
	return keys
}

// publicSweep calls each route the app mounts itself with no credentials and
// says what a stranger may get: never a document, and never a session.
var publicSweep = map[string]struct {
	path  string
	allow []int
}{
	"POST /drop":         {"/drop", []int{404}},
	"POST /drop/{token}": {"/drop/not-a-link", []int{404}},
	"GET /.well-known/oauth-protected-resource":     {"/.well-known/oauth-protected-resource", []int{200}},
	"GET /.well-known/oauth-protected-resource/mcp": {"/.well-known/oauth-protected-resource/mcp", []int{200}},
	"GET /.well-known/oauth-authorization-server":   {"/.well-known/oauth-authorization-server", []int{200}},
	"POST /oauth/register":                          {"/oauth/register", []int{400}},
	"GET /oauth/authorize":                          {"/oauth/authorize", []int{400}},
	"POST /oauth/authorize":                         {"/oauth/authorize", []int{400, 401, 403}},
	"POST /oauth/token":                             {"/oauth/token", []int{400, 401}},
}

func TestEveryRouteTheAppMountsItselfIsSweptAsAStranger(t *testing.T) {
	t.Parallel()
	mounted := mountedPublicRoutes(t)
	if len(mounted) < 7 {
		t.Fatalf("found only %v in the app's own routes", mounted)
	}
	var covered []string
	for k := range publicSweep {
		covered = append(covered, k)
	}
	if m := missing(mounted, covered); len(m) > 0 {
		t.Errorf("routes the app mounts without a stranger's sweep row (test/sweep_coverage_test.go): %v", m)
	}
	if m := missing(covered, mounted); len(m) > 0 {
		t.Errorf("sweep rows for routes the app does not mount: %v", m)
	}

	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	r.seed(alex, 1, "Private energy bill", "2026-01-01", strings.Repeat("9", 64))
	anon := r.browser()
	for key, row := range publicSweep {
		method, _, _ := strings.Cut(key, " ")
		var body any
		if method == "POST" {
			body = url.Values{}
		}
		got := anon.do(method, row.path, body, nil)
		if !slices.Contains(row.allow, got.Code) {
			t.Errorf("%s answers %d, want one of %v: %s", key, got.Code, row.allow, got.Body)
		}
		if strings.Contains(string(got.Body), "Private energy bill") || len(anon.cookies) > 0 {
			t.Errorf("%s gave a stranger something: %s %v", key, got.Body, anon.cookies)
		}
	}
}
