package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/rossetv/archive/internal/api"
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
