package oauth

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

func TestARefusedConsentRequestGetsAPageThatEchoesNothing(t *testing.T) {
	t.Parallel()
	const planted = "planted-value"
	for name, tc := range map[string]struct {
		method string
		status int
		spoil  func(*env, url.Values)
	}{
		"broken link":   {"GET", 400, func(_ *env, f url.Values) { f.Set("client_id", planted) }},
		"broken form":   {"POST", 400, func(_ *env, f url.Values) { f.Set("redirect_uri", "https://"+planted+".example.com/") }},
		"signed out":    {"POST", 401, func(e *env, _ url.Values) { e.signed = false }},
		"expired":       {"POST", 403, func(e *env, _ url.Values) { e.now = e.now.Add(csrfTTL + time.Minute) }},
		"tampered form": {"POST", 403, func(_ *env, f url.Values) { f.Set("state", planted) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			client, _ := e.register(callback)
			f := e.sign(authzForm(client, challenge(verifier)))
			tc.spoil(e, f)
			path := "/oauth/authorize"
			if tc.method == "GET" {
				path += "?" + f.Encode()
			}
			w := e.do(tc.method, path, f, map[string]string{"Origin": base})
			body := w.Body.String()
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, body)
			}
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") ||
				!strings.Contains(body, "Go back to Claude and connect again") || !strings.Contains(body, "/css/consent.css") {
				t.Errorf("not the styled page: %s", body)
			}
			if strings.Contains(body, planted) || strings.Contains(body, client) {
				t.Errorf("page echoes the request: %s", body)
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store, no-transform" {
				t.Errorf("cache = %q", got)
			}
			if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || w.Header().Get("Location") != "" {
				t.Errorf("headers = %v", w.Header())
			}
		})
	}
}

func TestTheConsentPageRunsNoScript(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	client, _ := e.register(callback)
	w := e.do("GET", "/oauth/authorize?"+authzForm(client, challenge(verifier)).Encode(), nil, nil)
	const want = "default-src 'none'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'"
	if got := w.Header().Get("Content-Security-Policy"); got != want {
		t.Errorf("CSP = %q", got)
	}
	if strings.Contains(w.Body.String(), "<script") {
		t.Errorf("the page has a script: %s", w.Body)
	}
}

func TestTheConsentPageTakesItsThemeFromTheCookie(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	client, _ := e.register(callback)
	path := "/oauth/authorize?" + authzForm(client, challenge(verifier)).Encode()
	for cookie, want := range map[string]string{
		"": "dark", "theme=light": "light", "theme=system": "system", "theme=dark": "dark", `theme="><p`: "dark",
	} {
		for _, p := range []string{path, "/oauth/authorize?client_id=unknown"} {
			w := e.do("GET", p, nil, map[string]string{"Cookie": cookie})
			if !strings.Contains(w.Body.String(), `data-theme="`+want+`"`) {
				t.Errorf("cookie %q on %s: want %s: %.120s", cookie, p, want, w.Body)
			}
		}
	}
}

