package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

const (
	base     = "https://archive.example.com"
	callback = "https://claude.ai/api/mcp/auth_callback"
	verifier = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ-_0123456789"
)

type env struct {
	t      *testing.T
	s      *Server
	now    time.Time
	user   int64
	signed bool
}

func newEnv(t *testing.T) *env {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	e := &env{t: t, now: time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC), signed: true}
	a := &auth.Service{DB: d, Now: func() time.Time { return e.now }}
	ctx := context.Background()
	if e.user, err = a.CreateUser(ctx, "alex@example.com", "Alex"); err != nil {
		t.Fatal(err)
	}
	gid, err := a.CreateGroup(ctx, auth.Group{Name: "G", Perms: authz.View | authz.Edit, AllCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.W.Exec(`INSERT INTO group_members (group_id, user_id) VALUES (?, ?)`, gid, e.user); err != nil {
		t.Fatal(err)
	}
	st := settings.New(d)
	if err := st.Put(ctx, settings.KeyPublicURL, base); err != nil {
		t.Fatal(err)
	}
	e.s = &Server{DB: d, Auth: a, Settings: st, Now: func() time.Time { return e.now },
		Session: func(*http.Request) (int64, int64, bool) { return e.user, 0, e.signed }}
	return e
}

func (e *env) do(method, path string, form url.Values, hdr map[string]string) *httptest.ResponseRecorder {
	var body *strings.Reader
	if method == "POST" && strings.HasPrefix(path, "/oauth/register") {
		body = strings.NewReader(form.Get("json"))
	} else {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, path, body)
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.s.Handler().ServeHTTP(w, r)
	return w
}

func (e *env) register(uri string) (string, int) {
	b, _ := json.Marshal(map[string]any{"client_name": "Claude", "redirect_uris": []string{uri}})
	w := e.do("POST", "/oauth/register", url.Values{"json": {string(b)}}, nil)
	var out struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out.ClientID, w.Code
}

// sign adds the consent token the page would have carried for f's request.
func (e *env) sign(f url.Values) url.Values {
	f = maps.Clone(f)
	req := request{ClientID: f.Get("client_id"), RedirectURI: f.Get("redirect_uri"), State: f.Get("state"),
		Challenge: f.Get("code_challenge"), Resource: f.Get("resource")}
	if req.Resource != "" {
		req.Resource = canonicalResource(req.Resource)
	}
	f.Set("csrf", e.s.csrfToken(e.user, req))
	return f
}

func challenge(v string) string {
	h := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func authzForm(client, ch string) url.Values {
	return url.Values{"client_id": {client}, "redirect_uri": {callback}, "response_type": {"code"},
		"code_challenge": {ch}, "code_challenge_method": {"S256"}, "state": {"xyz"}, "decision": {"allow"}}
}

// code runs authorize and returns the code in the redirect.
func (e *env) code(client, ch string) string {
	e.t.Helper()
	w := e.do("POST", "/oauth/authorize", e.sign(authzForm(client, ch)), map[string]string{"Origin": base})
	if w.Code != http.StatusFound {
		e.t.Fatalf("authorize = %d %s", w.Code, w.Body)
	}
	u, _ := url.Parse(w.Header().Get("Location"))
	if u.Query().Get("state") != "xyz" || u.Query().Get("code") == "" {
		e.t.Fatalf("redirect = %s", u)
	}
	return u.Query().Get("code")
}

type tokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Expires int    `json:"expires_in"`
}

func (e *env) exchange(client, code, ver string) (tokens, int) {
	w := e.do("POST", "/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {client},
		"code": {code}, "redirect_uri": {callback}, "code_verifier": {ver}}, nil)
	var tk tokens
	_ = json.Unmarshal(w.Body.Bytes(), &tk)
	return tk, w.Code
}

