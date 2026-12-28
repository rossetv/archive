package web

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/seclog"
)

type logLine struct {
	Who      string `json:"who"`
	WhoID    int64  `json:"who_id"`
	What     string `json:"what"`
	Subject  string `json:"subject"`
	ByClaude bool   `json:"by_claude"`
	LastAt   string `json:"last_at"`
}

// latest reads the newest n security-log lines as Alex.
func (e *settingsEnv) latest(t *testing.T, n int) []logLine {
	t.Helper()
	var page struct{ Entries []logLine }
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", fmt.Sprintf("/api/security-log?limit=%d", n), "")), &page); err != nil || len(page.Entries) != n {
		t.Fatalf("%d entries, want %d (%v)", len(page.Entries), n, err)
	}
	return page.Entries
}

func TestSecurityLogNamesWhoWasRefusedAndWhatWasChanged(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	log := seclog.New(e.f.DB)
	write := func(kind string, user *int64, detail map[string]any) {
		t.Helper()
		if err := log.Write(context.Background(), kind, user, "192.0.2.1", detail); err != nil {
			t.Fatal(err)
		}
	}
	write(seclog.SignInFailed, nil, map[string]any{"method": "cloudflare", "email": "robin@example.com"})
	write(seclog.UserChanged, &e.f.Alex, map[string]any{"action": "invited", "email": "sam@example.com"})
	write(seclog.UploadLinkIssued, &e.f.Alex, map[string]any{"actor": "Claude"})
	write(seclog.RecoveryLink, nil, map[string]any{"actor": "system/CLI"})
	write(seclog.DeletedForever, &e.f.Alex, map[string]any{"document": 12})
	got := e.latest(t, 5)
	want := []logLine{
		{Who: "Alex", WhoID: e.f.Alex, What: "Deleted a document forever", Subject: "document 12"},
		{Who: "The recover command", What: "Made a recovery link"},
		{Who: "Alex", WhoID: e.f.Alex, What: "Made an upload link by Claude", ByClaude: true},
		{Who: "Alex", WhoID: e.f.Alex, What: "Invited someone", Subject: "sam@example.com"},
		{Who: "robin@example.com", What: "A sign-in failed"},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSecurityLogKeepsTheNamesOfChangedListValues(t *testing.T) {
	e := newSettingsEnv(t)
	e.f.seedValues(t)
	makeOwner(t, e)
	if _, err := e.f.DB.W.Exec(`INSERT INTO senders (id, name) VALUES (9002, 'Northwind'); UPDATE documents SET sender_id = 9002 WHERE id = ?`, e.f.SamDoc); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 200, "POST", "/api/taxonomy/sender/9001/rename", `{"name":"Acme Power"}`)
	e.ok(t, 200, "POST", "/api/taxonomy/sender/9001/merge", `{"into_id":9002}`)
	e.ok(t, 204, "DELETE", "/api/taxonomy/sender/9002", "")
	got := e.latest(t, 3)
	for i, want := range []string{"Northwind", "Acme Power → Northwind", "Acme Energy → Acme Power"} {
		if got[i].Subject != want {
			t.Errorf("line %d: subject %q, want %q", i, got[i].Subject, want)
		}
	}
}

func TestSecurityLogHidesListValueNamesFromAReaderWhoCannotSeeEveryCollection(t *testing.T) {
	e := newSettingsEnv(t)
	if err := seclog.New(e.f.DB).Write(context.Background(), seclog.SettingChanged, &e.f.Sam, "192.0.2.1",
		map[string]any{"setting": "taxonomy", "kind": "sender", "action": "delete", "name": "Hidden Supplier"}); err != nil {
		t.Fatal(err)
	}
	if got := e.latest(t, 1)[0]; got.Subject != "" {
		t.Errorf("subject %q shown to a reader limited to some collections", got.Subject)
	}
}

func TestSecurityLogNamesWhoseClaudeWasDisconnected(t *testing.T) {
	e := newSettingsEnv(t)
	e.claude.clients = append(e.claude.clients, oauth.Client{ID: 7, UserID: e.f.Sam})
	e.ok(t, 204, "DELETE", "/api/connector/clients/7", "")
	if got := e.latest(t, 1)[0]; got.Subject != "Sam" {
		t.Errorf("subject %q, want Sam", got.Subject)
	}
}

func TestOverviewCountsInvitesStillWaitingAndDatesTheLastLogLine(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	if _, err := e.f.Auth.IssueInvite(ctx, "robin@example.com", nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.Auth.IssueInvite(ctx, "gone@example.com", nil, -time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.DB.W.Exec(`INSERT INTO security_log (at, kind, detail, ip) VALUES (1700000000, 'trash_emptied', '{}', '')`); err != nil {
		t.Fatal(err)
	}
	var h struct {
		Parts []struct{ Key, Summary, At string }
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/health", "")), &h); err != nil {
		t.Fatal(err)
	}
	for _, p := range h.Parts {
		switch p.Key {
		case "users":
			// Alex and Sam have no sign-in of their own in the fixture.
			if p.Summary != "0 people, 3 invites waiting" {
				t.Errorf("users: %q", p.Summary)
			}
		case "log":
			if p.At != "2023-11-14T22:13:20Z" {
				t.Errorf("log at %q", p.At)
			}
		}
	}
}

func TestSecurityLogSaysWhenAnInviteWasCancelledOrRenewed(t *testing.T) {
	e := newSettingsEnv(t)
	for _, action := range []string{"invite_cancelled", "invite_renewed"} {
		if err := seclog.New(e.f.DB).Write(context.Background(), seclog.UserChanged, &e.f.Alex, "192.0.2.1",
			map[string]any{"action": action, "email": "robin@example.com"}); err != nil {
			t.Fatal(err)
		}
	}
	got := e.latest(t, 2)
	if got[0].What == got[1].What || got[0].Subject != "robin@example.com" {
		t.Errorf("got %+v", got)
	}
}

func TestSecurityLogSaysWhatWasSentByUploadLinkAndWhyOneWasRefused(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	log := seclog.New(e.f.DB)
	write := func(kind string, user *int64, detail map[string]any) {
		t.Helper()
		if err := log.Write(context.Background(), kind, user, "192.0.2.1", detail); err != nil {
			t.Fatal(err)
		}
	}
	write(seclog.UploadLinkUsed, &e.f.Alex, map[string]any{"document_id": 12, "duplicate": false})
	write(seclog.UploadRefused, nil, map[string]any{"reason": "rate limit"})
	write(seclog.UploadRefused, nil, map[string]any{"reason": "a reason nobody wrote words for"})
	write(seclog.UploadRefused, nil, map[string]any{"reason": "unknown, used or expired link", "count": 120, "last": 1767270660, "many_addresses": true})
	got := e.latest(t, 4)
	want := []logLine{
		{Who: "Not signed in", What: "120 uploads with an unknown, used or expired link were refused", Subject: "from more than one address", LastAt: settingsTime(1767270660)},
		{Who: "Not signed in", What: "An upload was refused", Subject: "it could not be accepted"},
		{Who: "Not signed in", What: "An upload was refused", Subject: "too many tries from one address"},
		{Who: "Alex", WhoID: e.f.Alex, What: "Used an upload link", Subject: "document 12"},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if body := e.ok(t, 200, "GET", "/api/security-log?kind=upload_links", ""); strings.Count(body, `"what"`) != 4 {
		t.Errorf("the upload links filter gives %s", body)
	}
}

func TestSecurityLogHidesTheUploadedDocumentFromAReaderWhoCannotSeeEveryCollection(t *testing.T) {
	e := newSettingsEnv(t)
	if err := seclog.New(e.f.DB).Write(context.Background(), seclog.UploadLinkUsed, &e.f.Sam, "192.0.2.1",
		map[string]any{"document_id": 12}); err != nil {
		t.Fatal(err)
	}
	if got := e.latest(t, 1)[0]; got.Subject != "" {
		t.Errorf("subject %q shown to a reader limited to some collections", got.Subject)
	}
}

func TestAFilteredSecurityLogShowsItsRowsHoweverManyOthersAreNewer(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	if err := seclog.New(e.f.DB).Write(context.Background(), seclog.SignIn, &e.f.Alex, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.DB.W.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2500)
		INSERT INTO security_log (at, kind) SELECT 0, ? FROM n`, seclog.UploadRefused); err != nil {
		t.Fatal(err)
	}
	if got := e.latest(t, 1); got[0].What != "An upload was refused" {
		t.Fatalf("unfiltered: %+v", got)
	}
	body := e.ok(t, 200, "GET", "/api/security-log?kind=signin", "")
	if strings.Count(body, `"what"`) != 1 || !strings.Contains(body, `"next_cursor":""`) {
		t.Errorf("sign-ins: %s", body)
	}
	if body := e.ok(t, 200, "GET", "/api/security-log?kind=no-such-group", ""); strings.Contains(body, `"what"`) {
		t.Errorf("an unknown filter: %s", body)
	}
}

func TestSecurityLogSaysAnUploadedFileWasAlreadyThere(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	log := seclog.New(e.f.DB)
	for _, duplicate := range []bool{false, true} {
		if err := log.Write(context.Background(), seclog.UploadLinkUsed, &e.f.Alex, "192.0.2.1",
			map[string]any{"document_id": 12, "duplicate": duplicate}); err != nil {
			t.Fatal(err)
		}
	}
	got := e.latest(t, 2)
	if !strings.Contains(got[0].What, "already") || strings.Contains(got[1].What, "already") {
		t.Errorf("%+v", got)
	}
}

func TestACountedLineFromSeveralAddressesShowsNone(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	if err := seclog.New(e.f.DB).Write(context.Background(), seclog.UploadRefused, nil, "192.0.2.1",
		map[string]any{"reason": "rate limit", "count": 3, "many_addresses": true}); err != nil {
		t.Fatal(err)
	}
	if body := e.ok(t, 200, "GET", "/api/security-log?limit=1", ""); strings.Contains(body, "192.0.2.1") {
		t.Errorf("one address for several: %s", body)
	}
}
