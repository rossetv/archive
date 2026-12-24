package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
)

type noVerifier struct{}

func (noVerifier) Verify(context.Context, string, string, string) (cfaccess.Claims, error) {
	return cfaccess.Claims{}, errors.New("no")
}

// tokenVerifier accepts one token for one email.
type tokenVerifier struct{ token, email string }

func (v tokenVerifier) Verify(_ context.Context, tok, _, _ string) (cfaccess.Claims, error) {
	if tok != v.token {
		return cfaccess.Claims{}, errors.New("bad token")
	}
	return cfaccess.Claims{Email: v.email, IssuedAt: time.Now()}, nil
}

func testShell() fstest.MapFS {
	return fstest.MapFS{
		"index.html":  {Data: []byte("<!doctype html>shell")},
		"css/app.css": {Data: []byte("body{}")},
		"js/main.js":  {Data: []byte("//js")},
	}
}

// testRoutes has one route of each kind the middleware cares about.
func testRoutes() *Registry {
	return Routes(Areas{Library: func(r *Registry) {
		r.Handle("GET", "/api/ping", 0, func(w http.ResponseWriter, r *http.Request) {
			p, _ := PrincipalFrom(r.Context())
			JSON(w, 200, map[string]any{"user": p.UserID, "ip": ClientIP(r.Context())})
		})
		r.Handle("POST", "/api/ping", 0, func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, map[string]bool{"ok": true}) })
		r.HandleRecovery("GET", "/api/recover-ok", 0, func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, nil) })
		r.Handle("GET", "/api/admin", authz.ManageSettings, func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, nil) })
		r.Handle("GET", "/api/missing", 0, func(w http.ResponseWriter, _ *http.Request) { Fail(w, fmt.Errorf("x: %w", store.ErrNotFound)) })
		r.HandlePublic("POST", "/api/open", func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, nil) })
		r.HandlePublic("POST", "/drop", func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, nil) })
		r.HandlePublic("POST", "/drop/{token}", func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, nil) })
	}})
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestSecurityHeadersEverywhere(t *testing.T) {
	f := newSweepFixture(t)
	h := newSweepServer(f, testRoutes())
	for _, path := range []string{"/", "/healthz", "/css/app.css", "/api/ping", "/api/nope", "/setup/abc"} {
		rec := serve(h, httptest.NewRequest("GET", path, nil))
		want := map[string]string{
			"Content-Security-Policy": "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
			"X-Content-Type-Options":  "nosniff",
			"Referrer-Policy":         "no-referrer",
		}
		for k, v := range want {
			if got := rec.Header().Get(k); got != v {
				t.Errorf("%s %s = %q, want %q", path, k, got, v)
			}
		}
	}
}

func TestNoStoreOnlyOnAPI(t *testing.T) {
	f := newSweepFixture(t)
	h := newSweepServer(f, testRoutes())
	for path, want := range map[string]string{"/api/ping": "private, no-store", "/api/nope": "private, no-store", "/api/open": "private, no-store", "/healthz": ""} {
		if got := serve(h, httptest.NewRequest("GET", path, nil)).Header().Get("Cache-Control"); got != want {
			t.Errorf("%s Cache-Control = %q, want %q", path, got, want)
		}
	}
}