func (e *env) refresh(client, rt string) (tokens, int) {
	w := e.do("POST", "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {rt}}, nil)
	var tk tokens
	_ = json.Unmarshal(w.Body.Bytes(), &tk)
	return tk, w.Code
}

func (e *env) connect() (string, tokens) {
	e.t.Helper()
	client, code := e.register(callback)
	if code != 201 {
		e.t.Fatalf("register = %d", code)
	}
	tk, status := e.exchange(client, e.code(client, challenge(verifier)), verifier)
	if status != 200 {
		e.t.Fatalf("token = %d", status)
	}
	return client, tk
}

func TestRegistrationRefusesRedirectOutsideTheList(t *testing.T) {
	e := newEnv(t)
	if _, c := e.register("https://evil.example.net/cb"); c != 400 {
		t.Fatalf("foreign redirect registered: %d", c)
	}
	if _, c := e.register(callback); c != 201 {
		t.Fatalf("claude callback refused: %d", c)
	}
	if err := e.s.Settings.Put(context.Background(), KeyRedirectURIs, []string{"https://other.example.org/cb"}); err != nil {
		t.Fatal(err)
	}
	if _, c := e.register(callback); c != 400 {
		t.Fatalf("setting did not replace the default: %d", c)
	}
}

func TestAuthorizeRequiresS256AndAListedRedirect(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	hdr := map[string]string{"Origin": base}
	for name, mod := range map[string]func(url.Values){
		"plain method":    func(v url.Values) { v.Set("code_challenge_method", "plain") },
		"no challenge":    func(v url.Values) { v.Del("code_challenge") },
		"other redirect":  func(v url.Values) { v.Set("redirect_uri", "https://evil.example.net/cb") },
		"other resource":  func(v url.Values) { v.Set("resource", "https://elsewhere.example.net/mcp") },
		"token response":  func(v url.Values) { v.Set("response_type", "token") },
		"unknown client":  func(v url.Values) { v.Set("client_id", "nope") },
		"short challenge": func(v url.Values) { v.Set("code_challenge", "abc") },
	} {
		f := authzForm(client, challenge(verifier))
		mod(f)
		if w := e.do("POST", "/oauth/authorize", e.sign(f), hdr); w.Code != 400 {
			t.Errorf("%s: status %d, want 400 and no redirect", name, w.Code)
		}
	}
}

// tampered changes the last digit of the consent token.
func tampered(f url.Values) url.Values {
	tok := f.Get("csrf")
	last := "0"
	if strings.HasSuffix(tok, last) {
		last = "1"
	}
	f.Set("csrf", tok[:len(tok)-1]+last)
	return f
}

func TestAuthorizeNeedsSessionAndConsentToken(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	f := authzForm(client, challenge(verifier))
	// The site sends no referrer, so a real browser post carries Origin: null.
	for name, tc := range map[string]struct {
		form url.Values
		hdr  map[string]string
		want int
	}{
		"null origin with its token":    {e.sign(f), map[string]string{"Origin": "null"}, 302},
		"no origin with its token":      {e.sign(f), nil, 302},
		"null origin without a token":   {f, map[string]string{"Origin": "null"}, 403},
		"null origin, wrong token":      {tampered(e.sign(f)), map[string]string{"Origin": "null"}, 403},
		"token of another request":      {func() url.Values { g := e.sign(f); g.Set("state", "other"); return g }(), map[string]string{"Origin": "null"}, 403},
		"foreign origin, valid token":   {e.sign(f), map[string]string{"Origin": "https://evil.example.net"}, 403},
		"cross-site fetch, valid token": {e.sign(f), map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
	} {
		if w := e.do("POST", "/oauth/authorize", tc.form, tc.hdr); w.Code != tc.want {
			t.Errorf("%s: status %d, want %d", name, w.Code, tc.want)
		}
	}
	e.signed = false
	if w := e.do("POST", "/oauth/authorize", e.sign(f), map[string]string{"Origin": base}); w.Code != 401 {
		t.Fatalf("signed-out post = %d", w.Code)
	}
	w := e.do("GET", "/oauth/authorize?"+f.Encode(), nil, nil)
	if w.Code != 302 || !strings.Contains(w.Header().Get("Location"), "next=") {
		t.Fatalf("signed-out get = %d %s", w.Code, w.Header().Get("Location"))
	}
	e.signed = true
}

func TestConsentPageCarriesAUsableTokenAndAStylesheetThePolicyAllows(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	f := authzForm(client, challenge(verifier))
	w := e.do("GET", "/oauth/authorize?"+f.Encode(), nil, nil)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `value="allow"`) || !strings.Contains(body, "Delete documents for good") {
		t.Fatalf("consent page = %d", w.Code)
	}
	if strings.Contains(body, "<style") || strings.Contains(body, " style=") ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "style-src 'self'") {
		t.Fatalf("page styles itself inline or the policy blocks the sheet: %s", w.Header().Get("Content-Security-Policy"))
	}
	m := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no csrf field")
	}
	f.Set("csrf", m[1])
	if w := e.do("POST", "/oauth/authorize", f, map[string]string{"Origin": "null"}); w.Code != http.StatusFound {
		t.Fatalf("post with the page's own token = %d", w.Code)
	}
}

