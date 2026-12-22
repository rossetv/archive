package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

func groupsAs(t *testing.T, e *settingsEnv, user int64) (api.GroupsResponse, string) {
	t.Helper()
	rec := e.do(user, "GET", "/api/groups", "")
	var out api.GroupsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
		t.Fatalf("groups: %d %s", rec.Code, rec.Body)
	}
	return out, rec.Body.String()
}

func ids(refs []api.Ref) (out []int64) {
	for _, r := range refs {
		out = append(out, r.ID)
	}
	return out
}

func TestGroupsNameOnlyTheCollectionsTheCallerMaySee(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	managers, err := e.f.Auth.CreateGroup(ctx, auth.Group{Name: "Managers", Perms: authz.ManageUsers, Collections: []int64{e.f.SamCol}})
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.f.Auth.GetUser(ctx, e.f.Sam)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.SetUserGroups(ctx, e.f.Sam, append(u.GroupIDs, managers)); err != nil {
		t.Fatal(err)
	}

	limited, body := groupsAs(t, e, e.f.Sam)
	if strings.Contains(body, alexCol) {
		t.Errorf("a collection Sam cannot see is named: %s", body)
	}
	if got := ids(limited.Collections); !slices.Equal(got, []int64{e.f.SamCol}) {
		t.Errorf("offered to Sam: %v", got)
	}
}

func TestAGroupWithPeopleInItIsNotDeleted(t *testing.T) {
	e := newSettingsEnv(t)
	g := inviteGroup(t, e, "Helpers")
	id, err := e.f.Auth.AddUser(context.Background(), "robin@example.com", "Robin", []int64{g})
	if err != nil {
		t.Fatal(err)
	}
	e.ok(t, 409, "DELETE", "/api/groups/"+itoa(g), "")
	u, err := e.f.Auth.GetUser(context.Background(), id)
	if err != nil || !slices.Equal(u.GroupIDs, []int64{g}) {
		t.Fatalf("robin left the group: %v %v", u.GroupIDs, err)
	}
	e.ok(t, 200, "PATCH", "/api/users/"+itoa(id), `{"version":"`+personVersion("Robin", u.GroupIDs)+`","name":"Robin","group_ids":[]}`)
	e.ok(t, 204, "DELETE", "/api/groups/"+itoa(g), "")
}

func TestAPersonNeedsAName(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 400, "POST", "/api/users", `{"name":" ","email":"robin@example.com","group_ids":[]}`)
	e.ok(t, 400, "POST", "/api/invites", `{"name":"","email":"robin@example.com","group_ids":[]}`)
	e.ok(t, 400, "PATCH", "/api/users/"+itoa(e.f.Sam), `{"name":"  ","group_ids":[]}`)
}

func TestRemovingAPersonDropsTheRulesAboutTheirUploads(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	id, err := e.f.Auth.AddUser(ctx, "robin@example.com", "Robin", nil)
	if err != nil {
		t.Fatal(err)
	}
	rule := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'brought_by', ?, ?)`, itoa(id), e.f.AlexCol)
		return err
	}
	if err := e.f.DB.Write(ctx, rule); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 204, "DELETE", "/api/users/"+itoa(id), "")
	var rules int
	if err := e.f.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM collection_rules`).Scan(&rules); err != nil {
		t.Fatal(err)
	}
	if rules != 0 {
		t.Fatalf("%d rules still name the removed person", rules)
	}
}

