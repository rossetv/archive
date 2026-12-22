package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/settings"
)

func TestBehindAGatewayOnlyASettingsManagerPreparesAPasswordAndItSignsNobodyIn(t *testing.T) {
	// The token is the email; "old:" marks one issued an hour ago.
	e := newFixEnv(t, nil, claimsVerifier(func(tok string) cfaccess.Claims {
		age := time.Duration(0)
		if email, old := strings.CutPrefix(tok, "old:"); old {
			tok, age = email, time.Hour
		}
		return cfaccess.Claims{Email: tok, IssuedAt: time.Now().Add(-age), ExpiresAt: time.Now().Add(time.Hour)}
	}))
	if err := e.Settings.Put(context.Background(), settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: "acme.cloudflareaccess.com", WebAudience: "aud", Passkeys: true}); err != nil {
		t.Fatal(err)
	}
	call := func(token, method, path, body string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set(CSRFHeader, "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if token != "" {
			r.Header.Set(cfaccess.Header, token)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		return rec.Code
	}
	const password = `{"password":"a long enough password"}`
	for _, c := range []struct {
		name, token, method, path, body string
		want                            int
	}{
		{"not a settings manager", "sam@example.com", "PUT", "/api/password", password, http.StatusNotFound},
		{"a stale sign-in", "old:alex@example.com", "PUT", "/api/password", password, http.StatusForbidden},
		{"a settings manager", "alex@example.com", "PUT", "/api/password", password, http.StatusNoContent},
		{"password sign-in", "", "POST", "/api/login/password", `{"email":"alex@example.com","password":"a long enough password"}`, http.StatusNotFound},
		{"passkey sign-in", "", "POST", "/api/login/passkey/begin", "", http.StatusNotFound},
	} {
		if got := call(c.token, c.method, c.path, c.body); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
