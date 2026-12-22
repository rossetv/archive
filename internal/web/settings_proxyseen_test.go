package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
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
