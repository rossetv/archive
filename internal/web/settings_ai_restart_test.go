package web

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/settings"
)

func TestAKeyThatTestsGoodRestartsStoppedDocumentsButNotTheCreditWarning(t *testing.T) {
	e := newSettingsEnv(t)
	applied := 0
	e.f.Settings.OnChange = func(_ context.Context, k string) {
		if k == settings.KeyAI {
			applied++
		}
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-bad"}`)
	applied = 0
	e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"openai"}`)
	if applied != 0 {
		t.Fatal("a refused key restarted the documents")
	}

	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-good"}`)
	applied = 0
	e.health.SetFailed(health.AIOpenAI, health.FaultBilling, health.OutOfCredit(health.AIOpenAI), "")
	e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"openai"}`)
	if applied != 1 {
		t.Errorf("a good test applied the settings %d times, want once", applied)
	}
	if w := e.health.Warnings(); len(w) != 1 || w[0].Fault != health.FaultBilling {
		t.Errorf("warnings %+v: listing models proves nothing about credit", w)
	}
}
