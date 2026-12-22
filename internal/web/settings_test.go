package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/taxonomy"
)

type fakeMail struct {
	testErr error
	status  mail.Status
}

func (m *fakeMail) Test(context.Context) error { return m.testErr }
func (m *fakeMail) Status(context.Context) (mail.Status, error) {
	return m.status, nil
}

type fakeClaude struct {
	clients []oauth.Client
	revoked []int64
	// revokedAll counts calls to RevokeAll.
	revokedAll int
}

func (c *fakeClaude) RevokeAll(context.Context) error { c.revokedAll++; return nil }

func (c *fakeClaude) Clients(context.Context) ([]oauth.Client, error) { return c.clients, nil }
func (c *fakeClaude) RevokeClient(_ context.Context, id int64) error {
	for _, cl := range c.clients {
		if cl.ID == id {
			c.revoked = append(c.revoked, id)
			return nil
		}
	}
	return auth.ErrNotFound
}

type settingsEnv struct {
	f        *sweepFixture
	deps     SettingsDeps
	h        http.Handler
	mail     *fakeMail
	claude   *fakeClaude
	health   *health.Registry
	restarts int // calls to the restart of the stopped documents
}

const badKey = "sk-bad-key-0000"

func newSettingsEnv(t *testing.T) *settingsEnv {
	t.Helper()
	f := newSweepFixture(t)
	var key secrets.Key
	for i := range key {
		key[i] = byte(i + 1)
	}
	sec, err := secrets.New(context.Background(), f.DB, key)
	if err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("x-api-key")+r.Header.Get("Authorization"), "bad") {
			http.Error(w, `{"error":{"message":"nope"}}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"model-a","display_name":"Model A"},{"id":"text-embedding-3-small"}]}`))
	}))
	t.Cleanup(provider.Close)
	e := &settingsEnv{f: f, mail: &fakeMail{}, claude: &fakeClaude{}, health: health.New()}
	e.deps = SettingsDeps{
		DB: f.DB, Auth: f.Auth, Store: f.Settings, Secrets: sec, Taxonomy: &taxonomy.Service{DB: f.DB},
		Mail: e.mail, OAuth: e.claude, Log: seclog.New(f.DB), Health: e.health,
		NewAI:   func(p ai.Provider, k string) *ai.Client { return ai.New(p, k, ai.WithBaseURL(provider.URL)) },
		Restart: func(context.Context, ai.Provider) { e.restarts++ },
	}
	e.h = newSweepServer(f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	return e
}

func (e *settingsEnv) do(user int64, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, e.f.as(user, method, path, strings.NewReader(body)))
	return rec
}

// ok calls as Alex and wants the status.
func (e *settingsEnv) ok(t *testing.T, want int, method, path, body string) string {
	t.Helper()
	rec := e.do(e.f.Alex, method, path, body)
	if rec.Code != want {
		t.Fatalf("%s %s: status %d (%s), want %d", method, path, rec.Code, strings.TrimSpace(rec.Body.String()), want)
	}
	return rec.Body.String()
}

// shape lists the key paths of a JSON document; arrays contribute every element.
func shape(v any, prefix string, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			out[prefix+"."+k] = true
			shape(c, prefix+"."+k, out)
		}
	case []any:
		for _, c := range x {
			shape(c, prefix+"[]", out)
		}
	}
}

func shapeOf(t *testing.T, raw []byte) map[string]bool {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("not json: %v: %s", err, raw)
	}
	out := map[string]bool{}
	shape(v, "", out)
	return out
}

// sameShape fails when the response has a key the golden lacks, or lacks a
// key of the golden that is not in optional.
func sameShape(t *testing.T, name, body string, optional ...string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "api", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	got, want := shapeOf(t, []byte(body)), shapeOf(t, raw)
	opt := map[string]bool{}
	for _, o := range optional {
		opt[o] = true
	}
	var diff []string
	for k := range got {
		if !want[k] {
			diff = append(diff, "extra "+k)
		}
	}
	for k := range want {
		if !got[k] && !opt[k] {
			diff = append(diff, "missing "+k)
		}
	}
	sort.Strings(diff)
	if len(diff) > 0 {
		t.Errorf("%s: shape differs from the contract: %v\n%s", name, diff, body)
	}
}

