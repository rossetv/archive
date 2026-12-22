package cfaccess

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
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	team = "acme.cloudflareaccess.com"
	aud  = "web-aud"
)

var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func sign(t *testing.T, k *rsa.PrivateKey, kid, alg string, claims map[string]any) string {
	t.Helper()
	h, _ := json.Marshal(map[string]any{"alg": alg, "kid": kid, "typ": "JWT"})
	c, _ := json.Marshal(claims)
	in := b64(h) + "." + b64(c)
	if alg == "none" {
		return in + "."
	}
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + b64(sig)
}

func good() map[string]any {
	return map[string]any{
		"iss": "https://" + team, "aud": []string{aud}, "sub": "user-1", "email": "Alex@Example.com",
		"iat": noon.Add(-time.Minute).Unix(), "exp": noon.Add(time.Hour).Unix(),
	}
}

// jwks serves the keys in *keys and counts requests.
func jwks(t *testing.T, keys *map[string]*rsa.PrivateKey) (*Verifier, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		var list []map[string]string
		for kid, k := range *keys {
			list = append(list, map[string]string{
				"kid": kid, "kty": "RSA",
				"n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes()),
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": list})
	}))
	t.Cleanup(srv.Close)
	v := NewVerifier()
	v.certsURL = func(string) string { return srv.URL }
	v.now = func() time.Time { return noon }
	return v, &hits
}

func TestVerify(t *testing.T) {
	k := newKey(t)
	keys := map[string]*rsa.PrivateKey{"k1": k}
	v, _ := jwks(t, &keys)
	ctx := context.Background()

	with := func(mut func(map[string]any)) string {
		c := good()
		mut(c)
		return sign(t, k, "k1", "RS256", c)
	}
	cases := []struct {
		name  string
		token string
		aud   string
		ok    bool
	}{
		{"valid", with(func(map[string]any) {}), aud, true},
		{"string audience", with(func(c map[string]any) { c["aud"] = aud }), aud, true},
		{"wrong audience", with(func(map[string]any) {}), "other", false},
		{"web token on the mcp audience", with(func(map[string]any) {}), "mcp-aud", false},
		{"expired", with(func(c map[string]any) { c["exp"] = noon.Add(-2 * time.Minute).Unix() }), aud, false},
		{"expired within skew", with(func(c map[string]any) { c["exp"] = noon.Add(-30 * time.Second).Unix() }), aud, true},
		{"not yet valid", with(func(c map[string]any) { c["nbf"] = noon.Add(5 * time.Minute).Unix() }), aud, false},
		{"wrong issuer", with(func(c map[string]any) { c["iss"] = "https://evil.cloudflareaccess.com" }), aud, false},
		{"missing email", with(func(c map[string]any) { delete(c, "email") }), aud, false},
		{"missing exp", with(func(c map[string]any) { delete(c, "exp") }), aud, false},
		{"alg none", sign(t, k, "k1", "none", good()), aud, false},
		{"alg HS256", sign(t, k, "k1", "HS256", good()), aud, false},
		{"signed by another key", sign(t, newKey(t), "k1", "RS256", good()), aud, false},
		{"garbage", "a.b", aud, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := v.Verify(ctx, tc.token, team, tc.aud)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if tc.ok && (got.Email != "alex@example.com" || got.Subject != "user-1" || !got.IssuedAt.Equal(noon.Add(-time.Minute))) {
				t.Fatalf("claims = %+v", got)
			}
		})
	}
}

func TestVerifyRefusesBadTeam(t *testing.T) {
	k := newKey(t)
	keys := map[string]*rsa.PrivateKey{"k1": k}
	v, hits := jwks(t, &keys)
	tok := sign(t, k, "k1", "RS256", good())
	for _, bad := range []string{"", "example.com", "127.0.0.1", "acme.cloudflareaccess.com.evil.com", "a@b.cloudflareaccess.com", "cloudflareaccess.com", "x/y.cloudflareaccess.com"} {
		if _, err := v.Verify(context.Background(), tok, bad, aud); err == nil {
			t.Errorf("team %q accepted", bad)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("keys were fetched for a bad team")
	}
}

func TestUnknownKeyRefetchesOncePerWindowThenSeesRotation(t *testing.T) {
	old, rotated := newKey(t), newKey(t)
	keys := map[string]*rsa.PrivateKey{"old": old}
	v, hits := jwks(t, &keys)
	now := noon
	v.now = func() time.Time { return now }
	ctx := context.Background()

	if _, err := v.Verify(ctx, sign(t, old, "old", "RS256", good()), team, aud); err != nil {
		t.Fatal(err)
	}
	keys["new"] = rotated
	newTok := sign(t, rotated, "new", "RS256", good())

	// Inside the window the unknown kid is refused without a fetch.
	now = noon.Add(10 * time.Second)
	if _, err := v.Verify(ctx, newTok, team, aud); err == nil {
		t.Fatal("unknown key accepted inside the rate limit")
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
	// After it, the list is fetched again and the new key works.
	now = noon.Add(31 * time.Second)
	if _, err := v.Verify(ctx, newTok, team, aud); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}
}

func TestKeysRefreshEveryHour(t *testing.T) {
	k := newKey(t)
	keys := map[string]*rsa.PrivateKey{"k1": k}
	v, hits := jwks(t, &keys)
	now := noon
	v.now = func() time.Time { return now }
	c := good()
	c["exp"] = noon.Add(3 * time.Hour).Unix()
	tok := sign(t, k, "k1", "RS256", c)
	for _, at := range []time.Duration{0, 30 * time.Minute, 61 * time.Minute} {
		now = noon.Add(at)
		if _, err := v.Verify(context.Background(), tok, team, aud); err != nil {
			t.Fatal(err)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}
}

func TestTokenFrom(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	if TokenFrom(r) != "" {
		t.Fatal("token from nothing")
	}
	r.Header.Set(Header, " abc ")
	if got := TokenFrom(r); got != "abc" || strings.Contains(got, " ") {
		t.Fatalf("got %q", got)
	}
}

// flaky serves the key until down is set, then fails; with slow set it holds each answer until released.
func flaky(t *testing.T, k *rsa.PrivateKey) (v *Verifier, hits *atomic.Int32, down *atomic.Bool, release chan struct{}) {
	t.Helper()
	hits, down, release = &atomic.Int32{}, &atomic.Bool{}, make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if down.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": "k1", "kty": "RSA", "n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes()),
		}}})
	}))
	t.Cleanup(srv.Close)
	v = NewVerifier()
	v.certsURL = func(string) string { return srv.URL }
	return v, hits, down, release
}

