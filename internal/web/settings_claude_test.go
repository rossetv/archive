package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/settings"
)

func (c *fakeClaude) RevokeUserClient(context.Context, int64, int64) error { return nil }

// connectClaude gives each user a live connection through client 1.
func connectClaude(t *testing.T, f *sweepFixture, users ...int64) {
	t.Helper()
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO oauth_clients (id, client_id, name, created_at) VALUES (1, 'c1', 'Claude', 1)`); err != nil {
			return err
		}
		for _, u := range users {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO oauth_tokens (kind, token_hash, family_id, client_id, user_id, expires_at)
				VALUES ('refresh', ?, ?, 'c1', ?, 4102444800)`, fmt.Sprintf("hash%d", u), fmt.Sprint(u), u); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func claudeEnv(t *testing.T) *settingsEnv {
	t.Helper()
	e := newSettingsEnv(t)
	e.deps.OAuth = &oauth.Server{DB: e.f.DB}
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	connectClaude(t, e.f, e.f.Alex, e.f.Sam)
	return e
}

// connected lists whose connections are left.
func connected(t *testing.T, e *settingsEnv) (users []int64) {
	t.Helper()
	cs, err := e.deps.OAuth.Clients(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		users = append(users, c.UserID)
	}
	return users
}

func lastLog(t *testing.T, e *settingsEnv) api.LogEntry {
	t.Helper()
	var out api.SecurityLogResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/security-log", "")), &out); err != nil || len(out.Entries) == 0 {
		t.Fatalf("security log: %v", err)
	}
	return out.Entries[0]
}

func TestAPersonSeesAndDisconnectsOnlyTheirOwnClaude(t *testing.T) {
	e := claudeEnv(t)
	var got api.MyClaudeResponse
	rec := e.do(e.f.Sam, "GET", "/api/me/claude", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status %d: %v", rec.Code, err)
	}
	if len(got.Clients) != 1 || got.Clients[0].User.ID != e.f.Sam {
		t.Fatalf("Sam sees %+v", got.Clients)
	}
	if rec := e.do(e.f.Sam, "DELETE", "/api/me/claude/1", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("disconnect = %d", rec.Code)
	}
	if left := connected(t, e); len(left) != 1 || left[0] != e.f.Alex {
		t.Fatalf("connections left: %v", left)
	}
	if rec := e.do(e.f.Sam, "DELETE", "/api/me/claude/1", ""); rec.Code != http.StatusNotFound {
		t.Errorf("disconnecting another person's = %d", rec.Code)
	}
	if len(connected(t, e)) != 1 {
		t.Error("another person's connection was ended")
	}
	if l := lastLog(t, e); l.Who != "Sam" || l.Subject != "Sam" {
		t.Errorf("log says %q disconnected %q", l.Who, l.Subject)
	}
}

func TestAManagerDisconnectsOnePersonsClaude(t *testing.T) {
	e := claudeEnv(t)
	path := fmt.Sprintf("/api/connector/clients/1/users/%d", e.f.Sam)
	e.ok(t, http.StatusNoContent, "DELETE", path, "")
	if left := connected(t, e); len(left) != 1 || left[0] != e.f.Alex {
		t.Fatalf("connections left: %v", left)
	}
	if l := lastLog(t, e); l.Who != "Alex" || l.Subject != "Sam" {
		t.Errorf("log says %q disconnected %q", l.Who, l.Subject)
	}
	e.ok(t, http.StatusNotFound, "DELETE", path, "")
}

