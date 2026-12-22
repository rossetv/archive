package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/seclog"
)

func (e *cfEnv) initialize(token string) int {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Cf-Access-Jwt-Assertion", token)
	rec := httptest.NewRecorder()
	e.f.app.Handler.ServeHTTP(rec, req)
	e.f.app.mcpAuth.writes.Wait()
	return rec.Code
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// signInWeb answers the web app's own fetch of the gateway's keys.
func (e *cfEnv) signInWeb(t *testing.T) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == cfTeam {
			u, err := url.Parse(e.certs)
			if err != nil {
				return nil, err
			}
			r = r.Clone(r.Context())
			r.URL, r.Host = u, u.Host
		}
		return old.RoundTrip(r)
	})
}

// web asks the web app as a person signed in by the gateway.
func (e *cfEnv) web(t *testing.T, email, path string, into any) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Cf-Access-Jwt-Assertion", e.token(t, cfWeb, email))
	rec := httptest.NewRecorder()
	e.f.app.Handler.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	return rec.Code
}

func TestAGatewayPersonShowsAsConnectedAfterClaudesFirstRequest(t *testing.T) {
	e := newCFEnv(t)
	e.signInWeb(t)
	if code := e.initialize(e.token(t, cfMCP, "alex@example.com")); code != http.StatusOK {
		t.Fatalf("initialize = %d", code)
	}

	var page api.ConnectorResponse
	if code := e.web(t, "alex@example.com", "/api/connector", &page); code != http.StatusOK {
		t.Fatalf("connector = %d", code)
	}
	if len(page.Recent) != 1 || page.Recent[0].User.ID != e.f.alex.UserID || page.Recent[0].Since == "" || page.Recent[0].At == "" {
		t.Errorf("the connector page lists %+v", page.Recent)
	}

	var health api.HealthResponse
	e.web(t, "alex@example.com", "/api/health", &health)
	for _, p := range health.Parts {
		if p.Key == "claude" && p.State != "ok" {
			t.Errorf("overview card: %s %q", p.State, p.Summary)
		}
	}
	for _, todo := range health.Todo {
		if todo.Key == "claude" {
			t.Errorf("overview still asks: %s", todo.Text)
		}
	}

	var mine api.MyClaudeResponse
	e.web(t, "alex@example.com", "/api/me/claude", &mine)
	if mine.Connection == nil || mine.Connection.Since == "" || mine.Connection.At == "" {
		t.Errorf("Your account shows %+v", mine.Connection)
	}
}

func TestALimitedPersonLearnsNothingOfAnotherPersonsClaude(t *testing.T) {
	e := newCFEnv(t)
	e.signInWeb(t)
	e.initialize(e.token(t, cfMCP, "alex@example.com"))
	for _, path := range []string{"/api/connector", "/api/health"} {
		if code := e.web(t, "sam@example.com", path, new(any)); code != http.StatusForbidden {
			t.Errorf("%s = %d for a limited person", path, code)
		}
	}
	var mine api.MyClaudeResponse
	if code := e.web(t, "sam@example.com", "/api/me/claude", &mine); code != http.StatusOK || mine.Connection != nil {
		t.Errorf("Sam, who has not connected, is shown %d %+v", code, mine.Connection)
	}
}

func TestARestartDoesNotLogTheConnectionAgain(t *testing.T) {
	e := newCFEnv(t)
	tok := e.token(t, cfMCP, "alex@example.com")
	e.initialize(tok)

	again, err := New(context.Background(), Config{Data: e.f.data})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	again.mcpAuth.cf = e.f.app.mcpAuth.cf
	e.f.app = again
	if code := e.initialize(tok); code != http.StatusOK {
		t.Fatalf("after the restart = %d", code)
	}
	if n := e.f.securityKinds(t, seclog.ClaudeConnected); n != 1 {
		t.Errorf("%d connections logged, want 1", n)
	}
}

// toolsList sends a request and does not wait for the record of it.
func (e *cfEnv) toolsList(token string) int {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set(cfaccess.Header, token)
	rec := httptest.NewRecorder()
	e.f.app.Handler.ServeHTTP(rec, req)
	return rec.Code
}