// The page cannot run a script, so its stylesheet repeats the app's light theme
// for a device set to light.
func TestTheSystemThemeOnTheConsentPageIsTheAppsLightOne(t *testing.T) {
	t.Parallel()
	declarations := func(file, opening string) string {
		b, err := os.ReadFile("../../web/static/css/" + file)
		if err != nil {
			t.Fatal(err)
		}
		_, rest, found := strings.Cut(string(b), opening)
		block, _, _ := strings.Cut(rest, "}")
		if !found {
			t.Fatalf("%s has no %q", file, opening)
		}
		var lines []string
		for _, l := range strings.Split(block, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
		return strings.Join(lines, "\n")
	}
	app := declarations("tokens.css", ":root[data-theme='light'] {")
	consent := declarations("consent.css", "@media (prefers-color-scheme: light) {\n  :root[data-theme='system'] {")
	if app != consent {
		t.Errorf("consent.css differs from the light theme in tokens.css:\n%s", consent)
	}
}

func TestRevokingOnePersonsConnectionLeavesTheOthers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	client, _ := e.register(callback)
	alex := e.user
	sam, err := e.s.Auth.CreateUser(ctx, "sam@example.com", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	connect := func(user int64) (tokens, string) {
		e.user = user
		tk, status := e.exchange(client, e.code(client, challenge(verifier)), verifier)
		if status != 200 {
			t.Fatalf("exchange = %d", status)
		}
		return tk, e.code(client, challenge(verifier)) // one code left unused
	}
	alexTk, alexCode := connect(alex)
	samTk, samCode := connect(sam)

	clients, err := e.s.Clients(ctx)
	if err != nil || len(clients) != 2 {
		t.Fatalf("clients = %v %v", clients, err)
	}
	row := clients[0].ID
	if err := e.s.RevokeUserClient(ctx, row, alex); err != nil {
		t.Fatal(err)
	}

	if _, err := e.s.Verify(ctx, alexTk.Access); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("alex's access token = %v", err)
	}
	if _, status := e.refresh(client, alexTk.Refresh); status != 400 {
		t.Errorf("alex's refresh = %d", status)
	}
	if _, status := e.exchange(client, alexCode, verifier); status != 400 {
		t.Errorf("alex's unused code = %d", status)
	}
	if _, err := e.s.Verify(ctx, samTk.Access); err != nil {
		t.Errorf("sam's access token = %v", err)
	}
	if _, status := e.refresh(client, samTk.Refresh); status != 200 {
		t.Errorf("sam's refresh = %d", status)
	}
	if _, status := e.exchange(client, samCode, verifier); status != 200 {
		t.Errorf("sam's unused code = %d", status)
	}
	if err := e.s.RevokeUserClient(ctx, row, alex); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("a second revoke = %v, want not found", err)
	}

	// The registration stays, so the last person to leave can connect again.
	if err := e.s.RevokeUserClient(ctx, row, sam); err != nil {
		t.Fatal(err)
	}
	connect(alex)
}

func TestTheConsentPageSaysWhatClaudeCanDoForThisPerson(t *testing.T) {
	t.Parallel()
	const (
		read   = "Find and read your documents"
		upload = "Upload new documents"
		edit   = "Edit and tag your documents"
		trash  = "Move documents to the Trash"
		back   = "Put documents back from the Trash"
		lists  = "Add, change, fill in, merge and delete attributes and what is in them"
	)
	for name, tc := range map[string]struct {
		perms     authz.Perm
		can       []string
		cannot    string
		notCannot string
	}{
		"viewer": {authz.View, []string{read}, "Add, change or delete anything", "for good"},
		"editor": {authz.View | authz.Edit | authz.Trash, []string{read, edit, trash}, "Delete documents for good", "anything"},
		"admin": {authz.View | authz.Upload | authz.Edit | authz.Trash | authz.Restore | authz.EmptyTrash | authz.ManageSettings,
			[]string{read, upload, edit, trash, back, lists}, "Delete documents for good", "anything"},
		"no access": {0, []string{"Nothing until your account is given access"}, "Add, change or delete anything", "for good"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			if _, err := e.s.DB.W.Exec(`UPDATE groups SET perms = ?`, int64(tc.perms)); err != nil {
				t.Fatal(err)
			}
			client, _ := e.register(callback)
			body := e.do("GET", "/oauth/authorize?"+authzForm(client, challenge(verifier)).Encode(), nil, nil).Body.String()
			can, cannot, ok := strings.Cut(body, "<h2>It cannot</h2>")
			if !ok {
				t.Fatalf("no list of what it cannot do: %s", body)
			}
			for _, line := range []string{read, upload, edit, trash, back, lists} {
				if want := slices.Contains(tc.can, line); strings.Contains(can, line) != want {
					t.Errorf("%q listed = %v, want %v", line, !want, want)
				}
			}
			for _, line := range append(tc.can, `class="bg dim"`, `class="brand"`, "Don’t allow") {
				if !strings.Contains(can, line) && !strings.Contains(body, line) {
					t.Errorf("page lacks %q", line)
				}
			}
			// Its picture is a data: address, which the page's policy refuses.
			if strings.Contains(body, `class="grain"`) {
				t.Error("the page draws the grain")
			}
			if !strings.Contains(cannot, tc.cannot) || strings.Contains(cannot, tc.notCannot) {
				t.Errorf("cannot = %s", cannot)
			}
			// Who may change attributes is not told that no setting can be changed.
			settings := "Change settings, users or sign-in"
			if slices.Contains(tc.can, lists) {
				settings = "Change other settings, users or sign-in"
			}
			if !strings.Contains(cannot, settings) {
				t.Errorf("cannot lacks %q: %s", settings, cannot)
			}
		})
	}
}