func TestAPersonIsToldWhereToConnectClaudeOnlyOnceItIsSetUp(t *testing.T) {
	e := claudeEnv(t)
	verifier, token := fakeAccess(t)
	e.h = New(Deps{Auth: e.f.Auth, Settings: e.f.Settings, Verifier: verifier, Static: testShell()}, Routes(Areas{Settings: SettingsArea(e.deps)}))
	ctx := context.Background()
	put := func(key string, v any) {
		t.Helper()
		if err := e.f.Settings.Put(ctx, key, v); err != nil {
			t.Fatal(err)
		}
	}
	got := func() (out api.MyClaudeResponse) {
		t.Helper()
		// The token signs Sam in behind the gateway, the cookie without one.
		code, body := e.call(e.f.SamCookie, token("sam@example.com", "web"), "GET", "/api/me/claude", "")
		if err := json.Unmarshal([]byte(body), &out); err != nil || code != http.StatusOK {
			t.Fatalf("status %d %s: %v", code, body, err)
		}
		return out
	}
	gateway := settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web"}

	put(settings.KeyPublicURL, "")
	if g := got(); g.SetUp {
		t.Errorf("own sign-in with no public address says Claude can connect: %+v", g)
	}
	put(settings.KeyPublicURL, "https://archive.example.com/")
	if g := got(); !g.SetUp || g.URL != "https://archive.example.com/mcp" {
		t.Errorf("own sign-in: %+v", g)
	}
	put(settings.KeySignIn, gateway)
	if g := got(); g.SetUp {
		t.Errorf("a gateway with no audience for Claude says Claude can connect: %+v", g)
	}
	gateway.MCPAudience = "mcp"
	put(settings.KeySignIn, gateway)
	if g := got(); !g.SetUp || g.URL != "https://archive.example.com/mcp" || g.Mode != "sso" {
		t.Errorf("behind a gateway: %+v", g)
	}
}

