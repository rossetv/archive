package web

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// settingsRow calls route as Sam, who holds no settings or user permissions;
// every route answers 403 (the collection list answers 200 with Sam's own).
func settingsRow(route, method, path string, allow ...int) sweepCase {
	return settingsBodyRow(route, method, path, `{}`, allow...)
}

// settingsBodyRow is settingsRow for a route that is sent a body of its own.
func settingsBodyRow(route, method, path, body string, allow ...int) sweepCase {
	return sweepCase{Route: route, Allow: append([]int{http.StatusForbidden}, allow...), Call: func(f *sweepFixture) *http.Request {
		path = strings.ReplaceAll(path, "{alex}", fmt.Sprint(f.Alex))
		return f.as(f.Sam, method, path, strings.NewReader(body))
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
	settingsRow("POST /api/rules/add", "POST", "/api/rules/add"),
	settingsRow("POST /api/rule-request", "POST", "/api/rule-request"),
	settingsRow("POST /api/reprocess/estimate", "POST", "/api/reprocess/estimate"),
	settingsRow("POST /api/reprocess", "POST", "/api/reprocess"),
	settingsRow("GET /api/reprocess", "GET", "/api/reprocess"),
	settingsRow("POST /api/reprocess/{id}/stop", "POST", "/api/reprocess/1/stop"),
	settingsRow("POST /api/reprocess/{id}/carry-on", "POST", "/api/reprocess/1/carry-on"),
	settingsRow("POST /api/reprocess/{id}/retry", "POST", "/api/reprocess/1/retry"),
	settingsRow("GET /api/reprocess/{id}/changes", "GET", "/api/reprocess/1/changes"),
	settingsRow("POST /api/reprocess/{id}/undo", "POST", "/api/reprocess/1/undo"),
	settingsRow("GET /api/collections", "GET", "/api/collections", http.StatusOK),
	settingsRow("PUT /api/collections", "PUT", "/api/collections"),
	settingsRow("GET /api/collection-rules", "GET", "/api/collection-rules"),
	settingsRow("PUT /api/collection-rules", "PUT", "/api/collection-rules"),
	settingsRow("GET /api/rule-advice", "GET", "/api/rule-advice?list=filing"),
	settingsRow("POST /api/rule-advice/check", "POST", "/api/rule-advice/check"),
	settingsRow("POST /api/rule-advice/keep", "POST", "/api/rule-advice/keep"),
	settingsBodyRow("POST /api/rule-advice/keep-both", "POST", "/api/rule-advice/keep-both",
		`{"texts":["File bills under Utilities","File water bills under Home"]}`),
	settingsBodyRow("POST /api/rule-advice/answer", "POST", "/api/rule-advice/answer",
		`{"texts":["File bills under Utilities","File water bills under Home"],"answer":"Home"}`),
	settingsRow("GET /api/rule-offers", "GET", "/api/rule-offers?field=date"),
	settingsRow("POST /api/rule-offers/{id}/use", "POST", "/api/rule-offers/1/use"),
	settingsRow("POST /api/rule-offers/{id}/undo", "POST", "/api/rule-offers/1/undo"),
	settingsRow("POST /api/rule-offers/{id}/keep", "POST", "/api/rule-offers/1/keep"),
	settingsRow("GET /api/settings/mail", "GET", "/api/settings/mail"),
	settingsRow("PUT /api/settings/mail", "PUT", "/api/settings/mail"),
	settingsRow("POST /api/settings/mail/test", "POST", "/api/settings/mail/test"),
	settingsRow("POST /api/settings/mail/poll", "POST", "/api/settings/mail/poll"),
	settingsRow("GET /api/settings/letter", "GET", "/api/settings/letter"),
	settingsRow("GET /api/attributes/examples", "GET", "/api/attributes/examples"),
	settingsRow("GET /api/settings/confirmations", "GET", "/api/settings/confirmations"),
	settingsRow("PUT /api/settings/confirmations", "PUT", "/api/settings/confirmations"),
	settingsRow("POST /api/settings/confirmations/test", "POST", "/api/settings/confirmations/test"),
	settingsRow("GET /api/taxonomy/{kind}", "GET", "/api/taxonomy/tag"),
	settingsRow("GET /api/taxonomy/{kind}/{id}/impact", "GET", "/api/taxonomy/tag/1/impact"),
	settingsRow("POST /api/taxonomy/{kind}/{id}/rename", "POST", "/api/taxonomy/tag/1/rename"),
	settingsRow("POST /api/taxonomy/{kind}/{id}/merge", "POST", "/api/taxonomy/tag/1/merge"),
	settingsRow("DELETE /api/taxonomy/{kind}/{id}", "DELETE", "/api/taxonomy/tag/1"),
	settingsRow("POST /api/taxonomy/{kind}/impact", "POST", "/api/taxonomy/tag/impact"),
	settingsRow("POST /api/taxonomy/{kind}/merge", "POST", "/api/taxonomy/tag/merge"),
	settingsRow("POST /api/taxonomy/{kind}/delete", "POST", "/api/taxonomy/tag/delete"),
	settingsRow("POST /api/taxonomy/{kind}/{id}/names", "POST", "/api/taxonomy/account/9001/names"),
	settingsRow("DELETE /api/taxonomy/{kind}/{id}/names", "DELETE", "/api/taxonomy/account/9001/names"),
	settingsRow("POST /api/taxonomy/{kind}/{id}/ids", "POST", "/api/taxonomy/account/9001/ids"),
	settingsRow("DELETE /api/taxonomy/{kind}/{id}/ids", "DELETE", "/api/taxonomy/account/9001/ids"),
	settingsRow("POST /api/taxonomy/{kind}/{id}/own-name", "POST", "/api/taxonomy/account/9001/own-name"),
	settingsRow("GET /api/attributes", "GET", "/api/attributes"),
	settingsRow("POST /api/attributes", "POST", "/api/attributes"),
	settingsRow("POST /api/attributes/check", "POST", "/api/attributes/check"),
	settingsRow("POST /api/attributes/keep", "POST", "/api/attributes/keep"),
	settingsRow("POST /api/attributes/put-back", "POST", "/api/attributes/put-back"),
	settingsRow("PUT /api/attributes/setup", "PUT", "/api/attributes/setup"),
	settingsRow("PATCH /api/attributes/{key}", "PATCH", "/api/attributes/account"),
	settingsRow("DELETE /api/attributes/{key}", "DELETE", "/api/attributes/sender?confirm=1"),
	settingsRow("GET /api/attributes/{key}/impact", "GET", "/api/attributes/account/impact"),
	settingsRow("GET /api/attributes/{key}/merge-impact", "GET", "/api/attributes/sender/merge-impact?into=type"),
	settingsRow("POST /api/attributes/{key}/merge", "POST", "/api/attributes/sender/merge"),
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
	{Route: "GET /api/me/pdf-passwords", Allow: []int{http.StatusOK}, Leaks: []string{alexPasswordFrom}, Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "GET", "/api/me/pdf-passwords", nil)
	}},
	{Route: "DELETE /api/me/pdf-passwords/{id}", Call: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "DELETE", fmt.Sprintf("/api/me/pdf-passwords/%d", alexPasswordID), nil)
	}, Missing: func(f *sweepFixture) *http.Request {
		return f.as(f.Sam, "DELETE", fmt.Sprintf("/api/me/pdf-passwords/%d", missingID), nil)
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
