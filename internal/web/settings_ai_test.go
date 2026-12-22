package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

func TestPutAIStoresKeysBeforeSavingTheConfig(t *testing.T) {
	e := newSettingsEnv(t)
	var keyStored, checked bool
	e.f.Settings.OnChange = func(ctx context.Context, k string) {
		if k != settings.KeyAI {
			return
		}
		checked = true
		st, err := e.deps.Secrets.Status(ctx, providers["anthropic"].secret)
		keyStored = err == nil && st.Set
	}
	step := `"read":{"provider":"anthropic","model":"m"},"classify":{"provider":"anthropic","model":"m"},"embed":{"provider":"openai","model":"e"}`
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-one",`+step+`}`)
	if !checked {
		t.Fatal("the AI config was never saved")
	}
	if !keyStored {
		t.Fatal("the config was saved before the key was stored")
	}
}

func TestSessionCookieIsReissuedWhenTheServerSlidesTheSession(t *testing.T) {
	e := newSettingsEnv(t)
	now := time.Now()
	e.f.Auth.Now = func() time.Time { return now }
	find := func(rec *httptest.ResponseRecorder) *http.Cookie {
		for _, c := range rec.Result().Cookies() {
			if c.Name == SessionCookie {
				return c
			}
		}
		return nil
	}

	if c := find(e.do(e.f.Alex, "GET", "/api/settings/ai", "")); c != nil {
		t.Fatalf("cookie reissued without a slide: %+v", c)
	}
	now = now.Add(2 * time.Minute)
	c := find(e.do(e.f.Alex, "GET", "/api/settings/ai", ""))
	if c == nil {
		t.Fatal("no cookie after the session slid")
	}
	want := int(limits.SessionTTL / time.Second)
	if c.Value != e.f.AlexCookie.Value || c.MaxAge != want || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("cookie = %+v, want value kept, max-age %d and the sign-in flags", c, want)
	}
}

func TestRemovingOrReplacingAKeyForgetsTheProvidersBadHealth(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-one","openai_key":"sk-two"}`)
	for name, body := range map[string]string{"replaced": `{"anthropic_key":"sk-three"}`, "removed": `{"anthropic_key":null}`} {
		e.health.Set(health.AIAnthropic, false, "refused")
		e.health.Set(health.AIOpenAI, false, "refused")
		e.ok(t, 200, "PUT", "/api/settings/ai", body)
		if w := e.health.Warnings(); len(w) != 1 || w[0].Part != health.AIOpenAI {
			t.Errorf("key %s: warnings %+v, want only the untouched provider's", name, w)
		}
	}
}

func TestARefusedKeyNeverReplacesASavedOne(t *testing.T) {
	e := newSettingsEnv(t)
	saved := func() string {
		t.Helper()
		k, err := e.deps.Secrets.Use(context.Background(), providers["openai"].secret, providers["openai"].host)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-good"}`)
	e.ok(t, 400, "PUT", "/api/settings/ai", `{"openai_key":"sk-bad","anthropic_key":"sk-other"}`)
	if got := saved(); got != "sk-good" {
		t.Errorf("saved key = %q, want the good one kept", got)
	}
	if body := e.ok(t, 200, "GET", "/api/settings/ai", ""); !strings.Contains(body, `"anthropic_key":{"set":false`) {
		t.Errorf("a refused request saved its other key: %s", body)
	}
}

func TestAKeyLooksUnprovenOnlyUntilItHasBeenUsed(t *testing.T) {
	e := newSettingsEnv(t)
	summary := func() string {
		t.Helper()
		h := readAs[api.HealthResponse](t, e, "/api/health")
		for _, p := range h.Parts {
			if p.Key == "ai" {
				return p.Summary
			}
		}
		t.Fatal("no ai card")
		return ""
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-good","read":{"provider":"openai","model":"m"},"classify":{"provider":"openai","model":"m"}}`)
	if got := summary(); !strings.Contains(got, "not tested yet") {
		t.Errorf("a key just saved: %q", got)
	}
	if err := secrets.MarkUsed(t.Context(), e.f.DB, providers["openai"].secret); err != nil {
		t.Fatal(err)
	}
	// Nothing has been heard of the provider since Archive started.
	e.health.Forget(health.AIOpenAI)
	if got := summary(); !strings.HasPrefix(got, "Working") {
		t.Errorf("a key that has been used: %q", got)
	}
}

func TestASaveOfTheAIStepsFromAnEarlierReadChangesNothing(t *testing.T) {
	e := newSettingsEnv(t)
	steps := func(version, model string) string {
		return `{"version":"` + version + `","read":{"provider":"openai","model":"` + model + `"},"classify":{"provider":"openai","model":"` + model + `"}}`
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-good"}`)
	opened := readAs[api.AISettingsResponse](t, e, "/api/settings/ai").Version
	// A test in between changes nothing that was read.
	e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"openai"}`)
	var saved api.AISettingsResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "PUT", "/api/settings/ai", steps(opened, "one"))), &saved); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", steps(saved.Version, "two"))
	e.ok(t, 409, "PUT", "/api/settings/ai", steps(opened, "three"))
	if got := readAs[api.AISettingsResponse](t, e, "/api/settings/ai").Read.Model; got != "two" {
		t.Errorf("model %q", got)
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", steps("", "four"))
}
