package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/settings"
)

func TestASavedModelIsNamedFromTheLastListWithoutAskingTheProvider(t *testing.T) {
	e := newSettingsEnv(t)
	calls, down := 0, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"model-a","display_name":"Model A"},{"id":"model-b","display_name":"Model B"}]}`))
	}))
	t.Cleanup(srv.Close)
	e.deps.NewAI = func(p ai.Provider, k string) *ai.Client { return ai.New(p, k, ai.WithBaseURL(srv.URL)) }
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	var saves []string
	e.f.Settings.OnChange = func(_ context.Context, key string) { saves = append(saves, key) }

	steps := func(model, extra string) string {
		step := `{"provider":"anthropic","model":"` + model + `"` + extra + `}`
		return `{"read":` + step + `,"classify":` + step + `}`
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-one"}`)
	e.ok(t, 200, "PUT", "/api/settings/ai", steps("model-a", `,"name":"Sent by the browser"`))
	before := calls
	unlisted := readAs[api.AISettingsResponse](t, e, "/api/settings/ai")
	if unlisted.Read.Name != "" || calls != before {
		t.Fatalf("before any list: name %q, %d calls to the provider", unlisted.Read.Name, calls-before)
	}

	saves = nil
	e.ok(t, 200, "GET", "/api/ai/models?provider=anthropic", "")
	for _, key := range saves {
		if key == settings.KeyAI {
			t.Error("listing the models saved the AI settings, which starts documents and the search index again")
		}
	}
	down, before = true, calls
	listed := readAs[api.AISettingsResponse](t, e, "/api/settings/ai")
	if listed.Read.Name != "Model A" || listed.Classify.Name != "Model A" || listed.Embed.Name != "" {
		t.Errorf("after a list: %+v %+v %+v", listed.Read, listed.Classify, listed.Embed)
	}
	if listed.Version != unlisted.Version {
		t.Error("a name changed the version of the steps")
	}
	if calls != before {
		t.Errorf("reading the settings asked the provider %d times", calls-before)
	}

	var saved api.AISettingsResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "PUT", "/api/settings/ai", steps("model-b", `,"name":"Sent by the browser"`))), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Read.Name != "Model B" {
		t.Errorf("after a save: %q", saved.Read.Name)
	}
}