func TestFailingFetchIsThrottledAndOldKeysKeepServing(t *testing.T) {
	k := newKey(t)
	v, hits, down, release := flaky(t, k)
	close(release)
	now := noon
	v.now = func() time.Time { return now }
	c := good()
	c["exp"] = noon.Add(48 * time.Hour).Unix()
	tok := sign(t, k, "k1", "RS256", c)
	ctx := context.Background()
	if _, err := v.Verify(ctx, tok, team, aud); err != nil {
		t.Fatal(err)
	}

	down.Store(true)
	// Past the refresh age the fetch fails, but the old keys still verify.
	now = noon.Add(2 * time.Hour)
	for i := 0; i < 5; i++ {
		if _, err := v.Verify(ctx, tok, team, aud); err != nil {
			t.Fatalf("stale keys refused: %v", err)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2 (one failed refresh, then throttled)", hits.Load())
	}
	// Past the grace period they stop serving.
	now = noon.Add(30 * time.Hour)
	if _, err := v.Verify(ctx, tok, team, aud); err == nil {
		t.Fatal("keys served beyond the grace period")
	}
}

func TestNoKeysFailureIsThrottled(t *testing.T) {
	k := newKey(t)
	v, hits, down, release := flaky(t, k)
	close(release)
	down.Store(true)
	v.now = func() time.Time { return noon }
	tok := sign(t, k, "k1", "RS256", good())
	for i := 0; i < 4; i++ {
		if _, err := v.Verify(context.Background(), tok, team, aud); err == nil {
			t.Fatal("verified without keys")
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
}

func TestSlowRefreshDoesNotBlockOtherRequests(t *testing.T) {
	k := newKey(t)
	v, hits, _, release := flaky(t, k)
	// Registered after the server's own cleanup, so it runs first and frees a held handler.
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop); close(release) })
	send := func() {
		select {
		case release <- struct{}{}:
		case <-stop:
		}
	}
	now := noon
	var mu sync.Mutex
	v.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	c := good()
	c["exp"] = noon.Add(48 * time.Hour).Unix()
	tok := sign(t, k, "k1", "RS256", c)
	go send()
	if _, err := v.Verify(context.Background(), tok, team, aud); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	now = noon.Add(2 * time.Hour)
	mu.Unlock()
	started := make(chan error, 1)
	go func() { _, err := v.Verify(context.Background(), tok, team, aud); started <- err }()
	// The refresh is held by the server; others must still be answered.
	deadline := time.After(5 * time.Second)
	for hits.Load() < 2 {
		select {
		case <-deadline:
			t.Fatal("refresh never reached the server")
		default:
			runtime.Gosched()
		}
	}
	for i := 0; i < 3; i++ {
		done := make(chan error, 1)
		go func() { _, err := v.Verify(context.Background(), tok, team, aud); done <- err }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatal("request blocked behind a slow refresh")
		}
	}
	send()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
}

func TestSharedFetchSurvivesTheCallerThatStartedIt(t *testing.T) {
	k := newKey(t)
	v, hits, _, release := flaky(t, k)
	t.Cleanup(func() { close(release) })
	v.now = func() time.Time { return noon }
	tok := sign(t, k, "k1", "RS256", good())

	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := v.Verify(ctx, tok, team, aud); first <- err }()
	deadline := time.After(5 * time.Second)
	for hits.Load() < 1 {
		select {
		case <-deadline:
			t.Fatal("fetch never reached the server")
		default:
			runtime.Gosched()
		}
	}
	cancel()

	second := make(chan error, 1)
	go func() { _, err := v.Verify(context.Background(), tok, team, aud); second <- err }()
	// The second caller waits for the fetch already running, which the first one's cancel must not abort.
	select {
	case release <- struct{}{}:
	case <-deadline:
		t.Fatal("fetch never asked for release")
	}
	select {
	case <-first:
	case <-deadline:
		t.Fatal("first caller never returned")
	}
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("second caller failed after the first cancelled: %v", err)
		}
	case <-deadline:
		t.Fatal("second caller never returned")
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
}

func TestNormalizeTeamTakesANameAHostOrAnAddress(t *testing.T) {
	for in, want := range map[string]string{
		"team":                         "team.cloudflareaccess.com",
		" Team.CloudflareAccess.com. ": "team.cloudflareaccess.com",
		"https://team.cloudflareaccess.com/cdn-cgi/x": "team.cloudflareaccess.com",
		"": "",
	} {
		if got := NormalizeTeam(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"192.168.1.1", "https://evil.example.com", "team.cloudflareaccess.com.evil.example.com"} {
		if ValidTeam(NormalizeTeam(in)) {
			t.Errorf("%q passed", in)
		}
	}
}
