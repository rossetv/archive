package oauth

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/auth"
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
			if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || w.Header().Get("Location") != "" {
				t.Errorf("headers = %v", w.Header())
			}
		})
	}
}

func TestTheConsentPageMayRunOnlyItsOwnScripts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	client, _ := e.register(callback)
	w := e.do("GET", "/oauth/authorize?"+authzForm(client, challenge(verifier)).Encode(), nil, nil)
	const want = "default-src 'none'; script-src 'self'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'"
	if got := w.Header().Get("Content-Security-Policy"); got != want {
		t.Errorf("CSP = %q", got)
	}
	if !strings.Contains(w.Body.String(), `<script src="/js/consent-theme.js"></script>`) {
		t.Errorf("no theme script: %s", w.Body)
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