func TestCSRFMatrix(t *testing.T) {
	f := newSweepFixture(t)
	ctx := context.Background()
	if err := f.Settings.Put(ctx, settings.KeyPublicURL, "https://archive.example.com"); err != nil {
		t.Fatal(err)
	}
	h := newSweepServer(f, testRoutes())
	cases := []struct {
		name    string
		header  map[string]string
		want    int
		methods string
	}{
		{"no header", map[string]string{"Origin": "https://archive.example.com"}, 403, "POST"},
		{"wrong header value", map[string]string{"X-Archive": "0", "Origin": "https://archive.example.com"}, 403, "POST"},
		{"header but no origin proof", map[string]string{"X-Archive": "1"}, 403, "POST"},
		{"origin match", map[string]string{"X-Archive": "1", "Origin": "https://archive.example.com"}, 200, "POST"},
		{"origin other site", map[string]string{"X-Archive": "1", "Origin": "https://evil.example.org"}, 403, "POST"},
		{"origin same host other scheme", map[string]string{"X-Archive": "1", "Origin": "http://archive.example.com"}, 403, "POST"},
		{"sec-fetch same-origin", map[string]string{"X-Archive": "1", "Sec-Fetch-Site": "same-origin"}, 200, "POST"},
		{"sec-fetch cross-site", map[string]string{"X-Archive": "1", "Sec-Fetch-Site": "cross-site"}, 403, "POST"},
		{"origin proof without header", map[string]string{"Sec-Fetch-Site": "same-origin"}, 403, "POST"},
		{"get needs nothing", nil, 200, "GET"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.methods, "/api/ping", nil)
		r.AddCookie(f.AlexCookie)
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		if got := serve(h, r).Code; got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
	// Public routes under /api are checked too.
	r := httptest.NewRequest("POST", "/api/open", nil)
	if got := serve(h, r).Code; got != 403 {
		t.Errorf("public POST without header: %d, want 403", got)
	}
}

func TestBearerRefusedOnAPIAndDrop(t *testing.T) {
	f := newSweepFixture(t)
	h := newSweepServer(f, testRoutes())
	for _, c := range []struct{ method, path string }{{"GET", "/api/ping"}, {"POST", "/api/open"}, {"POST", "/drop/tok"}} {
		r := f.as(f.Alex, c.method, c.path, nil)
		r.Header.Set("Authorization", "Bearer abc")
		if got := serve(h, r).Code; got != 401 {
			t.Errorf("%s %s with bearer: %d, want 401", c.method, c.path, got)
		}
	}
}

func TestSignInRequiredAndPermsChecked(t *testing.T) {
	f := newSweepFixture(t)
	h := newSweepServer(f, testRoutes())
	if got := serve(h, httptest.NewRequest("GET", "/api/ping", nil)).Code; got != 401 {
		t.Errorf("anonymous: %d, want 401", got)
	}
	if got := serve(h, f.as(f.Sam, "GET", "/api/admin", nil)).Code; got != 403 {
		t.Errorf("missing perm: %d, want 403", got)
	}
	rec := serve(h, f.as(f.Sam, "GET", "/api/ping", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), fmt.Sprintf(`"user":%d`, f.Sam)) {
		t.Errorf("signed in: %d %s", rec.Code, rec.Body)
	}
	bad := httptest.NewRequest("GET", "/api/ping", nil)
	bad.AddCookie(&http.Cookie{Name: SessionCookie, Value: "nonsense"})
	if got := serve(h, bad).Code; got != 401 {
		t.Errorf("unknown cookie: %d, want 401", got)
	}
}

func TestNotFoundMapsTo404JSON(t *testing.T) {
	f := newSweepFixture(t)
	rec := serve(newSweepServer(f, testRoutes()), f.as(f.Sam, "GET", "/api/missing", nil))
	if rec.Code != 404 || strings.TrimSpace(rec.Body.String()) != `{"error":"not found"}` {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
}

func cloudflare(t *testing.T, f *sweepFixture, v Verifier) http.Handler {
	t.Helper()
	err := f.Settings.Put(context.Background(), settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: "acme.cloudflareaccess.com", WebAudience: "aud"})
	if err != nil {
		t.Fatal(err)
	}
	return New(Deps{Auth: f.Auth, Settings: f.Settings, Verifier: v, Static: testShell()}, testRoutes())
}

func TestCloudflareModeUsesTokenNotNormalCookie(t *testing.T) {
	f := newSweepFixture(t)
	h := cloudflare(t, f, tokenVerifier{token: "good", email: "sam@example.com"})

	r := f.as(f.Alex, "GET", "/api/ping", nil)
	r.Header.Set(cfaccess.Header, "good")
	rec := serve(h, r)
	if !strings.Contains(rec.Body.String(), fmt.Sprintf(`"user":%d`, f.Sam)) {
		t.Errorf("token should win over a normal cookie: %s", rec.Body)
	}
	if got := serve(h, f.as(f.Alex, "GET", "/api/ping", nil)).Code; got != 401 {
		t.Errorf("normal cookie without token: %d, want 401", got)
	}
	r = httptest.NewRequest("GET", "/api/ping", nil)
	r.Header.Set(cfaccess.Header, "forged")
	if got := serve(h, r).Code; got != 401 {
		t.Errorf("bad token: %d, want 401", got)
	}
	r = httptest.NewRequest("GET", "/api/ping", nil)
	r.Header.Set(cfaccess.Header, "good")
	f2 := newSweepFixture(t) // a token for an email no user has
	if got := serve(cloudflare(t, f2, tokenVerifier{token: "good", email: "nobody@example.com"}), r).Code; got != 401 {
		t.Errorf("unknown email: %d, want 401", got)
	}
}

func TestRecoverySessionIsLimitedToRecoveryRoutes(t *testing.T) {
	f := newSweepFixture(t)
	direct := newSweepServer(f, testRoutes())
	fcf := newSweepFixture(t)
	cf := cloudflare(t, fcf, noVerifier{})
	for name, h := range map[string]http.Handler{"direct": direct, "cloudflare": cf} {
		fx := f
		if name == "cloudflare" {
			fx = fcf
		}
		tok, err := fx.Auth.CreateSession(context.Background(), f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
		if err != nil {
			t.Fatal(err)
		}
		get := func(path string) *httptest.ResponseRecorder {
			r := httptest.NewRequest("GET", path, nil)
			r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
			return serve(h, r)
		}
		if got := get("/api/recover-ok").Code; got != 200 {
			t.Errorf("%s: allowed route: %d, want 200", name, got)
		}
		for _, p := range []string{"/api/ping", "/api/admin"} {
			if got := get(p).Code; got != 403 {
				t.Errorf("%s: %s: %d, want 403", name, p, got)
			}
		}
		if got := get("/").Code; got != 200 {
			t.Errorf("%s: shell: %d, want 200", name, got)
		}
	}
	// A normal session is unaffected by the flag.
	if got := serve(direct, f.as(f.Sam, "GET", "/api/ping", nil)).Code; got != 200 {
		t.Errorf("normal session: %d, want 200", got)
	}
	if got := serve(direct, f.as(f.Sam, "GET", "/api/recover-ok", nil)).Code; got != 200 {
		t.Errorf("normal session on recovery route: %d, want 200", got)
	}
}

func TestShellAndFallback(t *testing.T) {
	f := newSweepFixture(t)
	h := newSweepServer(f, testRoutes())
	for path, want := range map[string]string{"/": "shell", "/css/app.css": "body{}", "/js/main.js": "//js", "/setup/abc": "shell", "/l/abc": "shell", "/documents/4": "shell"} {
		rec := serve(h, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %q, want body with %q", path, rec.Code, rec.Body, want)
		}
	}
	if got := serve(h, httptest.NewRequest("GET", "/js/gone.js", nil)).Code; got != 404 {
		t.Errorf("missing asset: %d, want 404", got)
	}
	for _, path := range []string{"/api/nope", "/api/documents/9/nope", "/api"} {
		rec := serve(h, httptest.NewRequest("GET", path, nil))
		if rec.Code != 404 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
			t.Errorf("%s: %d %s, want JSON 404", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if got := serve(h, httptest.NewRequest("GET", "/healthz", nil)).Body.String(); got != "ok\n" {
		t.Errorf("healthz = %q", got)
	}
}

func TestClientIP(t *testing.T) {
	tp := settings.TrustedProxies{CIDRs: []string{"10.0.0.0/8"}, Header: "X-Forwarded-For"}
	for _, c := range []struct {
		name, remote, xff string
		tp                settings.TrustedProxies
		want              string
	}{
		{"off uses remote", "203.0.113.5:1234", "198.51.100.1", settings.TrustedProxies{}, "203.0.113.5"},
		{"untrusted peer cannot set it", "203.0.113.5:1234", "198.51.100.1", tp, "203.0.113.5"},
		{"trusted peer", "10.1.2.3:1234", "198.51.100.1", tp, "198.51.100.1"},
		{"rightmost untrusted", "10.1.2.3:1234", "198.51.100.9, 198.51.100.1, 10.4.4.4", tp, "198.51.100.1"},
		{"garbage falls back", "10.1.2.3:1234", "not-an-ip", tp, "10.1.2.3"},
		{"no header", "10.1.2.3:1234", "", tp, "10.1.2.3"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := resolveIP(r, c.tp); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSweepFlagsRouteWithoutRow(t *testing.T) {
	routes := testRoutes().Routes()
	table := []sweepCase{{Route: "GET /api/ping"}, {Route: "GET /api/gone"}}
	missing, stale := uncovered(routes, table)
	if !strings.Contains(strings.Join(missing, ","), "GET /api/admin") {
		t.Errorf("missing = %v, want to include GET /api/admin", missing)
	}
	if len(stale) != 1 || stale[0] != "GET /api/gone" {
		t.Errorf("stale = %v", stale)
	}
	if m, s := uncovered(routes[:1], table[:1]); len(m)+len(s) != 0 {
		t.Errorf("full coverage reported %v %v", m, s)
	}
}

func TestSweepCatchesALeak(t *testing.T) {
	f := newSweepFixture(t)
	reg := Routes(Areas{Document: func(r *Registry) {
		r.Handle("GET", "/api/leaky", 0, func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, map[string]string{"title": alexTitle}) })
		r.Handle("GET", "/api/tight", 0, func(w http.ResponseWriter, _ *http.Request) { Fail(w, store.ErrNotFound) })
	}})
	call := func(path string) func(*sweepFixture) *http.Request {
		return func(f *sweepFixture) *http.Request { return f.as(f.Sam, "GET", path, nil) }
	}
	h := newSweepServer(f, reg)
	if bad := runSweep(f, h, []sweepCase{{Route: "GET /api/tight", Call: call("/api/tight")}}); len(bad) != 0 {
		t.Errorf("tight route flagged: %v", bad)
	}
	bad := runSweep(f, h, []sweepCase{{Route: "GET /api/leaky", Call: call("/api/leaky")}})
	if len(bad) != 2 {
		t.Errorf("leaky route: want a status and a leak finding, got %v", bad)
	}
}
