package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/seclog"
)

// settingsRow calls route as Sam, who holds no settings or user permissions;
// every route answers 403 (the collection list answers 200 with Sam's own).
func settingsRow(route, method, path string, allow ...int) sweepCase {
	return sweepCase{Route: route, Allow: append([]int{http.StatusForbidden}, allow...), Call: func(f *sweepFixture) *http.Request {
		path = strings.ReplaceAll(path, "{alex}", fmt.Sprint(f.Alex))
		return f.as(f.Sam, method, path, strings.NewReader(`{}`))
	}}
}

// sweepSettings has one row per settings route; see sweepCase.
var sweepSettings = []sweepCase{
	settingsRow("GET /api/settings/signin", "GET", "/api/settings/signin"),
	settingsRow("PUT /api/settings/signin", "PUT", "/api/settings/signin"),
	settingsRow("POST /api/settings/signin/test", "POST", "/api/settings/signin/test"),
	settingsRow("GET /api/users", "GET", "/api/users"),
	settingsRow("POST /api/users", "POST", "/api/users"),
	settingsRow("PATCH /api/users/{id}", "PATCH", "/api/users/{alex}"),
	settingsRow("DELETE /api/users/{id}", "DELETE", "/api/users/{alex}"),
	settingsRow("POST /api/users/{id}/passkey-link", "POST", "/api/users/{alex}/passkey-link"),
	settingsRow("GET /api/groups", "GET", "/api/groups"),
	settingsRow("POST /api/groups", "POST", "/api/groups"),
	settingsRow("PATCH /api/groups/{id}", "PATCH", "/api/groups/1"),
	settingsRow("DELETE /api/groups/{id}", "DELETE", "/api/groups/1"),
	settingsRow("POST /api/invites", "POST", "/api/invites"),
	settingsRow("GET /api/invites", "GET", "/api/invites"),
	settingsRow("DELETE /api/invites/{id}", "DELETE", "/api/invites/1"),
	settingsRow("POST /api/invites/{id}/renew", "POST", "/api/invites/1/renew"),
	settingsRow("GET /api/settings/ai", "GET", "/api/settings/ai"),
	settingsRow("PUT /api/settings/ai", "PUT", "/api/settings/ai"),
	settingsRow("POST /api/settings/ai/test", "POST", "/api/settings/ai/test"),
	settingsRow("POST /api/settings/ai/try", "POST", "/api/settings/ai/try"),
	settingsRow("GET /api/ai/models", "GET", "/api/ai/models?provider=anthropic"),
	settingsRow("GET /api/rules", "GET", "/api/rules"),
	settingsRow("PUT /api/rules", "PUT", "/api/rules"),
	settingsRow("GET /api/collections", "GET", "/api/collections", http.StatusOK),
	settingsRow("PUT /api/collections", "PUT", "/api/collections"),
	settingsRow("GET /api/collection-rules", "GET", "/api/collection-rules"),
	settingsRow("PUT /api/collection-rules", "PUT", "/api/collection-rules"),
	settingsRow("GET /api/settings/mail", "GET", "/api/settings/mail"),
	settingsRow("PUT /api/settings/mail", "PUT", "/api/settings/mail"),
	settingsRow("POST /api/settings/mail/test", "POST", "/api/settings/mail/test"),
	settingsRow("POST /api/settings/mail/poll", "POST", "/api/settings/mail/poll"),
	settingsRow("GET /api/taxonomy/{kind}", "GET", "/api/taxonomy/tag"),
	settingsRow("GET /api/taxonomy/{kind}/{id}/impact", "GET", "/api/taxonomy/tag/1/impact"),
	settingsRow("POST /api/taxonomy/{kind}/{id}/rename", "POST", "/api/taxonomy/tag/1/rename"),
	settingsRow("POST /api/taxonomy/{kind}/{id}/merge", "POST", "/api/taxonomy/tag/1/merge"),
	settingsRow("DELETE /api/taxonomy/{kind}/{id}", "DELETE", "/api/taxonomy/tag/1"),
	settingsRow("GET /api/settings/proxies", "GET", "/api/settings/proxies"),
	settingsRow("PUT /api/settings/proxies", "PUT", "/api/settings/proxies"),
	settingsRow("GET /api/settings/maintenance", "GET", "/api/settings/maintenance"),
	settingsRow("GET /api/connector", "GET", "/api/connector"),
	settingsRow("DELETE /api/connector/clients/{id}", "DELETE", "/api/connector/clients/1"),
	settingsRow("DELETE /api/connector/clients/{id}/users/{user}", "DELETE", "/api/connector/clients/1/users/1"),
	{Route: "GET /api/me/claude", Allow: []int{http.StatusOK}, Leaks: []string{`"name":"Alex"`}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/me/claude", nil)
	}},
	{Route: "DELETE /api/me/claude/{id}", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "DELETE", "/api/me/claude/1", nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "DELETE", fmt.Sprintf("/api/me/claude/%d", missingID), nil)
	}},
	settingsRow("GET /api/security-log", "GET", "/api/security-log"),
	settingsRow("GET /api/health", "GET", "/api/health"),
}

