package web

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/maintenance"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/sandbox"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

func TestFreshInstallSavesAKeyAloneAndKeepsTheSteps(t *testing.T) {
	e := newSettingsEnv(t)
	out := e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-one"}`)
	var got api.AISettingsResponse
	if err := json.Unmarshal([]byte(out), &got); err != nil || !got.AnthropicKey.Set {
		t.Fatalf("key not saved: %s (%v)", out, err)
	}
	if got.Read.Provider != "" {
		t.Fatalf("steps changed by a key-only save: %+v", got.Read)
	}
	step := `{"provider":"anthropic","model":"m"}`
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":`+step+`,"classify":`+step+`,"embed":{"provider":"openai","model":"e"}}`)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-two"}`)
	cfg, _ := e.f.Settings.AI(t.Context())
	if cfg.OCR.Model != "m" || cfg.Embed.Model != "e" {
		t.Fatalf("a key-only save lost the steps: %+v", cfg)
	}
}

func TestMeaningSearchIsOptional(t *testing.T) {
	e := newSettingsEnv(t)
	step := `{"provider":"anthropic","model":"m"}`
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":`+step+`,"classify":`+step+`}`)
	cfg, _ := e.f.Settings.AI(t.Context())
	if cfg.Embed.Provider != "" || cfg.OCR.Provider != "anthropic" {
		t.Fatalf("config = %+v", cfg)
	}
	e.ok(t, 400, "PUT", "/api/settings/ai", `{"read":`+step+`}`)
}

func TestHealthShowsFixedSentencesAndKeepsDetailOnTheAIPage(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-one"}`)
	e.health.Set(health.AIOpenAI, false, "401 invalid_api_key sk-one")
	e.health.Set(health.Mail, false, "dial tcp 10.0.0.5:993: refused")

	overview := e.ok(t, 200, "GET", "/api/health", "")
	if strings.Contains(overview, "refused") || strings.Contains(overview, "invalid_api_key") {
		t.Fatalf("overview shows raw detail: %s", overview)
	}
	var h api.HealthResponse
	if err := json.Unmarshal([]byte(overview), &h); err != nil {
		t.Fatal(err)
	}
	if len(h.Parts) != 11 {
		t.Fatalf("%d cards, want 11", len(h.Parts))
	}
	for _, p := range h.Parts {
		if p.Key == "email" && (p.State != "bad" || p.Summary != "Email inbox can't connect") {
			t.Errorf("email card = %+v", p)
		}
	}
	page := e.ok(t, 200, "GET", "/api/settings/ai", "")
	if !strings.Contains(page, "invalid_api_key") {
		t.Fatalf("the AI page lost the raw detail: %s", page)
	}
}

func TestOverviewCardsHaveRealContent(t *testing.T) {
	e := newSettingsEnv(t)
	e.claude.clients = []oauth.Client{{ID: 1, UserID: e.f.Alex, Since: time.Now().Unix()}}
	var h api.HealthResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
		t.Fatal(err)
	}
	got := map[string]api.HealthPart{}
	for _, p := range h.Parts {
		got[p.Key] = p
	}
	if got["ai"].Summary != "No key saved" || got["claude"].State != "ok" || !strings.HasPrefix(got["claude"].Summary, "Connected for ") ||
		!strings.Contains(got["signin"].Summary, "passkey") || !strings.Contains(got["users"].Summary, "people") {
		t.Fatalf("cards = %+v", got)
	}
}

func TestConnectorAddressWaitsForAPublicAddress(t *testing.T) {
	e := newSettingsEnv(t)
	var k api.ConnectorResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/connector", "")), &k); err != nil || k.URL != "" {
		t.Fatalf("connector = %+v (%v)", k, err)
	}
	if err := e.f.Settings.Put(t.Context(), settings.KeyPublicURL, "https://archive.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/connector", "")), &k); err != nil || k.URL != "https://archive.example.com/mcp" {
		t.Fatalf("connector = %+v (%v)", k, err)
	}
}

func TestAICardSaysKeySavedUntilATestPasses(t *testing.T) {
	e := newSettingsEnv(t)
	step := `{"provider":"openai","model":"m"}`
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-one","read":`+step+`,"classify":`+step+`}`)
	card := func() api.HealthPart {
		t.Helper()
		var h api.HealthResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
			t.Fatal(err)
		}
		for _, p := range h.Parts {
			if p.Key == "ai" {
				return p
			}
		}
		t.Fatal("no ai card")
		return api.HealthPart{}
	}
	if c := card(); c.State != "info" || !strings.HasPrefix(c.Summary, "Key saved") {
		t.Fatalf("before any test: %+v", c)
	}
	e.health.Set(health.AIOpenAI, true, "")
	if c := card(); c.State != "ok" || !strings.HasPrefix(c.Summary, "Working") {
		t.Fatalf("after a pass: %+v", c)
	}
	e.health.Set(health.AIOpenAI, false, "401")
	if c := card(); c.State != "bad" || !strings.Contains(c.Summary, "OpenAI") {
		t.Fatalf("after a failure: %+v", c)
	}
}