// Behind a gateway nobody has a passkey or password, so only having signed in tells a person from an invite.
func TestBehindAGatewaySomeoneWhoSignedInIsNotAnInvite(t *testing.T) {
	verifier := claimsVerifier(func(tok string) cfaccess.Claims {
		return cfaccess.Claims{Email: tok, Subject: tok, IssuedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	})
	e := newFixEnv(t, nil, verifier)
	ctx := context.Background()
	if err := e.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: "acme.cloudflareaccess.com", WebAudience: "aud"}); err != nil {
		t.Fatal(err)
	}
	robin, err := e.Auth.AddUser(ctx, "robin@example.com", "Robin", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Older than Robin's account, so not Robin's.
	if _, err := e.DB.W.Exec(`INSERT INTO security_log (at, user_id, kind) VALUES (1, ?, ?)`, robin, seclog.SignIn); err != nil {
		t.Fatal(err)
	}
	get := func(email, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set(cfaccess.Header, email)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		return rec
	}
	get("sam@example.com", "/api/me")
	var got api.UsersResponse
	authDecodeInto(t, get("alex@example.com", "/api/users"), &got)
	invited := map[string]bool{}
	for _, u := range got.Users {
		invited[u.Email] = u.Invited
	}
	want := map[string]bool{"alex@example.com": false, "sam@example.com": false, "robin@example.com": true}
	if !maps.Equal(invited, want) {
		t.Errorf("invited = %v, want %v", invited, want)
	}
	// The log is cleared in time; having been here is not forgotten.
	if _, err := e.DB.W.Exec(`DELETE FROM security_log`); err != nil {
		t.Fatal(err)
	}
	got = api.UsersResponse{}
	authDecodeInto(t, get("alex@example.com", "/api/users"), &got)
	for _, u := range got.Users {
		if u.Email == "sam@example.com" && (u.Invited || u.LastSeenAt == "") {
			t.Errorf("with the log gone: invited %v, last seen %q", u.Invited, u.LastSeenAt)
		}
	}

	// Reading again soon after writes nothing.
	if _, err := e.DB.W.Exec(`UPDATE users SET last_seen_at = 1 WHERE email = 'sam@example.com'`); err != nil {
		t.Fatal(err)
	}
	get("sam@example.com", "/api/me")
	var at int64
	if err := e.DB.R.QueryRowContext(ctx, `SELECT last_seen_at FROM users WHERE email = 'sam@example.com'`).Scan(&at); err != nil || at != 1 {
		t.Errorf("written again within the hour: %d, %v", at, err)
	}
}

func TestTheOverviewCountsNobodyBehindAGatewayAsAnInviteWaiting(t *testing.T) {
	e, _ := lockEnv(t)
	ctx := context.Background()
	if err := e.f.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web-aud"}); err != nil {
		t.Fatal(err)
	}
	// Sam has neither a passkey nor a password, and has never come.
	rec := httptest.NewRecorder()
	(&settingsAPI{e.deps}).health(rec, httptest.NewRequest("GET", "/api/health", nil))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "waiting") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestAPeopleManagerIsToldWhichMailAddressesAndInvitesHangOnAPerson(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	if _, err := e.f.DB.W.Exec(`INSERT INTO mail_senders (address, user_id) VALUES ('sam.work@example.com', ?)`, e.f.Sam); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 201, "POST", "/api/invites", `{"name":"Robin","email":"robin@example.com"}`)
	sendersOfSam := func(as int64) []string {
		var got api.UsersResponse
		authDecodeInto(t, e.do(as, "GET", "/api/users", ""), &got)
		for _, u := range got.Users {
			if u.ID == e.f.Sam {
				return u.Senders
			}
		}
		t.Fatal("Sam is not listed")
		return nil
	}
	if got := sendersOfSam(e.f.Alex); !slices.Equal(got, []string{"sam.work@example.com"}) {
		t.Errorf("senders: %v", got)
	}
	if got := readAs[api.InvitesResponse](t, e, "/api/invites").Invites; len(got) != 1 || got[0].By != e.f.Alex {
		t.Errorf("invites: %+v", got)
	}
	// The allow list is a settings page: managing people alone does not show it.
	managers, err := e.f.Auth.CreateGroup(context.Background(), auth.Group{Name: "Managers", Perms: authz.ManageUsers})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.SetUserGroups(context.Background(), e.f.Sam, []int64{managers}); err != nil {
		t.Fatal(err)
	}
	if got := sendersOfSam(e.f.Sam); got != nil {
		t.Errorf("told without settings: %v", got)
	}
}
