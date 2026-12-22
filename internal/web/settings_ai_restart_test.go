package web

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/health"
)

func TestAKeyThatTestsGoodRestartsStoppedDocumentsButNotTheCreditWarning(t *testing.T) {
	e := newSettingsEnv(t)
	// A key that stopped working since it was saved.
	if err := e.deps.Secrets.Set(t.Context(), providers["openai"].secret, providers["openai"].host, badKey); err != nil {
		t.Fatal(err)
	}
	e.restarts = 0
	e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"openai"}`)
	if e.restarts != 0 {
		t.Fatal("a refused key restarted the documents")
	}

	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-good"}`)
	e.restarts = 0
	e.health.SetFailed(health.AIOpenAI, health.FaultBilling, "OpenAI is out of credit", "")
	e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"openai"}`)
	if e.restarts != 1 {
		t.Errorf("a good test restarted %d times, want once", e.restarts)
	}
	if w := e.health.Warnings(); len(w) != 1 || w[0].Fault != health.FaultBilling {
		t.Errorf("warnings %+v: listing models proves nothing about credit", w)
	}
}

func TestAGoodKeySaysHowManyStoppedDocumentsWereStartedAgain(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := e.f.DB.W.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	stop := func(ids ...int64) {
		t.Helper()
		for _, id := range ids {
			exec(`UPDATE documents SET ai_blocked = 1, status = 'needs_look' WHERE id = ?`, id)
		}
	}
	restart := func(context.Context) {
		exec(`UPDATE documents SET ai_blocked = 0, status = 'processing' WHERE ai_blocked <> 0`)
	}
	e.deps.Restart = restart
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	// said is what an answer tells of the restart: "none", "some" or the number.
	said := func(method, path, body string) string {
		t.Helper()
		var out struct {
			Restarted *api.Restarted `json:"restarted"`
		}
		if err := json.Unmarshal([]byte(e.ok(t, 200, method, path, body)), &out); err != nil {
			t.Fatal(err)
		}
		switch {
		case out.Restarted == nil:
			return "none"
		case out.Restarted.Documents == nil:
			return "some"
		}
		return strconv.Itoa(*out.Restarted.Documents)
	}
	test := func() string {
		t.Helper()
		return said("POST", "/api/settings/ai/test", `{"provider":"openai"}`)
	}
	check := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: said %s, want %s", what, got, want)
		}
	}
	check("a key saved with nothing stopped", said("PUT", "/api/settings/ai", `{"openai_key":"sk-good"}`), "none")

	stop(e.f.AlexDoc)
	check("only documents the manager sees", test(), "1")
	stop(e.f.AlexDoc, e.f.SamDoc)
	check("one the manager does not see", test(), "some")
	e.seeAll(t)
	stop(e.f.AlexDoc, e.f.SamDoc)
	check("a manager who sees everything", test(), "2")
	check("nothing left stopped", test(), "0")

	// One in the Trash waits until it is taken out.
	exec(`UPDATE documents SET trashed_at = 1 WHERE id = ?`, e.f.SamDoc)
	stop(e.f.AlexDoc, e.f.SamDoc)
	check("one in the Trash", test(), "1")
	exec(`UPDATE documents SET trashed_at = NULL`)

	// The save of a changed key starts them by itself.
	e.f.Settings.OnChange = func(ctx context.Context, _ string) { restart(ctx) }
	stop(e.f.AlexDoc, e.f.SamDoc)
	check("a changed key", said("PUT", "/api/settings/ai", `{"openai_key":"sk-newer"}`), "2")
	e.f.Settings.OnChange = nil

	e.health.SetFailed(health.AIOpenAI, health.FaultBilling, "OpenAI is out of credit", "")
	stop(e.f.AlexDoc)
	check("while the account is out of credit", test(), "none")
}
