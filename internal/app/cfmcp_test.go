package app

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

const (
	cfTeam = "acme.cloudflareaccess.com"
	cfWeb  = "web-aud"
	cfMCP  = "mcp-aud"
)

// cfEnv puts the app in Cloudflare mode with a fake Access key source.
type cfEnv struct {
	f   *fixture
	key *rsa.PrivateKey
}

func newCFEnv(t *testing.T) *cfEnv {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kid": "k1", "kty": "RSA", "n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes())}}})
	}))
	t.Cleanup(srv.Close)
	f := newFixture(t)
	f.app.mcpAuth.cf = cfaccess.NewVerifierFrom(func(string) string { return srv.URL })
	err = f.app.Settings.Put(context.Background(), settings.KeySignIn, settings.SignIn{
		Mode: settings.ModeCloudflare, CFTeamDomain: cfTeam, WebAudience: cfWeb, MCPAudience: cfMCP})
	if err != nil {
		t.Fatal(err)
	}
	return &cfEnv{f: f, key: k}
}

func (e *cfEnv) token(t *testing.T, aud, email string) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	h, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1"})
	c, _ := json.Marshal(map[string]any{"iss": "https://" + cfTeam, "aud": []string{aud}, "sub": "s", "email": email,
		"iat": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(time.Hour).Unix()})
	in := b64(h) + "." + b64(c)
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, e.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + b64(sig)
}

func (e *cfEnv) mcp(token string) int {
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Cf-Access-Jwt-Assertion", token)
	rec := httptest.NewRecorder()
	e.f.app.Handler.ServeHTTP(rec, req)
	return rec.Code
}

func TestCloudflareModeAcceptsOnlyAMCPAudienceTokenOfAnEnabledUser(t *testing.T) {
	e := newCFEnv(t)
	ctx := context.Background()
	jo, err := e.f.app.Auth.CreateUser(ctx, "jo@example.com", "Jo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.app.DB.W.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, jo); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		aud, email string
		want       int
	}{
		"mcp audience, known user":     {cfMCP, "alex@example.com", http.StatusOK},
		"web audience":                 {cfWeb, "alex@example.com", http.StatusUnauthorized},
		"unknown email":                {cfMCP, "stranger@example.com", http.StatusUnauthorized},
		"disabled user":                {cfMCP, "jo@example.com", http.StatusUnauthorized},
		"email in another letter case": {cfMCP, "Alex@Example.com", http.StatusOK},
	} {
		if code := e.mcp(e.token(t, tc.aud, tc.email)); code != tc.want {
			t.Errorf("%s: status %d, want %d", name, code, tc.want)
		}
	}
	if n := e.f.securityKinds(t, seclog.SignInFailed); n != 2 {
		t.Errorf("refused sign-ins logged = %d, want 2 (the stranger and the disabled user)", n)
	}
}

func TestCloudflareModeLogsEachPersonsConnectionOncePerDayAndRefusedEmailsOncePerHour(t *testing.T) {
	e := newCFEnv(t)
	tok := e.token(t, cfMCP, "alex@example.com")
	e.mcp(tok)
	e.mcp(tok)
	if n := e.f.securityKinds(t, seclog.ClaudeConnected); n != 1 {
		t.Fatalf("one token used twice logged %d connections", n)
	}
	e.mcp(e.token(t, cfMCP, "Alex@example.com")) // a different token, the same person
	if n := e.f.securityKinds(t, seclog.ClaudeConnected); n != 1 {
		t.Fatalf("a new token for the same person logged %d connections in all", n)
	}
	now := time.Now()
	e.f.app.now = func() time.Time { return now.Add(25 * time.Hour) }
	e.mcp(tok)
	if n := e.f.securityKinds(t, seclog.ClaudeConnected); n != 2 {
		t.Fatalf("the next day logged %d connections in all", n)
	}
	e.f.app.now = func() time.Time { return now }
	stranger := e.token(t, cfMCP, "stranger@example.com")
	e.mcp(stranger)
	e.mcp(stranger)
	if n := e.f.securityKinds(t, seclog.SignInFailed); n != 1 {
		t.Fatalf("a refused email logged %d times", n)
	}
	if n := e.f.securityKinds(t, seclog.ClaudeConnected); n != 2 {
		t.Fatalf("a refused token logged as a connection: %d", n)
	}
}

func TestMCPAnswersCarryNosniff(t *testing.T) {
	e := newCFEnv(t)
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Cf-Access-Jwt-Assertion", e.token(t, cfMCP, "alex@example.com"))
	rec := httptest.NewRecorder()
	e.f.app.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("status %d, nosniff %q", rec.Code, rec.Header().Get("X-Content-Type-Options"))
	}
}

func TestProtectedResourceMetadataIsServedAtTheMCPSuffixedAddress(t *testing.T) {
	f := newFixture(t)
	if err := f.app.Settings.Put(context.Background(), settings.KeyPublicURL, "https://archive.example.com"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/mcp", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"resource":"https://archive.example.com/mcp"`) {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}

func TestCloudflareModeCountsConnectingClaudeAsAVisitNotedAtMostHourly(t *testing.T) {
	e := newCFEnv(t)
	seen := func() (at int64) {
		if err := e.f.app.DB.W.QueryRow(`SELECT last_seen_at FROM users WHERE email = 'alex@example.com'`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	tok := e.token(t, cfMCP, "alex@example.com")
	e.mcp(tok)
	if seen() == 0 {
		t.Fatal("the connection was not noted")
	}
	recent := time.Now().Add(-time.Minute).Unix()
	if _, err := e.f.app.DB.W.Exec(`UPDATE users SET last_seen_at = ?`, recent); err != nil {
		t.Fatal(err)
	}
	e.mcp(tok)
	if got := seen(); got != recent {
		t.Errorf("written again within the hour: %d, want %d", got, recent)
	}
}
