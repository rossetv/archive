package web

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/seclog"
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
		if p.Key == "log" && p.Summary != "Last: Emptied the trash by Unknown" {
			t.Errorf("log card: %q", p.Summary)
		}
	}
}

func TestOverviewNamesTheFaultOfTheAIProvider(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-one"}`)
	e.health.SetFailed(health.AIOpenAI, health.FaultBilling, "OpenAI is out of credit", "429 insufficient_quota")
	for _, p := range e.overview(t).Parts {
		if p.Key == "ai" && p.Summary != "OpenAI is out of credit" {
			t.Errorf("ai card: %q", p.Summary)
		}
	}
}

func TestOverviewAsksForEmailSendersOnlyOfThoseWhoMayAddThem(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO settings (key, value) VALUES ('mail', '{"host":"imap.example.com"}')`); err != nil {
		t.Fatal(err)
	}
	// Sam sees every collection and runs the settings, but manages no people.
	id, err := e.f.Auth.CreateGroup(t.Context(), auth.Group{Name: "Settings", Perms: authz.View | authz.ManageSettings, AllCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.SetUserGroups(t.Context(), e.f.Sam, []int64{id}); err != nil {
		t.Fatal(err)
	}
	// Alex manages the settings without seeing every collection.
	for name, user := range map[string]int64{"no people": e.f.Sam, "not every collection": e.f.Alex} {
		rec := e.do(user, "GET", "/api/health", "")
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "mail_sender") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestOverviewNamesNobodyOnARefusalInTheLastLogLine(t *testing.T) {
	for _, kind := range []string{seclog.UploadRefused, seclog.SignInFailed} {
		t.Run(kind, func(t *testing.T) {
			e := newSettingsEnv(t)
			if err := seclog.New(e.f.DB).Write(t.Context(), kind, &e.f.Alex, "192.0.2.1", nil); err != nil {
				t.Fatal(err)
			}
			for _, p := range e.overview(t).Parts {
				if p.Key == "log" && strings.Contains(p.Summary, " by ") {
					t.Errorf("log card: %q", p.Summary)
				}
			}
		})
	}
}

func TestOverviewSaysWhomClaudeActedForInTheLastLogLine(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO security_log (at, kind, detail, ip) VALUES (1700000000, 'upload_link_issued', '{"actor":"Claude"}', '')`); err != nil {
		t.Fatal(err)
	}
	for _, p := range e.overview(t).Parts {
		if p.Key == "log" && p.Summary != "Last: Made an upload link by Claude for Unknown" {
			t.Errorf("log card: %q", p.Summary)
		}
	}
}