func TestDenyRedirectsWithAccessDenied(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	f := authzForm(client, challenge(verifier))
	f.Set("decision", "deny")
	w := e.do("POST", "/oauth/authorize", e.sign(f), map[string]string{"Origin": base})
	if !strings.Contains(w.Header().Get("Location"), "error=access_denied") || strings.Contains(w.Header().Get("Location"), "code=") {
		t.Fatalf("location = %s", w.Header().Get("Location"))
	}
}

func TestPKCEIsVerifiedAndCodeIsSingleUse(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	code := e.code(client, challenge(verifier))
	if _, st := e.exchange(client, code, verifier[:50]+"x"+verifier[51:]); st != 400 {
		t.Fatalf("wrong verifier accepted: %d", st)
	}
	// The failed try burned the code, so even the right verifier now fails.
	if _, st := e.exchange(client, code, verifier); st != 400 {
		t.Fatalf("burned code accepted: %d", st)
	}
	code = e.code(client, challenge(verifier))
	tk, st := e.exchange(client, code, verifier)
	if st != 200 || tk.Access == "" || tk.Refresh == "" || tk.Expires != 3600 {
		t.Fatalf("exchange = %d %+v", st, tk)
	}
	if _, st := e.exchange(client, code, verifier); st != 400 {
		t.Fatalf("code used twice: %d", st)
	}
}

func TestCodeIsBoundToClientAndExpires(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	other, _ := e.register(callback)
	if _, st := e.exchange(other, e.code(client, challenge(verifier)), verifier); st != 400 {
		t.Fatalf("code used by another client: %d", st)
	}
	code := e.code(client, challenge(verifier))
	e.now = e.now.Add(codeTTL + time.Second)
	if _, st := e.exchange(client, code, verifier); st != 400 {
		t.Fatalf("expired code accepted: %d", st)
	}
}

func TestVerifyActsAsUserViaClaudeAndExpires(t *testing.T) {
	e := newEnv(t)
	_, tk := e.connect()
	ctx := context.Background()
	p, err := e.s.Verify(ctx, tk.Access)
	if err != nil || p.UserID != e.user || !p.ViaClaude || !p.Has(authz.View|authz.Edit) || p.Has(authz.EmptyTrash) {
		t.Fatalf("principal = %+v, %v", p, err)
	}
	if _, err := e.s.Verify(ctx, tk.Refresh); err == nil {
		t.Fatal("refresh token accepted as bearer")
	}
	if _, err := e.s.Verify(ctx, "garbage"); err != ErrInvalidToken {
		t.Fatalf("garbage = %v", err)
	}
	e.now = e.now.Add(time.Hour + time.Second)
	if _, err := e.s.Verify(ctx, tk.Access); err != ErrInvalidToken {
		t.Fatalf("expired access = %v", err)
	}
}

func TestTokensAreStoredHashed(t *testing.T) {
	e := newEnv(t)
	_, tk := e.connect()
	var n int
	if err := e.s.DB.R.QueryRow(`SELECT COUNT(*) FROM oauth_tokens WHERE CAST(token_hash AS TEXT) IN (?, ?)`, tk.Access, tk.Refresh).Scan(&n); err != nil || n != 0 {
		t.Fatalf("plain token stored: %d %v", n, err)
	}
}

