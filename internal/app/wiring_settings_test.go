package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/web"
)

func TestSettingsAIClientsUseTheConfiguredOptions(t *testing.T) {
	f := newFixture(t)
	tok, err := f.app.Auth.CreateSession(context.Background(), f.alex.UserID, "normal", "192.0.2.9", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/settings/ai/test", strings.NewReader(`{"provider":"openai"}`))
	r.Header.Set(web.CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(&http.Cookie{Name: web.SessionCookie, Value: tok})
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, r)
	// The real provider would refuse the made-up key; only the stand-in accepts it.
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}
