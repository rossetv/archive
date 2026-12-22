package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/auth"
)

func TestRecoverySessionCanFixTheSigninModeButNotOtherSettings(t *testing.T) {
	e := newSettingsEnv(t)
	tok, err := e.f.Auth.CreateSession(context.Background(), e.f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set(CSRFHeader, "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		return rec.Code
	}
	if got := call("GET", "/api/settings/signin", ""); got != 200 {
		t.Errorf("GET signin: %d, want 200", got)
	}
	if got := call("PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":false,"session_days":7}`); got != 200 {
		t.Errorf("PUT signin: %d, want 200", got)
	}
	if got := call("PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":true,"public_url":"https://archive.example.com"}`); got != 200 {
		t.Errorf("PUT signin public address: %d, want 200", got)
	}
	if got := call("GET", "/api/settings/ai", ""); got != 403 {
		t.Errorf("GET ai: %d, want 403", got)
	}
}
