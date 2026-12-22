package web

import (
	"testing"

	"github.com/rossetv/archive/internal/health"
)

func TestAKeyThatTestsGoodRestartsStoppedDocumentsButNotTheCreditWarning(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-bad"}`)
	e.restarts = 0
	e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"openai"}`)
	if e.restarts != 0 {
		t.Fatal("a refused key restarted the documents")
	}

	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-good"}`)
	e.restarts = 0
	e.health.SetFailed(health.AIOpenAI, health.FaultBilling, health.OutOfCredit(health.AIOpenAI), "")
	e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"openai"}`)
	if e.restarts != 1 {
		t.Errorf("a good test restarted %d times, want once", e.restarts)
	}
	if w := e.health.Warnings(); len(w) != 1 || w[0].Fault != health.FaultBilling {
		t.Errorf("warnings %+v: listing models proves nothing about credit", w)
	}
}