func TestChangingTheSignInModeForgetsWhoUsedClaude(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	e.deps.Verifier = gatewayTokens{}
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	used := func() (n int) {
		t.Helper()
		if err := e.f.DB.R.QueryRow(`SELECT count(*) FROM claude_use`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := e.f.DB.W.Exec(`INSERT INTO claude_use (user_id, since, last_used) VALUES (?, 1, 2)`, e.f.Alex); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 200, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":true}`)
	if used() != 1 {
		t.Fatal("saving the same mode forgot who used Claude")
	}
	r := e.f.as(e.f.Alex, "PUT", "/api/settings/signin", strings.NewReader(
		`{"mode":"sso","gateway":{"team_name":"house.cloudflareaccess.com","audiences":["aud-web"]}}`))
	r.Header.Set(cfaccess.Header, "alex@example.com")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("switch = %d %s", rec.Code, rec.Body)
	}
	if used() != 0 {
		t.Error("the change of mode kept who used Claude")
	}
}

func TestADisabledPersonIsNotListedAsConnected(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO claude_use (user_id, since, last_used) VALUES (?, 1, 2), (?, 1, 3)`, e.f.Alex, e.f.Sam); err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.DB.W.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.f.Sam); err != nil {
		t.Fatal(err)
	}
	got, err := (&settingsAPI{e.deps}).claudePeople(t.Context())
	if err != nil || len(got) != 1 || got[0].User.ID != e.f.Alex {
		t.Errorf("listed %+v (%v)", got, err)
	}
}

func TestClaudesMoveToTheTrashIsListedOnlyForWhoMaySeeTheTrash(t *testing.T) {
	e := newSettingsEnv(t)
	for _, doc := range []int64{e.f.AlexDoc, e.f.SamDoc} {
		if _, err := e.f.DB.W.Exec(`UPDATE documents SET trashed_at = 2 WHERE id = ?`, doc); err != nil {
			t.Fatal(err)
		}
		if _, err := e.f.DB.W.Exec(`INSERT INTO history (document_id, at, user_id, via_claude, field) VALUES (?, 2, ?, 1, 'trash')`, doc, e.f.Alex); err != nil {
			t.Fatal(err)
		}
	}
	listed := func() (what []string) {
		t.Helper()
		var got api.ConnectorResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/connector", "")), &got); err != nil {
			t.Fatal(err)
		}
		for _, a := range got.Activity {
			what = append(what, a.What)
		}
		return what
	}
	// Alex may trash and restore, in Alex's own collection only.
	if got := listed(); len(got) != 1 || got[0] != "Moved "+alexTitle+" to the Trash" {
		t.Errorf("with the right to see the Trash: %q", got)
	}
	if _, err := e.f.DB.W.Exec(`UPDATE groups SET perms = perms & ~?`, authz.Trash|authz.Restore|authz.EmptyTrash); err != nil {
		t.Fatal(err)
	}
	if got := listed(); len(got) != 0 {
		t.Errorf("without it: %q", got)
	}
}

func TestTheOverviewSaysWhenClaudeWasLastUsedAndIsGreenOnlyWhileThatIsRecent(t *testing.T) {
	e := claudeEnv(t)
	if err := e.f.Settings.Put(t.Context(), settings.KeySignIn, settings.SignIn{Mode: settings.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	card := func(lastUsed int64) (api.HealthPart, bool) {
		t.Helper()
		if _, err := e.f.DB.W.Exec(`UPDATE oauth_tokens SET last_used = ?`, lastUsed); err != nil {
			t.Fatal(err)
		}
		var h api.HealthResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
			t.Fatal(err)
		}
		asked := slices.ContainsFunc(h.Todo, func(x api.Todo) bool { return x.Key == "claude" })
		for _, p := range h.Parts {
			if p.Key == "claude" {
				return p, asked
			}
		}
		t.Fatal("no claude card")
		return api.HealthPart{}, false
	}
	if c, _ := card(now - 3600); c.State != "ok" || c.At != settingsTime(now-3600) {
		t.Errorf("used an hour ago: %+v", c)
	}
	if c, asked := card(now - 31*24*3600); c.State != "info" || c.At != settingsTime(now-31*24*3600) || asked {
		t.Errorf("used a month ago: %+v, asked to connect: %v", c, asked)
	}
}

func TestClaudeAnswersBehindAGatewayFollowTheContractShapes(t *testing.T) {
	e := claudeEnv(t)
	verifier, token := fakeAccess(t)
	e.h = New(Deps{Auth: e.f.Auth, Settings: e.f.Settings, Verifier: verifier, Static: testShell()}, Routes(Areas{Settings: SettingsArea(e.deps)}))
	for key, v := range map[string]any{
		settings.KeyPublicURL: "https://archive.example.com",
		settings.KeySignIn:    settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web", MCPAudience: "mcp"},
	} {
		if err := e.f.Settings.Put(t.Context(), key, v); err != nil {
			t.Fatal(err)
		}
	}
	// A change of mode ends the connections Archive held.
	if _, err := e.f.DB.W.Exec(`DELETE FROM oauth_tokens`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.DB.W.Exec(`INSERT INTO claude_use (user_id, since, last_used) VALUES (?, 1, 2)`, e.f.Alex); err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.DB.W.Exec(`INSERT INTO history (document_id, at, user_id, via_claude, field) VALUES (?, 2, ?, 1, 'type')`, e.f.AlexDoc, e.f.Alex); err != nil {
		t.Fatal(err)
	}
	for golden, path := range map[string]string{"connector_gateway.json": "/api/connector", "my_claude_gateway.json": "/api/me/claude"} {
		code, body := e.call(e.f.AlexCookie, token("alex@example.com", "web"), "GET", path, "")
		if code != http.StatusOK {
			t.Fatalf("%s = %d %s", path, code, body)
		}
		sameShape(t, golden, body)
	}
}

func TestActivityInSettingsSaysClaudeTookBackAnAnswerAboutPeople(t *testing.T) {
	e := newSettingsEnv(t)
	// An answer taken back: the people as they were, and the mark of a person's choice gone.
	if _, err := e.f.DB.W.Exec(`INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, was_set)
		VALUES (?, 2, ?, 1, 'person', '[]', '[]', 1)`, e.f.AlexDoc, e.f.Alex); err != nil {
		t.Fatal(err)
	}
	var got api.ConnectorResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/connector", "")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Activity) != 1 || got.Activity[0].What != "Took back the answer about people on "+alexTitle {
		t.Errorf("listed %+v", got.Activity)
	}
	if got.Activity[0].For != "Alex" || got.Activity[0].ForID != e.f.Alex {
		t.Errorf("for %+v", got.Activity[0])
	}
}
