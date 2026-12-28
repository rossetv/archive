package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

// viewer signs in a new person who may only read.
func viewer(t *testing.T, f *sweepFixture) *http.Cookie {
	t.Helper()
	ctx := context.Background()
	id, err := f.Auth.CreateUser(ctx, "robin@example.com", "Robin")
	if err != nil {
		t.Fatal(err)
	}
	gid, err := f.Auth.CreateGroup(ctx, auth.Group{Name: "Readers", Perms: authz.View, Collections: []int64{f.AlexCol}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Auth.SetUserGroups(ctx, id, []int64{gid}); err != nil {
		t.Fatal(err)
	}
	tok, err := f.Auth.CreateSession(ctx, id, "normal", "192.0.2.9", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: SessionCookie, Value: tok}
}

func TestTryingSettingsNeedsManageSettings(t *testing.T) {
	e := newSettingsEnv(t)
	read := viewer(t, e.f)
	for _, c := range []struct{ path, body string }{
		{"/api/settings/ai/try", `{"step":"classify","provider":"openai","model":"gpt-4.1-mini"}`},
		{"/api/settings/signin/test", `{"mode":"own"}`},
		{"/api/settings/mail/test", `{"server":"mail.example.net"}`},
	} {
		signedOut := httptest.NewRequest("POST", c.path, strings.NewReader(c.body))
		signedOut.Header.Set(CSRFHeader, "1")
		signedOut.Header.Set("Sec-Fetch-Site", "same-origin")
		readOnly := signedOut.Clone(context.Background())
		readOnly.AddCookie(read)
		for who, want := range map[*http.Request]int{
			signedOut: http.StatusUnauthorized,
			readOnly:  http.StatusForbidden,
			e.f.as(e.f.Sam, "POST", c.path, strings.NewReader(c.body)): http.StatusForbidden,
		} {
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, who)
			if rec.Code != want {
				t.Errorf("POST %s: status %d, want %d", c.path, rec.Code, want)
			}
		}
	}
}

func TestSigningOutElsewhereNeedsASignIn(t *testing.T) {
	f := newSweepFixture(t)
	h := newSweepServer(f, Routes(Areas{Session: SessionArea(SessionDeps{AuthDeps: AuthDeps{Auth: f.Auth, Settings: f.Settings}})}))
	r := httptest.NewRequest("POST", "/api/sessions/revoke-others", nil)
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("signed out: status %d, want 401", rec.Code)
	}
}