func TestRefreshRotatesAndReuseRevokesTheFamily(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	ctx := context.Background()
	tk2, st := e.refresh(client, tk.Refresh)
	if st != 200 || tk2.Refresh == tk.Refresh || tk2.Access == tk.Access {
		t.Fatalf("rotation = %d %+v", st, tk2)
	}
	if _, err := e.s.Verify(ctx, tk2.Access); err != nil {
		t.Fatalf("new access refused: %v", err)
	}
	// Replaying the old refresh token after the grace ends the family, new tokens included.
	e.now = e.now.Add(time.Minute)
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Fatalf("reused refresh = %d", st)
	}
	if _, err := e.s.Verify(ctx, tk2.Access); err != ErrInvalidToken {
		t.Fatalf("family access survived reuse: %v", err)
	}
	if _, st := e.refresh(client, tk2.Refresh); st != 400 {
		t.Fatalf("family refresh survived reuse: %d", st)
	}
}

func TestRefreshExpiresWhenUnusedAndIsBoundToClient(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	other, _ := e.register(callback)
	if _, st := e.refresh(other, tk.Refresh); st != 400 {
		t.Fatalf("refresh by another client = %d", st)
	}
	tk2, st := e.refresh(client, tk.Refresh)
	if st != 200 {
		t.Fatal(st)
	}
	e.now = e.now.Add(89 * 24 * time.Hour)
	tk3, st := e.refresh(client, tk2.Refresh)
	if st != 200 {
		t.Fatalf("refresh within the window = %d", st)
	}
	e.now = e.now.Add(90*24*time.Hour + time.Second)
	if _, st := e.refresh(client, tk3.Refresh); st != 400 {
		t.Fatalf("idle refresh accepted: %d", st)
	}
}

func TestRevokedClientLosesEveryToken(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	cs, err := e.s.Clients(context.Background())
	if err != nil || len(cs) != 1 || cs[0].UserID != e.user {
		t.Fatalf("clients = %+v, %v", cs, err)
	}
	if err := e.s.RevokeClient(context.Background(), cs[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Verify(context.Background(), tk.Access); err != ErrInvalidToken {
		t.Fatalf("access after revoke: %v", err)
	}
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Fatalf("refresh after revoke = %d", st)
	}
	if err := e.s.RevokeClient(context.Background(), cs[0].ID); err == nil {
		t.Fatal("second revoke succeeded")
	}
}

func TestDisabledUserTokenStopsWorking(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	if _, err := e.s.DB.W.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.user); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Verify(context.Background(), tk.Access); err != ErrInvalidToken {
		t.Fatalf("verify = %v", err)
	}
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Fatalf("refresh = %d", st)
	}
}

func TestMetadata(t *testing.T) {
	e := newEnv(t)
	var m map[string]any
	w := e.do("GET", "/.well-known/oauth-authorization-server", nil, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || m["issuer"] != base ||
		m["token_endpoint"] != base+"/oauth/token" || m["code_challenge_methods_supported"].([]any)[0] != "S256" {
		t.Fatalf("metadata = %s", w.Body)
	}
	w = e.do("GET", "/.well-known/oauth-protected-resource", nil, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || m["resource"] != base+"/mcp" {
		t.Fatalf("resource = %s", w.Body)
	}
}

func (e *env) allowLoopback(on bool) {
	e.t.Helper()
	si, _ := e.s.Settings.SignIn(context.Background())
	si.AllowLoopbackRedirects = on
	if err := e.s.Settings.Put(context.Background(), settings.KeySignIn, si); err != nil {
		e.t.Fatal(err)
	}
}

func TestLoopbackRedirectsAreRefusedUntilAnAdminAllowsThem(t *testing.T) {
	e := newEnv(t)
	if _, st := e.register("http://localhost:51234/callback"); st != 400 {
		t.Fatalf("loopback registered while off: %d", st)
	}
	e.allowLoopback(true)
	client, st := e.register("http://localhost:51234/callback")
	if st != 201 {
		t.Fatalf("loopback refused while on: %d", st)
	}
	e.allowLoopback(false)
	f := authzForm(client, challenge(verifier))
	f.Set("redirect_uri", "http://localhost:51234/callback")
	if w := e.do("POST", "/oauth/authorize", e.sign(f), map[string]string{"Origin": base}); w.Code != 400 {
		t.Fatalf("registered loopback client authorized after the setting went off: %d", w.Code)
	}
}

func TestLoopbackRedirectsAcceptAnyPortAndNothingElse(t *testing.T) {
	e := newEnv(t)
	e.allowLoopback(true)
	for _, u := range []string{"http://localhost:51234/callback", "http://127.0.0.1:8123/callback"} {
		client, st := e.register(u)
		if st != 201 {
			t.Fatalf("%s refused at registration: %d", u, st)
		}
		// Claude Code picks a fresh port on every run.
		moved := strings.Replace(u, u[strings.LastIndex(u, ":")+1:strings.LastIndex(u, "/")], "40001", 1)
		f := authzForm(client, challenge(verifier))
		f.Set("redirect_uri", moved)
		w := e.do("POST", "/oauth/authorize", e.sign(f), map[string]string{"Origin": base})
		if w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), moved) {
			t.Errorf("%s: authorize = %d %s", moved, w.Code, w.Header().Get("Location"))
		}
	}
	for _, u := range []string{
		"http://localhost.evil.com/callback", "https://localhost/callback", "http://localhost:80/callback/x",
		"http://localhost:99999/callback", "http://evil.com:80/callback", "http://user@localhost:80/callback",
		"http://localhost:80/callback?x=1", "http://localhost:80/other", "http://localhost@evil.com/callback",
	} {
		if _, st := e.register(u); st != 400 {
			t.Errorf("%s registered: %d", u, st)
		}
	}
	// A loopback port never lets an https client in, nor a different host.
	client, _ := e.register("http://localhost:5000/callback")
	f := authzForm(client, challenge(verifier))
	f.Set("redirect_uri", "http://127.0.0.1:5000/callback")
	if w := e.do("POST", "/oauth/authorize", e.sign(f), map[string]string{"Origin": base}); w.Code != 400 {
		t.Errorf("other loopback host accepted: %d", w.Code)
	}
}

