package web

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/oauth"
)

func (e *settingsEnv) overview(t *testing.T) api.HealthResponse {
	t.Helper()
	var h api.HealthResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
		t.Fatal(err)
	}
	return h
}

func todoKeys(h api.HealthResponse) []string {
	var keys []string
	for _, x := range h.Todo {
		keys = append(keys, x.Key)
	}
	return keys
}

func TestOverviewListsWhatIsLeftToSetUp(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	if got, want := todoKeys(e.overview(t)), []string{"ai_key", "public_url", "mail", "claude"}; !slices.Equal(got, want) {
		t.Fatalf("on a new Archive: %v, want %v", got, want)
	}

	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-one"}`)
	if _, err := e.f.DB.W.Exec(`INSERT INTO settings (key, value) VALUES ('mail', '{"host":"imap.example.com"}')`); err != nil {
		t.Fatal(err)
	}
	e.claude.clients = []oauth.Client{{ID: 1, UserID: e.f.Alex}}
	if got, want := todoKeys(e.overview(t)), []string{"ai_models", "public_url", "mail_sender"}; !slices.Equal(got, want) {
		t.Fatalf("part way: %v, want %v", got, want)
	}
}

func TestOverviewAsksNobodyForWhatTheyMayNotChange(t *testing.T) {
	e := newSettingsEnv(t)
	// Alex runs the settings here without holding everything, so the public address is not theirs to set.
	if got := todoKeys(e.overview(t)); slices.Contains(got, "public_url") {
		t.Fatalf("todo = %v", got)
	}
}

func TestOverviewLeavesTheTimeOfTheLastLogLineToTheScreen(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO security_log (at, kind, detail, ip) VALUES (1700000000, 'trash_emptied', '{}', '')`); err != nil {
		t.Fatal(err)
	}
	for _, p := range e.overview(t).Parts {
		if p.Key == "log" && p.Summary != "Last: Emptied the trash by Someone" {
			t.Errorf("log card: %q", p.Summary)
		}
	}
}

func TestOverviewNamesTheFaultOfTheAIProvider(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-one"}`)
	e.health.SetFailed(health.AIOpenAI, health.FaultBilling, health.OutOfCredit(health.AIOpenAI), "429 insufficient_quota")
	for _, p := range e.overview(t).Parts {
		if p.Key == "ai" && p.Summary != "OpenAI is out of credit" {
			t.Errorf("ai card: %q", p.Summary)
		}
	}
}