func TestFirstRequestsArrivingTogetherLogOneConnection(t *testing.T) {
	e := newCFEnv(t)
	tok := e.token(t, cfMCP, "alex@example.com")
	// Just seen, so that each record reads before any can write.
	if _, err := e.f.app.DB.W.Exec(`UPDATE users SET last_seen_at = ?`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	busy, err := e.f.app.DB.W.Begin() // nothing is recorded until all have arrived
	if err != nil {
		t.Fatal(err)
	}
	for range 8 {
		e.toolsList(tok)
	}
	time.Sleep(100 * time.Millisecond) // the reads need no writer
	if err := busy.Rollback(); err != nil {
		t.Fatal(err)
	}
	e.f.app.mcpAuth.writes.Wait()
	if n := e.f.securityKinds(t, seclog.ClaudeConnected); n != 1 {
		t.Errorf("%d connections logged, want 1", n)
	}
}

func TestLastUsedIsWrittenAtMostEveryFiveMinutes(t *testing.T) {
	e := newCFEnv(t)
	tok := e.token(t, cfMCP, "alex@example.com")
	start := time.Now()
	at := func(d time.Duration) (since, last int64) {
		t.Helper()
		e.f.app.now = func() time.Time { return start.Add(d) }
		e.mcp(tok)
		if err := e.f.app.DB.R.QueryRow(`SELECT since, last_used FROM claude_use WHERE user_id = ?`, e.f.alex.UserID).Scan(&since, &last); err != nil {
			t.Fatal(err)
		}
		return since, last
	}
	at(0)
	if _, last := at(4 * time.Minute); last != start.Unix() {
		t.Errorf("written again after four minutes: %d", last-start.Unix())
	}
	if since, last := at(6 * time.Minute); since != start.Unix() || last != start.Add(6*time.Minute).Unix() {
		t.Errorf("after six minutes: since %+d, last used %+d", since-start.Unix(), last-start.Unix())
	}
}

func TestClaudesRequestNeitherWaitsForNorFailsWithTheRecordOfIt(t *testing.T) {
	e := newCFEnv(t)
	tok := e.token(t, cfMCP, "alex@example.com")

	busy, err := e.f.app.DB.W.Begin() // holds the only writer
	if err != nil {
		t.Fatal(err)
	}
	answered := make(chan int, 1)
	go func() { answered <- e.toolsList(tok) }()
	select {
	case code := <-answered:
		if code != http.StatusOK {
			t.Errorf("with the database busy = %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Error("the request waited for the database")
	}
	if err := busy.Rollback(); err != nil {
		t.Fatal(err)
	}
	e.f.app.mcpAuth.writes.Wait()

	if _, err := e.f.app.DB.W.Exec(`DELETE FROM claude_use;
		CREATE TRIGGER refuse BEFORE INSERT ON claude_use BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	if code := e.mcp(tok); code != http.StatusOK {
		t.Errorf("with the write failing = %d", code)
	}
}

func TestOwnSignInKeepsNoRecordOfItsOwn(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	token, h := auth.NewToken()
	if _, err := f.app.DB.W.ExecContext(ctx, `INSERT INTO oauth_clients (client_id, name, created_at) VALUES ('c1', 'Claude', ?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.W.ExecContext(ctx, `INSERT INTO oauth_tokens (kind, token_hash, family_id, client_id, user_id, expires_at) VALUES ('access', ?, 'f1', 'c1', ?, ?)`,
		h, f.alex.UserID, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, req)
	f.app.mcpAuth.writes.Wait()

	var people int
	if err := f.app.DB.R.QueryRow(`SELECT count(*) FROM claude_use WHERE user_id = ?`, f.alex.UserID).Scan(&people); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || people != 0 || f.securityKinds(t, seclog.ClaudeConnected) != 0 {
		t.Errorf("status %d, %d rows, %d log entries", rec.Code, people, f.securityKinds(t, seclog.ClaudeConnected))
	}
}

func TestAConnectionIsRecordedWithItsLogEntryOrNotAtAll(t *testing.T) {
	e := newCFEnv(t)
	tok := e.token(t, cfMCP, "alex@example.com")
	if _, err := e.f.app.DB.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON security_log BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	e.mcp(tok)
	if _, err := e.f.app.DB.W.Exec(`DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}
	e.mcp(tok)
	if n := e.f.securityKinds(t, seclog.ClaudeConnected); n != 1 {
		t.Errorf("%d connections logged once the log could be written, want 1", n)
	}
}

func TestRemovingAPersonRemovesTheirClaudeRecord(t *testing.T) {
	ctx := context.Background()
	e := newCFEnv(t)
	for _, email := range []string{"alex@example.com", "sam@example.com"} {
		e.initialize(e.token(t, cfMCP, email))
	}
	// Sam owns a document, so is retired and keeps a row under users.
	e.f.upload(t, "scan0001.pdf", textPDF("Invoice from Acme Energy"))
	if _, err := e.f.app.DB.W.Exec(`UPDATE documents SET owner_id = ?`, e.f.sam.UserID); err != nil {
		t.Fatal(err)
	}
	if err := e.f.app.Auth.DeleteUser(ctx, e.f.sam.UserID); err != nil && err != auth.ErrNotFound {
		t.Fatal(err)
	}
	var left []int64
	rows, err := e.f.app.DB.R.Query(`SELECT user_id FROM claude_use`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if len(left) != 1 || left[0] != e.f.alex.UserID {
		t.Errorf("records left for %v, want only %d", left, e.f.alex.UserID)
	}
}