func TestResourceIsComparedInCanonicalForm(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	for _, r := range []string{base + "/mcp/", strings.Replace(base, "https://", "HTTPS://", 1) + "/mcp", base + "/"} {
		f := authzForm(client, challenge(verifier))
		f.Set("resource", r)
		if w := e.do("POST", "/oauth/authorize", e.sign(f), map[string]string{"Origin": base}); w.Code != http.StatusFound {
			t.Errorf("resource %q refused: %d", r, w.Code)
		}
	}
	f := authzForm(client, challenge(verifier))
	f.Set("resource", base+"/other")
	if w := e.do("POST", "/oauth/authorize", e.sign(f), map[string]string{"Origin": base}); w.Code != 400 {
		t.Errorf("foreign resource accepted: %d", w.Code)
	}
}

func TestReplayedCodeRevokesTheTokensItMade(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	code := e.code(client, challenge(verifier))
	tk, st := e.exchange(client, code, verifier)
	if st != 200 {
		t.Fatalf("exchange = %d", st)
	}
	if _, st := e.exchange(client, code, verifier); st != 400 {
		t.Fatalf("replay accepted: %d", st)
	}
	if _, err := e.s.Verify(context.Background(), tk.Access); err != ErrInvalidToken {
		t.Errorf("access token survived the replay: %v", err)
	}
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Errorf("refresh token survived the replay: %d", st)
	}
	// Markers go once the code could no longer be used anyway.
	e.now = e.now.Add(2 * codeTTL)
	other := e.code(client, challenge(verifier))
	_, _ = e.exchange(client, other, verifier)
	var n int
	_ = e.s.DB.R.QueryRow(`SELECT COUNT(*) FROM oauth_codes WHERE expires_at <= ?`, e.now.Unix()).Scan(&n)
	if n != 0 {
		t.Errorf("%d expired code rows left", n)
	}
}

func TestChallengePointsAtTheResourceMetadata(t *testing.T) {
	e := newEnv(t)
	want := `Bearer resource_metadata="` + base + `/.well-known/oauth-protected-resource"`
	if got := e.s.Challenge(context.Background()); got != want {
		t.Errorf("Challenge = %q", got)
	}
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.s.DB.R.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestRefreshPrunesTokensOldEnoughAndPruneRemovesTheRest(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	tk, _ = e.refresh(client, tk.Refresh)
	if n := e.count(`SELECT COUNT(*) FROM oauth_tokens`); n != 4 {
		t.Fatalf("tokens = %d, want 4", n)
	}
	e.now = e.now.Add(limits.OAuthRefreshIdle + 2*24*time.Hour)
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Fatalf("idle refresh = %d", st)
	}
	if err := e.s.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT COUNT(*) FROM oauth_tokens`); n != 0 {
		t.Errorf("%d tokens left after prune", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM oauth_clients`); n != 0 {
		t.Errorf("%d tokenless clients left after prune", n)
	}
}