func TestConnectorActivityListsOnlyDocumentsTheAdminCanSee(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	if err := e.f.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, d := range []int64{e.f.AlexDoc, e.f.SamDoc} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field) VALUES (?, 5, ?, 1, 'title')`, d, e.f.Sam); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Alex manages settings but sees only the Alex collection.
	body := e.ok(t, 200, "GET", "/api/connector", "")
	if !strings.Contains(body, alexTitle) || strings.Contains(body, "Sam water bill") {
		t.Fatalf("connector activity is not scoped: %s", body)
	}
}

func TestRetiredUsersAreRefusedAsMailSendersAndUploaderRules(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	ctx := context.Background()
	if _, err := e.f.DB.W.ExecContext(ctx, `UPDATE users SET disabled = 1 WHERE id = ?`, e.f.Sam); err != nil {
		t.Fatal(err)
	}
	if u, err := e.f.Auth.GetUser(ctx, e.f.Sam); err != nil || !u.Disabled {
		t.Fatalf("fixture: %+v %v", u, err)
	}
	rule := `{"rules":[{"kind":"uploader","user_id":` + itoa(e.f.Sam) + `,"collection_id":` + itoa(e.f.SamCol) + `}]}`
	if c := e.do(e.f.Alex, "PUT", "/api/collection-rules", rule).Code; c != 400 {
		t.Errorf("uploader rule for a retired user: %d", c)
	}
	mail := `{"server":"mail.example.net","port":143,"login":"a@example.net","accept_for":"in@archive.example","read_folder":"INBOX","processed_folder":"Done","senders":[{"address":"sam@example.com","user_id":` + itoa(e.f.Sam) + `}]}`
	if c := e.do(e.f.Alex, "PUT", "/api/settings/mail", mail).Code; c != 400 {
		t.Errorf("mail sender filed as a retired user: %d", c)
	}
}

func TestMailSendersMayBeAnAddressOrAWholeDomain(t *testing.T) {
	e := newSettingsEnv(t)
	grantEverything(t, e.f, e.f.Alex)
	for addr, want := range map[string]int{
		"alex@example.com": 200, "*@example.com": 200,
		"*": 400, "*@": 400, "*@*": 400, "*@*.example.com": 400, "a*@example.com": 400, "*@a@example.com": 400,
	} {
		version := readAs[api.MailSettingsResponse](t, e, "/api/settings/mail").Version
		mail := `{"version":"` + version + `","server":"mail.example.net","port":993,"login":"a@example.net","accept_for":"in@archive.example","read_folder":"INBOX","processed_folder":"","senders":[{"address":"` + addr + `","user_id":` + itoa(e.f.Alex) + `}]}`
		if c := e.do(e.f.Alex, "PUT", "/api/settings/mail", mail).Code; c != want {
			t.Errorf("%s: %d, want %d", addr, c, want)
		}
	}
}

func TestSecurityLogFilterPagesOnWhenTwentyPagesHoldNoMatch(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	if err := seclog.New(e.f.DB).Write(ctx, seclog.SignIn, &e.f.Alex, "192.0.2.1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.f.DB.W.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 2100)
		INSERT INTO security_log (at, kind, detail, ip) SELECT 1, 'trash_emptied', '{}', '' FROM n`); err != nil {
		t.Fatal(err)
	}
	var page api.SecurityLogResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/security-log?kind=signin", "")), &page); err != nil || len(page.Entries) != 0 || page.NextCursor == "" {
		t.Fatalf("first page: %+v %v", page, err)
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/security-log?kind=signin&cursor="+page.NextCursor, "")), &page); err != nil || len(page.Entries) != 1 {
		t.Fatalf("next page: %+v %v", page, err)
	}
}

func TestTheOnlyOwnerIsToldWhyTheyCannotGiveUpFullAccess(t *testing.T) {
	t.Parallel()
	e := newSettingsEnv(t)
	makeOwner(t, e)
	u, err := e.f.Auth.GetUser(context.Background(), e.f.Alex)
	if err != nil {
		t.Fatal(err)
	}
	owners := itoa(u.GroupIDs[len(u.GroupIDs)-1])
	rec := e.do(e.f.Alex, "PATCH", "/api/groups/"+owners, `{"name":"Owners","perms":["view","manage_users"],"all_collections":true,"collection_ids":[]}`)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "Give somebody else every permission and every collection first") {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
}