func TestAICardNeverSaysWorkingWhileAStepCannotRun(t *testing.T) {
	e := newSettingsEnv(t)
	overview := func() (api.HealthPart, []api.Todo) {
		t.Helper()
		var h api.HealthResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
			t.Fatal(err)
		}
		for _, p := range h.Parts {
			if p.Key == "ai" {
				return p, h.Todo
			}
		}
		t.Fatal("no ai card")
		return api.HealthPart{}, nil
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-one"}`)
	e.health.Set(health.AIOpenAI, true, "")
	if c, _ := overview(); c.State == "ok" {
		t.Errorf("no models chosen: %+v", c)
	}

	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-two","read":{"provider":"openai","model":"m"},"classify":{"provider":"anthropic","model":"m"}}`)
	e.health.Set(health.AIOpenAI, true, "")
	if c, _ := overview(); c.State != "info" || !strings.Contains(c.Summary, "not tested yet") {
		t.Errorf("classifying's provider never tested: %+v", c)
	}

	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":null}`)
	c, todo := overview()
	if c.State != "bad" || !strings.Contains(c.Summary, "Anthropic key") || !strings.Contains(c.Summary, "classifying") {
		t.Errorf("classifying's key removed: %+v", c)
	}
	if !slices.ContainsFunc(todo, func(x api.Todo) bool { return x.Link == "#/settings/ai" && strings.Contains(x.Text, "Anthropic key") }) {
		t.Errorf("nothing left to do says so: %+v", todo)
	}
}

func TestMailCardWarnsWhileEmailsFailToFile(t *testing.T) {
	e := newSettingsEnv(t)
	grantEverything(t, e.f, e.f.Alex)
	e.ok(t, 200, "PUT", "/api/settings/mail", `{"server":"mail.example.com","port":993,"login":"a@example.com","accept_for":"docs@example.com","password":"pw"}`)
	e.health.Set(health.Mail, true, "checked")
	e.mail.status = mail.Status{State: "error", Message: "2 emails couldn't be filed and will be tried again", Failing: 2}

	card := e.mailCard(t)
	if card.State != "warn" || card.Summary != "2 emails couldn't be filed and will be tried again" {
		t.Fatalf("email card = %+v", card)
	}
}

func TestMailCardAsksForThePasswordAgain(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	e.ok(t, 200, "PUT", "/api/settings/mail", `{"server":"mail.example.com","port":993,"login":"a@example.com","accept_for":"docs@example.com","password":"pw"}`)
	e.health.Set(health.Mail, false, "authentication failed")
	var other secrets.Key
	other[0] = 9
	lost, err := secrets.New(ctx, e.f.DB, other)
	if err != nil {
		t.Fatal(err)
	}
	e.deps.Secrets = lost
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))

	card := e.mailCard(t)
	if card.State != "bad" || card.Summary != "Enter the mail password again." {
		t.Fatalf("email card = %+v", card)
	}
}

func TestMailCardAsksForThePasswordWhenNoneIsSaved(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/mail", `{"server":"mail.example.com","port":993,"login":"a@example.com","accept_for":"docs@example.com"}`)
	e.health.Set(health.Mail, false, "mail password")

	card := e.mailCard(t)
	if card.State != "bad" || card.Summary != "Enter the mail password again." {
		t.Fatalf("email card = %+v", card)
	}
}

func (e *settingsEnv) mailCard(t *testing.T) api.HealthPart {
	t.Helper()
	var h api.HealthResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
		t.Fatal(err)
	}
	for _, p := range h.Parts {
		if p.Key == "email" {
			return p
		}
	}
	t.Fatal("no email card")
	return api.HealthPart{}
}

func TestOverviewSaysNoZeros(t *testing.T) {
	e := newSettingsEnv(t)
	var h api.HealthResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
		t.Fatal(err)
	}
	zero := regexp.MustCompile(`\b0 `)
	for _, p := range h.Parts {
		if p.Key != "users" && zero.MatchString(p.Summary) {
			t.Errorf("%s card says %q", p.Key, p.Summary)
		}
	}
}