func TestIssuePrunesTokensRevokedForADay(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	tk, _ = e.refresh(client, tk.Refresh) // retires the first pair's refresh token
	e.now = e.now.Add(26 * time.Hour)
	if _, st := e.refresh(client, tk.Refresh); st != 200 {
		t.Fatalf("refresh = %d", st)
	}
	// Retired refresh tokens stay until they expire, so a replay is still caught.
	if n := e.count(`SELECT COUNT(*) FROM oauth_tokens WHERE revoked_at IS NOT NULL`); n != 2 {
		t.Errorf("%d revoked tokens kept, want 2", n)
	}
}

func TestVerifyTouchesLastUsedOnlyWhenStale(t *testing.T) {
	e := newEnv(t)
	_, tk := e.connect()
	ctx := context.Background()
	lastUsed := func() int64 {
		return int64(e.count(`SELECT COALESCE(last_used, 0) FROM oauth_tokens WHERE kind = 'access'`))
	}
	if _, err := e.s.Verify(ctx, tk.Access); err != nil {
		t.Fatal(err)
	}
	first := lastUsed()
	if first != e.now.Unix() {
		t.Fatalf("first use not recorded: %d", first)
	}
	e.now = e.now.Add(touchEvery - time.Second)
	_, _ = e.s.Verify(ctx, tk.Access)
	if lastUsed() != first {
		t.Error("fresh last_used was rewritten")
	}
	e.now = e.now.Add(2 * time.Second)
	_, _ = e.s.Verify(ctx, tk.Access)
	if lastUsed() != e.now.Unix() {
		t.Error("stale last_used was not refreshed")
	}
}

