package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestTrustedProxiesAnswerShowsHowTheCallerAppears(t *testing.T) {
	e := newSettingsEnv(t)
	r := e.f.as(e.f.Alex, "PUT", "/api/settings/proxies", strings.NewReader(`{"cidrs":["192.0.2.0/24"],"header":"X-Forwarded-For"}`))
	r.RemoteAddr = "192.0.2.10:4000"
	r.Header.Set("X-Forwarded-For", "203.0.113.5")
	r.Header.Set("CF-Connecting-IP", "203.0.113.5")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	var got struct {
		Peer      string            `json:"peer"`
		ClientIP  string            `json:"client_ip"`
		Forwarded map[string]string `json:"forwarded"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// The answer already reads the setting it has just saved.
	if got.Peer != "192.0.2.10" || got.ClientIP != "203.0.113.5" || len(got.Forwarded) != 2 || got.Forwarded["X-Forwarded-For"] != "203.0.113.5" {
		t.Errorf("got %+v", got)
	}
}

// A wrong address or header name saves like a right one, and then every visitor behind the proxy looks alike.
func TestAProxySettingThatDoesNotWorkIsWarnedAboutWhileItDoesNot(t *testing.T) {
	e := newSettingsEnv(t)
	ask := func(method, body string, headers ...string) string {
		t.Helper()
		r := e.f.as(e.f.Alex, method, "/api/settings/proxies", strings.NewReader(body))
		r.RemoteAddr = "192.0.2.10:4000"
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		var got api.ProxySettings
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
			t.Fatalf("%s: %d %s", method, rec.Code, rec.Body)
		}
		return got.Warning
	}
	forwarded := []string{"X-Forwarded-For", "203.0.113.5"}
	has := func(what, warning string, parts ...string) {
		t.Helper()
		if len(parts) == 0 && warning != "" {
			t.Errorf("%s: warned %q", what, warning)
		}
		for _, p := range parts {
			if !strings.Contains(warning, p) {
				t.Errorf("%s: %q does not say %q", what, warning, p)
			}
		}
	}
	has("no proxy at all", ask("GET", ""))
	has("a proxy not set up", ask("GET", "", forwarded...), "192.0.2.10", "X-Forwarded-For")
	wrong := `{"cidrs":["192.0.2.11"],"header":"X-Forwarded-For"}`
	has("a wrong address, saved", ask("PUT", wrong, forwarded...), "192.0.2.10")
	has("a wrong address, reloaded", ask("GET", "", forwarded...), "192.0.2.10")
	has("a wrong header name", ask("PUT", `{"cidrs":["192.0.2.10"],"header":"CF-Connecting-IP"}`, forwarded...), "CF-Connecting-IP", "X-Forwarded-For")
	has("a header that never arrives", ask("GET", ""), "CF-Connecting-IP")
	has("the other header name", ask("PUT", `{"cidrs":["192.0.2.10"],"header":"x-real-ip"}`, forwarded...), "X-Real-IP")
	has("set up right", ask("PUT", `{"cidrs":["192.0.2.10"],"header":"X-Forwarded-For"}`, forwarded...))
}

// Somebody at home reaches Archive without the tunnel, and so without its header; that is no fault.
func TestAWorkingProxySettingIsNotWarnedAboutOnAVisitFromElsewhere(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/proxies", `{"cidrs":["192.0.2.10"],"header":"CF-Connecting-IP"}`)
	r := e.f.as(e.f.Alex, "GET", "/api/settings/proxies", nil)
	r.RemoteAddr = "192.168.1.20:4000"
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	var got api.ProxySettings
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Warning != "" {
		t.Errorf("from the home network: %v %q", err, got.Warning)
	}
}