func TestTheOverviewTellsOfFilesNoDocumentKnows(t *testing.T) {
	e := newSettingsEnv(t)
	e.deps.Maintenance = fakeMaintenance{ran: true, res: maintenance.Result{Unknown: 12}}
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	told := func() string {
		t.Helper()
		var h api.HealthResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
			t.Fatal(err)
		}
		for _, x := range h.Todo {
			if x.Key == "unknown_files" {
				return x.Text
			}
		}
		return ""
	}
	if got := told(); got != "" {
		t.Errorf("someone who cannot see every collection is told: %q", got)
	}
	if _, err := e.f.DB.W.Exec(`UPDATE groups SET perms = ?, all_collections = 1`, everyPerm); err != nil {
		t.Fatal(err)
	}
	if got := told(); !strings.HasPrefix(got, "12 stored files ") {
		t.Errorf("told %q", got)
	}
}

func TestTheCountOfUnknownFilesIsOnlyForFullAccessAndAFailedCleanUpIsSaid(t *testing.T) {
	e := newSettingsEnv(t)
	e.deps.Maintenance = fakeMaintenance{ran: true, res: maintenance.Result{Unknown: 12, Steps: []maintenance.Step{
		{Name: "orphans", Detail: "moved 0 files to orphans, left 12 that no document knows", Error: "permission denied"},
	}}}
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	if page := e.ok(t, 200, "GET", "/api/settings/maintenance", ""); strings.Contains(page, "no document knows") || !strings.Contains(page, "This step failed.") {
		t.Errorf("without full access: %s", page)
	}
	if _, err := e.f.DB.W.Exec(`UPDATE groups SET perms = ?, all_collections = 1`, everyPerm); err != nil {
		t.Fatal(err)
	}
	if page := e.ok(t, 200, "GET", "/api/settings/maintenance", ""); !strings.Contains(page, "12 that no document knows") {
		t.Errorf("with full access: %s", page)
	}
	if page := e.ok(t, 200, "GET", "/api/health", ""); !strings.Contains(page, `"key":"clean_up"`) {
		t.Errorf("the overview does not say the clean-up failed: %s", page)
	}
}

func TestHealthSaysWhetherFilesAreOpenedClosedOff(t *testing.T) {
	e := newSettingsEnv(t)
	var h api.HealthResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(h.Parts, func(p api.HealthPart) bool { return p.Key == "files" })
	if i < 0 {
		t.Fatal("no card for opening files")
	}
	// What is missing depends on the machine the test runs on.
	missing, want := sandbox.Status(), "ok"
	if len(missing) > 0 {
		want = "warn"
	}
	if h.Parts[i].State != want {
		t.Errorf("state = %q, want %q", h.Parts[i].State, want)
	}
	for _, m := range missing {
		if !strings.Contains(h.Parts[i].Summary, m) {
			t.Errorf("%q does not say %q", h.Parts[i].Summary, m)
		}
	}
}

func TestTheSignInCardCountsThePasskeysInUseAndNoOtherCardCounts(t *testing.T) {
	e := newSettingsEnv(t)
	for _, id := range []string{"one", "two"} {
		if _, err := e.f.DB.W.Exec(`INSERT INTO passkeys (user_id, credential_id, public_key, created_at) VALUES (?, ?, x'01', 0)`, e.f.Alex, id); err != nil {
			t.Fatal(err)
		}
	}
	verifier, token := fakeAccess(t)
	e.h = New(Deps{Auth: e.f.Auth, Settings: e.f.Settings, Verifier: verifier, Static: testShell()}, Routes(Areas{Settings: SettingsArea(e.deps)}))
	counts := func(token string) (out map[string]int) {
		out = map[string]int{}
		code, body := e.call(e.f.AlexCookie, token, "GET", "/api/health", "")
		var h api.HealthResponse
		if err := json.Unmarshal([]byte(body), &h); err != nil || code != http.StatusOK {
			t.Fatalf("health = %d %s", code, body)
		}
		for _, p := range h.Parts {
			if p.Count != 0 {
				out[p.Key] = p.Count
			}
		}
		return out
	}
	if got := counts(""); len(got) != 1 || got["signin"] != 2 {
		t.Errorf("counts %v", got)
	}
	// Behind a gateway no passkey is in use.
	if err := e.f.Settings.Change(context.Background(), func() (map[string]any, error) {
		return map[string]any{settings.KeySignIn: settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := counts(token("alex@example.com", "web")); len(got) != 0 {
		t.Errorf("behind a gateway, counts %v", got)
	}
}