func TestFullRegistrationEvictsOldestClientWithoutTokens(t *testing.T) {
	e := newEnv(t)
	_, tk := e.connect()
	old := e.now.Add(-time.Hour).Unix()
	for i := 0; i < maxClients-1; i++ {
		if _, err := e.s.DB.W.Exec(`INSERT INTO oauth_clients (client_id, name, created_at) VALUES (?, '', ?)`,
			"squat"+strconv.Itoa(i), old+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, st := e.register(callback); st != 201 {
		t.Fatalf("register while full = %d", st)
	}
	if n := e.count(`SELECT COUNT(*) FROM oauth_clients WHERE client_id = 'squat0'`); n != 0 {
		t.Error("oldest tokenless client kept")
	}
	if _, err := e.s.Verify(context.Background(), tk.Access); err != nil {
		t.Errorf("connected client evicted: %v", err)
	}
}

func TestRegistrationIsLimitedPerAddress(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < regPerWindow; i++ {
		if _, st := e.register(callback); st != 201 {
			t.Fatalf("register %d = %d", i, st)
		}
	}
	if _, st := e.register(callback); st != 429 {
		t.Errorf("over the limit = %d", st)
	}
	e.now = e.now.Add(regWindow)
	if _, st := e.register(callback); st != 201 {
		t.Errorf("after the window = %d", st)
	}
}

func TestClientNameIsCutByRunes(t *testing.T) {
	e := newEnv(t)
	name := strings.Repeat("é", 150)
	b, _ := json.Marshal(map[string]any{"client_name": name, "redirect_uris": []string{callback}})
	w := e.do("POST", "/oauth/register", url.Values{"json": {string(b)}}, nil)
	var out struct {
		Name string `json:"client_name"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out.Name != strings.Repeat("é", 100) {
		t.Errorf("name = %d runes, valid=%v", len([]rune(out.Name)), utf8.ValidString(out.Name))
	}
}

func TestConcurrentCodeExchangeIssuesOneTokenPair(t *testing.T) {
	e := newEnv(t)
	client, _ := e.register(callback)
	code := e.code(client, challenge(verifier))
	var wg sync.WaitGroup
	oks := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := e.do("POST", "/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {client},
				"code": {code}, "redirect_uri": {callback}, "code_verifier": {verifier}}, nil)
			oks <- w.Code
		}()
	}
	wg.Wait()
	close(oks)
	won := 0
	for c := range oks {
		if c == 200 {
			won++
		}
	}
	// A replay revokes what the winner got, so none may stay live.
	if won > 1 {
		t.Errorf("%d exchanges succeeded", won)
	}
	if n := e.count(`SELECT COUNT(*) FROM oauth_tokens WHERE revoked_at IS NULL`); won == 1 && n > 2 {
		t.Errorf("%d live tokens", n)
	}
}

func TestReconnectAfterTokensExpiredKeepsTheClient(t *testing.T) {
	e := newEnv(t)
	client, _ := e.connect()
	e.now = e.now.Add(limits.OAuthRefreshIdle + 2*24*time.Hour)
	tk, st := e.exchange(client, e.code(client, challenge(verifier)), verifier)
	if st != 200 || tk.Access == "" {
		t.Fatalf("reconnect = %d %+v", st, tk)
	}
}

func TestReplayOfRotatedRefreshTokenAfterADayStillRevokesTheFamily(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	tk2, st := e.refresh(client, tk.Refresh)
	if st != 200 {
		t.Fatal(st)
	}
	e.now = e.now.Add(25 * time.Hour)
	tk3, st := e.refresh(client, tk2.Refresh) // prunes on the way
	if st != 200 {
		t.Fatal(st)
	}
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Fatalf("late replay = %d", st)
	}
	if _, err := e.s.Verify(context.Background(), tk3.Access); err != ErrInvalidToken {
		t.Fatalf("family access survived the replay: %v", err)
	}
}

func TestPruneKeepsAnOldClientThatIsMidSignIn(t *testing.T) {
	e := newEnv(t)
	client, _ := e.connect()
	e.now = e.now.Add(limits.OAuthRefreshIdle + 2*24*time.Hour)
	code := e.code(client, challenge(verifier))
	if err := e.s.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tk, st := e.exchange(client, code, verifier); st != 200 || tk.Access == "" {
		t.Fatalf("exchange after prune = %d", st)
	}
}

func TestEvictionKeepsAClientThatHoldsACode(t *testing.T) {
	e := newEnv(t)
	client, st := e.register(callback)
	if st != 201 {
		t.Fatal(st)
	}
	e.now = e.now.Add(time.Hour)
	code := e.code(client, challenge(verifier))
	recent := e.now.Add(-30 * time.Minute).Unix()
	for i := 0; i < maxClients-1; i++ {
		if _, err := e.s.DB.W.Exec(`INSERT INTO oauth_clients (client_id, name, created_at) VALUES (?, '', ?)`,
			"squat"+strconv.Itoa(i), recent+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, st := e.register(callback); st != 201 {
		t.Fatalf("register while full = %d", st)
	}
	if tk, st := e.exchange(client, code, verifier); st != 200 || tk.Access == "" {
		t.Fatalf("exchange after eviction = %d", st)
	}
}

func (e *env) fromIP(ip string) int {
	e.t.Helper()
	r := httptest.NewRequest("POST", "/oauth/register", nil)
	r.RemoteAddr = net.JoinHostPort(ip, "1234")
	if e.s.allowRegistration(r) {
		return 200
	}
	return 429
}

func TestRegistrationLimitSharesAnIPv6Prefix(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < regPerWindow; i++ {
		if st := e.fromIP("2001:db8:1:2::" + strconv.Itoa(i+1)); st != 200 {
			t.Fatalf("hit %d refused", i)
		}
	}
	if st := e.fromIP("2001:db8:1:2:ffff::9"); st != 429 {
		t.Errorf("another address of the same /64 = %d", st)
	}
	if st := e.fromIP("2001:db8:1:3::1"); st != 200 {
		t.Errorf("a different /64 = %d", st)
	}
}

func TestRegistrationLimiterMapIsCapped(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < regMaxKeys+50; i++ {
		e.fromIP("10." + strconv.Itoa(i>>16&255) + "." + strconv.Itoa(i>>8&255) + "." + strconv.Itoa(i&255))
	}
	if n := len(e.s.regHits); n > regMaxKeys {
		t.Errorf("limiter holds %d addresses", n)
	}
}

func TestFullRegistrationKeepsRecentClients(t *testing.T) {
	e := newEnv(t)
	recent := e.now.Add(-time.Minute).Unix()
	for i := 0; i < maxClients; i++ {
		if _, err := e.s.DB.W.Exec(`INSERT INTO oauth_clients (client_id, name, created_at) VALUES (?, '', ?)`,
			"new"+strconv.Itoa(i), recent); err != nil {
			t.Fatal(err)
		}
	}
	if _, st := e.register(callback); st != 503 {
		t.Fatalf("register while full of recent clients = %d", st)
	}
	if n := e.count(`SELECT COUNT(*) FROM oauth_clients`); n != maxClients {
		t.Errorf("%d clients left, a recent one was evicted", n)
	}
}

func TestRefreshRetryWithinGraceReturnsAFreshPairAndLaterReuseStillRevokes(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	ctx := context.Background()
	tk2, st := e.refresh(client, tk.Refresh)
	if st != 200 {
		t.Fatalf("rotation = %d", st)
	}
	e.now = e.now.Add(10 * time.Second)
	tk3, st := e.refresh(client, tk.Refresh)
	if st != 200 || tk3.Refresh == "" {
		t.Fatalf("retry within grace = %d", st)
	}
	if _, err := e.s.Verify(ctx, tk3.Access); err != nil {
		t.Fatalf("pair from the retry refused: %v", err)
	}
	// Another client never gets the grace.
	other, _ := e.register(callback)
	if _, st := e.refresh(other, tk.Refresh); st != 400 {
		t.Fatalf("other client in grace = %d", st)
	}
	e.now = e.now.Add(time.Minute)
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Fatalf("reuse after grace = %d", st)
	}
	for _, a := range []string{tk2.Access, tk3.Access} {
		if _, err := e.s.Verify(ctx, a); err != ErrInvalidToken {
			t.Fatalf("family survived a replay after grace: %v", err)
		}
	}
}

func TestReuseInsideGraceOfAnEndedFamilyStaysRefused(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	if _, st := e.refresh(client, tk.Refresh); st != 200 {
		t.Fatal(st)
	}
	e.now = e.now.Add(time.Minute)
	e.refresh(client, tk.Refresh) // replay after grace ends the family
	e.now = e.now.Add(time.Second)
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Fatalf("ended family served inside the grace of its last revoke: %d", st)
	}
}

func TestRevokeAllEndsEveryTokenAndCode(t *testing.T) {
	e := newEnv(t)
	client, tk := e.connect()
	code := e.code(client, challenge(verifier))
	if err := e.s.RevokeAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Verify(context.Background(), tk.Access); err != ErrInvalidToken {
		t.Fatalf("access survived: %v", err)
	}
	if _, st := e.refresh(client, tk.Refresh); st != 400 {
		t.Fatalf("refresh survived: %d", st)
	}
	if _, st := e.exchange(client, code, verifier); st != 400 {
		t.Fatalf("code survived: %d", st)
	}
}

func TestProtectedResourceMetadataAlsoAtThePathSuffixedAddress(t *testing.T) {
	e := newEnv(t)
	a := e.do("GET", "/.well-known/oauth-protected-resource", nil, nil)
	b := e.do("GET", "/.well-known/oauth-protected-resource/mcp", nil, nil)
	if b.Code != 200 || b.Body.String() != a.Body.String() {
		t.Fatalf("suffixed = %d %s", b.Code, b.Body)
	}
}

func TestAConnectionSaysWhenItWasLastUsed(t *testing.T) {
	e := newEnv(t)
	_, tk := e.connect()
	ctx := context.Background()
	if _, err := e.s.Verify(ctx, tk.Access); err != nil {
		t.Fatal(err)
	}
	cs, err := e.s.Clients(ctx)
	if err != nil || len(cs) != 1 || cs[0].LastUsed != e.now.Unix() {
		t.Errorf("after a use: %+v, %v", cs, err)
	}
}