// signIn gives the test a real session, and returns it as the cookie would be read.
func (e *env) signIn() (plain string) {
	e.t.Helper()
	plain, err := e.s.Auth.CreateSession(context.Background(), e.user, auth.KindNormal, "", "", false)
	if err != nil {
		e.t.Fatal(err)
	}
	e.s.Session = func(*http.Request) (int64, int64, bool) {
		x, err := e.s.Auth.LookupSession(context.Background(), plain)
		return x.UserID, x.ID, err == nil
	}
	return plain
}

func TestTheConsentPageSaysWhoseAccountIsBeingConnected(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := e.s.DB.W.Exec(`UPDATE users SET name = 'Sam <i>'`); err != nil {
		t.Fatal(err)
	}
	client, _ := e.register(callback)
	body := e.do("GET", "/oauth/authorize?"+authzForm(client, challenge(verifier)).Encode(), nil, nil).Body.String()
	if want := "Signed in as Sam &lt;i&gt; (alex@example.com)"; !strings.Contains(body, want) {
		t.Errorf("page lacks %q: %s", want, body)
	}
}

func TestAnotherAccountIsSignedInToAndComesBackToTheSameRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	plain := e.signIn()
	client, _ := e.register(callback)
	ch := challenge(verifier)
	f := e.sign(authzForm(client, ch))
	f.Set("decision", "switch")

	forged := maps.Clone(f)
	forged.Set("csrf", "1.00")
	if w := e.do("POST", "/oauth/authorize", forged, map[string]string{"Origin": base}); w.Code != http.StatusForbidden {
		t.Fatalf("forged = %d", w.Code)
	}
	if _, err := e.s.Auth.LookupSession(context.Background(), plain); err != nil {
		t.Fatalf("a forged post signed the person out: %v", err)
	}

	w := e.do("POST", "/oauth/authorize", f, map[string]string{"Origin": base})
	if _, err := e.s.Auth.LookupSession(context.Background(), plain); !errors.Is(err, auth.ErrNoSession) {
		t.Errorf("session = %v, want it ended", err)
	}
	if got := w.Header().Get("Clear-Site-Data"); got != "" {
		t.Errorf("the answer waits for the cache: Clear-Site-Data = %q", got)
	}
	to, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || err != nil || to.Host != "" || to.Path != "/" {
		t.Fatalf("sent to %d %q, want sign-in on this site", w.Code, w.Header().Get("Location"))
	}
	next, err := url.Parse(to.Query().Get("next"))
	if err != nil || next.Host != "" || next.Path != "/oauth/authorize" {
		t.Fatalf("next = %q", to.Query().Get("next"))
	}
	e.signIn()
	page := e.do("GET", next.RequestURI(), nil, nil).Body.String()
	for _, want := range []string{`value="` + client + `"`, `value="` + ch + `"`, `name="state" value="xyz"`, `value="` + callback + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the request came back without %s", want)
		}
	}
	var codes int
	if err := e.s.DB.R.QueryRow(`SELECT count(*) FROM oauth_codes`).Scan(&codes); err != nil || codes != 0 {
		t.Errorf("codes = %d %v, want none", codes, err)
	}
}

func TestAskingForAnotherAccountOnceSignedOutStillLeadsToSignIn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	client, _ := e.register(callback)
	f := e.sign(authzForm(client, challenge(verifier)))
	f.Set("decision", "switch")
	e.signed = false
	w := e.do("POST", "/oauth/authorize", f, map[string]string{"Origin": base})
	to, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || err != nil || to.Host != "" || to.Path != "/" {
		t.Fatalf("answered %d %q, want sign-in on this site: %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	next, err := url.Parse(to.Query().Get("next"))
	if err != nil || next.Path != "/oauth/authorize" || next.Query().Get("client_id") != client || next.Query().Get("state") != "xyz" {
		t.Errorf("next = %q, want the same request", to.Query().Get("next"))
	}
	f.Set("redirect_uri", "https://elsewhere.example.com/")
	if w := e.do("POST", "/oauth/authorize", f, map[string]string{"Origin": base}); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("a spoilt request = %d %q, want it refused", w.Code, w.Header().Get("Location"))
	}
}