func TestEverySettingsRouteNeedsItsPermission(t *testing.T) {
	e := newSettingsEnv(t)
	for _, rt := range Routes(Areas{Settings: SettingsArea(e.deps)}).Routes() {
		want := authz.ManageSettings
		switch {
		case strings.HasPrefix(rt.Pattern, "/api/users"), strings.HasPrefix(rt.Pattern, "/api/groups"), strings.HasPrefix(rt.Pattern, "/api/invites"):
			want = authz.ManageUsers
		case rt.Key() == "GET /api/collections":
			want = 0 // the handler asks for View or manage_settings
		case strings.HasPrefix(rt.Pattern, "/api/me/"):
			want = 0 // everyone's own
		}
		if rt.Perm != want || rt.Public {
			t.Errorf("%s: perm %v public %v, want %v", rt.Key(), rt.Perm, rt.Public, want)
		}
	}
}

func TestSettingsGetsFollowTheContractShapes(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	ctx := context.Background()
	e.ok(t, 200, "PUT", "/api/settings/mail", `{"server":"mail.example.net","port":993,"login":"archive@example.net","password":"mail-pass","accept_for":"in@archive.example","read_folder":"INBOX","processed_folder":"Archive/Processed","require_authenticated_sender":true,"trusted_authserv_id":"mail.example.net","senders":[{"address":"alex@example.com","user_id":`+itoa(e.f.Alex)+`}]}`)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"rules":[{"kind":"recipient","value":"in@archive.example","collection_id":`+itoa(e.f.AlexCol)+`},{"kind":"uploader","user_id":`+itoa(e.f.Sam)+`,"collection_id":`+itoa(e.f.SamCol)+`}]}`)
	e.ok(t, 200, "PUT", "/api/rules", `{"builtin":[],"own":["Write in British English."]}`)
	e.mail.status = mail.Status{State: "ok", CheckedAt: time.Date(2026, 12, 21, 9, 44, 0, 0, time.UTC), MessagesToday: 3,
		RecentSkipped: []mail.Skipped{{At: time.Date(2026, 12, 21, 8, 10, 0, 0, time.UTC), From: "bills@example.com", Subject: "Statement", Outcome: "Message too large"}}, SkippedMore: 3}
	e.claude.clients = []oauth.Client{{ID: 1, UserID: e.f.Alex, Since: 1700000000, LastUsed: 1700001000}}
	e.health.Set(health.Mail, true, "")
	if err := e.f.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field, new) VALUES (?, 1700000500, ?, 1, 'type', '"Bill"')`, e.f.AlexDoc, e.f.Alex)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path string
		optional   []string
	}{
		{"signin_settings.json", "/api/settings/signin", nil},
		{"users.json", "/api/users", []string{".users[].last_seen_at"}},
		{"groups.json", "/api/groups", []string{".collections", ".collections[].id", ".collections[].name"}},
		{"ai_settings.json", "/api/settings/ai", nil},
		{"rules.json", "/api/rules", []string{".builtin[].detail"}},
		{"collections.json", "/api/collections", nil},
		{"collection_rules.json", "/api/collection-rules", []string{".rules[].user_removed"}},
		{"mail_settings.json", "/api/settings/mail", []string{".status.checked_at"}},
		{"connector.json", "/api/connector", nil},
		{"security_log.json", "/api/security-log", nil},
		{"health.json", "/api/health", []string{".todo", ".todo[].key", ".todo[].text", ".todo[].link"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sameShape(t, c.name, e.ok(t, 200, "GET", c.path, ""), c.optional...)
		})
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestKeysAndPasswordsAreNeverReturnedOrLogged(t *testing.T) {
	e := newSettingsEnv(t)
	const aiKey, mailPass = "sk-ant-secret-1111", "hunter2-secret"
	step := `{"provider":"anthropic","model":"model-a"}`
	body := `{"anthropic_key":"` + aiKey + `","read":` + step + `,"classify":` + step + `,"embed":{"provider":"openai","model":"text-embedding-3-small"}}`
	put := e.ok(t, 200, "PUT", "/api/settings/ai", body)
	mailPut := e.ok(t, 200, "PUT", "/api/settings/mail", `{"server":"mail.example.net","port":993,"login":"a@example.net","password":"`+mailPass+`","accept_for":"in@archive.example","senders":[]}`)
	all := put + mailPut + e.ok(t, 200, "GET", "/api/settings/ai", "") + e.ok(t, 200, "GET", "/api/settings/mail", "") +
		e.ok(t, 200, "GET", "/api/security-log", "") + e.ok(t, 200, "GET", "/api/health", "")
	for _, secret := range []string{aiKey, mailPass} {
		if strings.Contains(all, secret) {
			t.Errorf("a response holds the secret %q", secret)
		}
	}
	var logs string
	if err := e.f.DB.R.QueryRow(`SELECT group_concat(detail) FROM security_log`).Scan(&logs); err == nil && (strings.Contains(logs, aiKey) || strings.Contains(logs, mailPass)) {
		t.Errorf("the security log holds a secret: %s", logs)
	}
	var got struct {
		AnthropicKey struct{ Set bool } `json:"anthropic_key"`
		OpenAIKey    struct{ Set bool } `json:"openai_key"`
	}
	if err := json.Unmarshal([]byte(put), &got); err != nil || !got.AnthropicKey.Set || got.OpenAIKey.Set {
		t.Fatalf("key status after save: %+v (%v)", got, err)
	}
}

func TestAKeyAbsentIsKeptAndNullRemovesIt(t *testing.T) {
	e := newSettingsEnv(t)
	step := `"read":{"provider":"anthropic","model":"m"},"classify":{"provider":"anthropic","model":"m"},"embed":{"provider":"openai","model":"e"}`
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-one",`+step+`}`)
	set := func(body string) bool {
		var r struct {
			K struct{ Set bool } `json:"anthropic_key"`
		}
		if err := json.Unmarshal([]byte(body), &r); err != nil {
			t.Fatal(err)
		}
		return r.K.Set
	}
	if !set(e.ok(t, 200, "PUT", "/api/settings/ai", `{`+step+`}`)) {
		t.Error("a request without the key removed it")
	}
	if set(e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":null,`+step+`}`)) {
		t.Error("null did not remove the key")
	}
	if e.do(e.f.Alex, "PUT", "/api/settings/ai", `{"anthropic_key":"  ",`+step+`}`).Code != 400 {
		t.Error("an empty key was accepted")
	}
}

func TestAIKeyTestAndModelsUseTheSavedKeyAndReportFailures(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-good","openai_key":"sk-good"}`)
	// A saved key that has stopped working since.
	if err := e.deps.Secrets.Set(t.Context(), providers["openai"].secret, providers["openai"].host, badKey); err != nil {
		t.Fatal(err)
	}
	var res struct {
		OK      bool
		Message string
	}
	for provider, want := range map[string]bool{"anthropic": true, "openai": false} {
		if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"`+provider+`"}`)), &res); err != nil {
			t.Fatal(err)
		}
		if res.OK != want || res.Message == "" || strings.Contains(res.Message, badKey) {
			t.Errorf("%s test: %+v, want ok=%v", provider, res, want)
		}
	}
	var ms struct{ Models []struct{ ID string } }
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/ai/models?provider=anthropic", "")), &ms); err != nil || len(ms.Models) == 0 {
		t.Fatalf("models: %+v %v", ms, err)
	}
	if rec := e.do(e.f.Alex, "GET", "/api/ai/models?provider=openai", ""); rec.Code != 502 || strings.Contains(rec.Body.String(), badKey) {
		t.Errorf("models with a key that stopped working: %d %s", rec.Code, rec.Body.String())
	}
	if e.do(e.f.Alex, "GET", "/api/ai/models?provider=nobody", "").Code != 400 {
		t.Error("an unknown provider was accepted")
	}
}

func TestLastAdminGuardIsSurfacedAs409(t *testing.T) {
	e := newSettingsEnv(t)
	alex := "/api/users/" + itoa(e.f.Alex)
	// Alex owns documents, so the only admin is refused before anything changes.
	if rec := e.do(e.f.Alex, "DELETE", alex, ""); rec.Code != 409 || !strings.Contains(rec.Body.String(), "no enabled user") {
		t.Errorf("deleting the only admin: %d %s", rec.Code, rec.Body.String())
	}
	gs := e.ok(t, 200, "GET", "/api/groups", "")
	var groups struct{ Groups []struct{ ID int64 } }
	if err := json.Unmarshal([]byte(gs), &groups); err != nil {
		t.Fatal(err)
	}
	adminGroup := "/api/groups/" + itoa(groups.Groups[0].ID)
	if rec := e.do(e.f.Alex, "PATCH", adminGroup, `{"name":"Alex group","perms":["view"],"all_collections":false,"collection_ids":[]}`); rec.Code != 409 {
		t.Errorf("stripping the admin permissions: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(e.f.Alex, "DELETE", adminGroup, ""); rec.Code != 409 {
		t.Errorf("deleting the admin group: %d", rec.Code)
	}
	if rec := e.do(e.f.Alex, "PATCH", alex, `{"name":"Alex","email":"alex@example.com","group_ids":[]}`); rec.Code != 409 {
		t.Errorf("removing the only admin from every group: %d", rec.Code)
	}
	if u, err := e.f.Auth.GetUser(context.Background(), e.f.Alex); err != nil || len(u.GroupIDs) == 0 {
		t.Errorf("the guard did not roll back: %+v %v", u, err)
	}
}

func TestUsersGroupsAndInvites(t *testing.T) {
	e := newSettingsEnv(t)
	e.f.Settings.Put(context.Background(), "public_url", "https://archive.example")
	g := e.ok(t, 201, "POST", "/api/groups", `{"name":"Helpers","perms":["view","upload"],"all_collections":false,"collection_ids":[`+itoa(e.f.AlexCol)+`]}`)
	var grp struct {
		ID          int64
		Perms       []string
		Collections []struct{ Name string }
	}
	if err := json.Unmarshal([]byte(g), &grp); err != nil || len(grp.Perms) != 2 || grp.Collections[0].Name != alexCol {
		t.Fatalf("group: %s %v", g, err)
	}
	if e.do(e.f.Alex, "POST", "/api/groups", `{"name":"helpers","perms":[]}`).Code != 409 {
		t.Error("a duplicate group name was accepted")
	}
	if e.do(e.f.Alex, "POST", "/api/groups", `{"name":"X","perms":["fly"]}`).Code != 400 {
		t.Error("an unknown permission was accepted")
	}
	u := e.ok(t, 201, "POST", "/api/users", `{"name":"Mia","email":"mia@example.com","group_ids":[`+itoa(grp.ID)+`]}`)
	var mu struct {
		ID      int64
		Initial string `json:"initials"`
		Signin  string
		Invited bool
		Groups  []struct{ Name string }
	}
	if err := json.Unmarshal([]byte(u), &mu); err != nil || mu.Initial != "M" || mu.Signin != "none" || !mu.Invited || mu.Groups[0].Name != "Helpers" {
		t.Fatalf("user: %s %v", u, err)
	}
	if e.do(e.f.Alex, "POST", "/api/users", `{"name":"Mia","email":"MIA@example.com"}`).Code != 409 {
		t.Error("a duplicate email was accepted")
	}
	if e.do(e.f.Alex, "PATCH", "/api/users/"+itoa(mu.ID), `{"name":"Mia","email":"other@example.com","group_ids":[]}`).Code != 400 {
		t.Error("an email change was silently accepted")
	}
	if e.do(e.f.Alex, "PATCH", "/api/users/"+itoa(mu.ID), `{"name":"Mia","email":"mia@example.com","group_ids":[999]}`).Code != 400 {
		t.Error("an unknown group was accepted")
	}
	var link struct{ URL string }
	inv := e.ok(t, 201, "POST", "/api/invites", `{"name":"Newt","email":"new@example.com","group_ids":[`+itoa(grp.ID)+`]}`)
	if err := json.Unmarshal([]byte(inv), &link); err != nil || !strings.HasPrefix(link.URL, "https://archive.example/#/invite/") {
		t.Fatalf("invite: %s %v", inv, err)
	}
	tok := strings.TrimPrefix(link.URL, "https://archive.example/#/invite/")
	if email, err := e.f.Auth.InviteEmail(context.Background(), tok); err != nil || email != "new@example.com" {
		t.Errorf("the invite link does not work: %q %v", email, err)
	}
	if e.do(e.f.Alex, "POST", "/api/invites", `{"name":"Mia","email":"mia@example.com"}`).Code != 409 {
		t.Error("invited an existing user")
	}
	e.ok(t, 201, "POST", "/api/users/"+itoa(mu.ID)+"/passkey-link", "")
	e.ok(t, 204, "DELETE", "/api/users/"+itoa(mu.ID), "")
	if e.do(e.f.Alex, "DELETE", "/api/users/"+itoa(mu.ID), "").Code != 404 {
		t.Error("deleting a missing user was not a 404")
	}
}

func TestTaxonomyRenameMergeDeleteWithImpact(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	ctx := context.Background()
	var a, b int64
	if err := e.f.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		if a, err = taxonomy.Upsert(ctx, tx, "tag", "Energy"); err != nil {
			return err
		}
		b, err = taxonomy.Upsert(ctx, tx, "tag", "Utilities")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	base := "/api/taxonomy/tag/"
	var im struct {
		Name    string
		Samples []string
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", base+itoa(a)+"/impact", "")), &im); err != nil || im.Name != "Energy" || im.Samples == nil {
		t.Fatalf("impact: %+v %v", im, err)
	}
	if rec := e.do(e.f.Alex, "POST", base+itoa(a)+"/rename", `{"name":"utilities"}`); rec.Code != 409 {
		t.Errorf("renaming onto an existing name: %d %s", rec.Code, rec.Body)
	}
	var v struct {
		ID   int64
		Name string
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", base+itoa(a)+"/rename", `{"name":"Power"}`)), &v); err != nil || v.Name != "Power" || v.ID != a {
		t.Fatalf("rename: %+v %v", v, err)
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", base+itoa(a)+"/merge", `{"into_id":`+itoa(b)+`}`)), &v); err != nil || v.ID != b {
		t.Fatalf("merge: %+v %v", v, err)
	}
	if e.do(e.f.Alex, "POST", base+itoa(b)+"/merge", `{"into_id":`+itoa(b)+`}`).Code != 400 {
		t.Error("merged a value into itself")
	}
	e.ok(t, 204, "DELETE", base+itoa(b), "")
	if e.do(e.f.Alex, "GET", base+itoa(b)+"/impact", "").Code != 404 {
		t.Error("a deleted value still has an impact")
	}
	if e.do(e.f.Alex, "GET", "/api/taxonomy/colour", "").Code != 404 {
		t.Error("an unknown kind was not a 404")
	}
}

func TestMailSettingsRoundTripAndPasswordIsReplaceOnly(t *testing.T) {
	e := newSettingsEnv(t)
	grantEverything(t, e.f, e.f.Alex)
	put := func(pw string) string {
		return e.ok(t, 200, "PUT", "/api/settings/mail", `{"server":"mail.example.net","port":143,"login":"a@example.net"`+pw+`,"accept_for":"In@Archive.example, other@archive.example","read_folder":"INBOX","processed_folder":"Done","require_authenticated_sender":false,"trusted_authserv_id":"mx.example.net","senders":[{"address":"Alex@Example.com","user_id":`+itoa(e.f.Alex)+`}]}`)
	}
	var m struct {
		Port      int
		AcceptFor string `json:"accept_for"`
		Require   bool   `json:"require_authenticated_sender"`
		Password  struct{ Set bool }
		Senders   []struct{ Address string }
	}
	if err := json.Unmarshal([]byte(put(`,"password":"pw1"`)), &m); err != nil || !m.Password.Set || m.Require || m.AcceptFor != "in@archive.example, other@archive.example" || m.Senders[0].Address != "alex@example.com" {
		t.Fatalf("saved mail settings: %+v %v", m, err)
	}
	cfg, _ := e.f.Settings.Mail(context.Background())
	if cfg.Security != "starttls" || cfg.RequireAuthenticated || len(cfg.AcceptAddresses) != 2 {
		t.Errorf("stored settings: %+v", cfg)
	}
	if err := json.Unmarshal([]byte(put("")), &m); err != nil || !m.Password.Set {
		t.Errorf("an absent password was dropped: %+v", m)
	}
	if err := json.Unmarshal([]byte(put(`,"password":null`)), &m); err != nil || m.Password.Set {
		t.Errorf("a null password was kept: %+v", m)
	}
	if e.do(e.f.Alex, "PUT", "/api/settings/mail", `{"server":"x","accept_for":"nonsense","senders":[]}`).Code != 400 {
		t.Error("a bad accept address was accepted")
	}
	if e.do(e.f.Alex, "PUT", "/api/settings/mail", `{"server":"x","accept_for":"a@example.com","senders":[{"address":"b@example.com","user_id":9999}]}`).Code != 400 {
		t.Error("a sender for an unknown user was accepted")
	}
}

func TestChangingTheMailHostDropsTheSavedPassword(t *testing.T) {
	e := newSettingsEnv(t)
	body := func(host, pw string) string {
		return `{"server":"` + host + `","port":993,"login":"a","accept_for":"in@example.com"` + pw + `,"senders":[]}`
	}
	e.ok(t, 200, "PUT", "/api/settings/mail", body("mail.example.net", `,"password":"pw"`))
	out := e.ok(t, 200, "PUT", "/api/settings/mail", body("evil.example.org", ""))
	if strings.Contains(out, `"password":{"set":true`) {
		t.Errorf("the password followed the account to another host: %s", out)
	}
}

func TestMailTestReportsTheOutcome(t *testing.T) {
	e := newSettingsEnv(t)
	var r struct {
		OK      bool
		Message string
	}
	e.mail.testErr = errors.New("login: refused")
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", "/api/settings/mail/test", "")), &r); err != nil || r.OK || r.Message != "login: refused" {
		t.Errorf("failed test: %+v %v", r, err)
	}
	e.mail.testErr = nil
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", "/api/settings/mail/test", "")), &r); err != nil || !r.OK {
		t.Errorf("good test: %+v %v", r, err)
	}
}

func TestRulesAndCollectionRulesAreReplacedInOrder(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	var rules struct {
		Builtin []struct {
			ID      string
			Enabled bool
		}
		Own []string
		Max int
	}
	first := e.ok(t, 200, "GET", "/api/rules", "")
	if err := json.Unmarshal([]byte(first), &rules); err != nil || len(rules.Builtin) == 0 || !rules.Builtin[0].Enabled {
		t.Fatalf("rules: %s %v", first, err)
	}
	id := rules.Builtin[0].ID
	e.ok(t, 200, "PUT", "/api/rules", `{"builtin":[{"id":"`+id+`","enabled":false}],"own":[" B rule ","","A rule"]}`)
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/rules", "")), &rules); err != nil || rules.Builtin[0].Enabled || strings.Join(rules.Own, "|") != "B rule|A rule" {
		t.Errorf("saved rules: %+v %v", rules, err)
	}
	if e.do(e.f.Alex, "PUT", "/api/rules", `{"builtin":[{"id":"no-such","enabled":false}],"own":[]}`).Code != 400 {
		t.Error("toggled an unknown built-in")
	}
	many := strings.TrimSuffix(strings.Repeat(`"x",`, rules.Max+1), ",")
	if e.do(e.f.Alex, "PUT", "/api/rules", `{"own":[`+many+`]}`).Code != 400 {
		t.Error("more than the maximum own rules were accepted")
	}

	body := `{"rules":[{"kind":"uploader","user_id":` + itoa(e.f.Sam) + `,"collection_id":` + itoa(e.f.SamCol) + `},{"kind":"ai","value":"Payslips are private","collection_id":` + itoa(e.f.AlexCol) + `}]}`
	var cr struct {
		Rules []struct {
			Kind string
			User *struct{ Name string }
		}
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "PUT", "/api/collection-rules", body)), &cr); err != nil || len(cr.Rules) != 2 || cr.Rules[0].Kind != "uploader" || cr.Rules[0].User.Name != "Sam" || cr.Rules[1].Kind != "ai" {
		t.Fatalf("collection rules: %+v %v", cr, err)
	}
	for _, bad := range []string{
		`{"rules":[{"kind":"nope","value":"x","collection_id":1}]}`,
		`{"rules":[{"kind":"ai","value":"","collection_id":` + itoa(e.f.AlexCol) + `}]}`,
		`{"rules":[{"kind":"ai","value":"x","collection_id":9999}]}`,
		`{"rules":[{"kind":"uploader","user_id":9999,"collection_id":` + itoa(e.f.AlexCol) + `}]}`,
	} {
		if e.do(e.f.Alex, "PUT", "/api/collection-rules", bad).Code != 400 {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestCollectionsPutCreatesRenamesAndRefusesToDropOneWithDocuments(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	other := e.f.SamCol
	// Alex's collection holds a document, so leaving it out is refused.
	body := `{"collections":[{"id":` + itoa(other) + `,"name":"Sam only"}],"default_id":` + itoa(other) + `}`
	if rec := e.do(e.f.Alex, "PUT", "/api/collections", body); rec.Code != 409 {
		t.Fatalf("dropping a collection with documents: %d %s", rec.Code, rec.Body)
	}
	body = `{"collections":[{"id":` + itoa(e.f.AlexCol) + `,"name":"Alex home"},{"id":` + itoa(other) + `,"name":"Alex household"},{"name":"Archive"}],"default_id":` + itoa(other) + `}`
	var cs struct {
		DefaultID   int64 `json:"default_id"`
		Collections []struct {
			ID        int64
			Name      string
			Documents int
			SeenBy    []string `json:"seen_by"`
		}
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "PUT", "/api/collections", body)), &cs); err != nil || len(cs.Collections) != 3 || cs.DefaultID != other {
		t.Fatalf("collections: %+v %v", cs, err)
	}
	names := map[string]bool{}
	for _, c := range cs.Collections {
		names[c.Name] = true
		if c.ID == e.f.AlexCol && (c.Documents != 1 || len(c.SeenBy) == 0) {
			t.Errorf("admin detail missing: %+v", c)
		}
	}
	if !names["Alex home"] || !names["Alex household"] || !names["Archive"] {
		t.Errorf("names after a swap and a create: %v", names)
	}
	if e.do(e.f.Alex, "PUT", "/api/collections", `{"collections":[{"id":`+itoa(other)+`,"name":"x"}],"default_id":12345}`).Code != 400 {
		t.Error("a default outside the list was accepted")
	}
	// A person without manage_settings sees only their own collections, without detail.
	var mine struct{ Collections []struct{ Name string } }
	if err := json.Unmarshal(e.do(e.f.Sam, "GET", "/api/collections", "").Body.Bytes(), &mine); err != nil || len(mine.Collections) != 1 || mine.Collections[0].Name != "Alex household" {
		t.Errorf("Sam's collection list: %+v %v", mine, err)
	}
}

func TestConnectorListsAndRevokesClients(t *testing.T) {
	e := newSettingsEnv(t)
	e.f.Settings.Put(context.Background(), "public_url", "https://archive.example/")
	e.claude.clients = []oauth.Client{{ID: 7, UserID: e.f.Sam, Since: 1700000000}}
	var c struct {
		URL     string
		Clients []struct {
			ID   int64
			User struct{ Name string }
		}
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/connector", "")), &c); err != nil || c.URL != "https://archive.example/mcp" || c.Clients[0].User.Name != "Sam" {
		t.Fatalf("connector: %+v %v", c, err)
	}
	e.ok(t, 204, "DELETE", "/api/connector/clients/7", "")
	if len(e.claude.revoked) != 1 || e.claude.revoked[0] != 7 {
		t.Errorf("revoked: %v", e.claude.revoked)
	}
	if e.do(e.f.Alex, "DELETE", "/api/connector/clients/8", "").Code != 404 {
		t.Error("revoking an unknown client was not a 404")
	}
}

func TestSigninModeMapsAndSwitchingSignsOthersOut(t *testing.T) {
	e, token := lockEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	for _, bad := range []string{
		`{"mode":"sso","gateway":{"team_name":"not a host","audiences":["aud"]}}`,
		`{"mode":"sso","gateway":{"team_name":"team.cloudflareaccess.com","audiences":[]}}`,
		`{"mode":"magic"}`,
	} {
		if e.do(e.f.Alex, "PUT", "/api/settings/signin", bad).Code != 400 {
			t.Errorf("accepted %s", bad)
		}
	}
	if cfg, _ := e.f.Settings.SignIn(ctx); cfg.Mode != "direct" {
		t.Fatalf("a refused change was saved: %+v", cfg)
	}
	code, out := e.call(e.f.AlexCookie, token("alex@example.com", "web-aud"), "PUT", "/api/settings/signin", `{"mode":"sso","gateway":{"team_name":"team.cloudflareaccess.com","audiences":["web-aud","mcp-aud"]}}`)
	if code != 200 {
		t.Fatalf("switching: %d %s", code, out)
	}
	if !strings.Contains(out, `"mode":"sso"`) || !strings.Contains(out, "mcp-aud") {
		t.Errorf("signin: %s", out)
	}
	if cfg, _ := e.f.Settings.SignIn(ctx); cfg.Mode != "cloudflare" || cfg.WebAudience != "web-aud" || cfg.MCPAudience != "mcp-aud" {
		t.Errorf("stored: %+v", cfg)
	}
	if _, err := e.f.Auth.LookupSession(ctx, e.f.SamCookie.Value); err == nil {
		t.Error("Sam stayed signed in after the mode changed")
	}
	if _, err := e.f.Auth.LookupSession(ctx, e.f.AlexCookie.Value); err != nil {
		t.Errorf("the admin who changed the mode was signed out: %v", err)
	}
}
