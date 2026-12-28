package web

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

func inviteGroup(t *testing.T, e *settingsEnv, name string) int64 {
	t.Helper()
	id, err := e.f.Auth.CreateGroup(context.Background(), auth.Group{Name: name, Perms: authz.View, Collections: []int64{e.f.AlexCol}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// inviteToken sends an invite request and returns the token in the link it answers with.
func inviteToken(t *testing.T, e *settingsEnv, path, body string) string {
	t.Helper()
	var l api.LinkResponse
	if err := json.Unmarshal([]byte(e.ok(t, 201, "POST", path, body)), &l); err != nil {
		t.Fatal(err)
	}
	return l.URL[strings.LastIndex(l.URL, "/")+1:]
}

func pendingInvites(t *testing.T, e *settingsEnv) []api.Invite {
	t.Helper()
	var out api.InvitesResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/invites", "")), &out); err != nil {
		t.Fatal(err)
	}
	return out.Invites
}

func TestInvitesAreListedRenewedAndCancelled(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	g := inviteGroup(t, e, "Helpers")
	old := inviteToken(t, e, "/api/invites", `{"name":"Robin","email":"robin@example.com","group_ids":[`+itoa(g)+`]}`)

	list := pendingInvites(t, e)
	if len(list) != 1 || list[0].Name != "Robin" || list[0].Email != "robin@example.com" || list[0].ExpiresAt == "" ||
		!slices.Equal(list[0].Groups, []api.Ref{{ID: g, Name: "Helpers"}}) {
		t.Fatalf("list: %+v", list)
	}

	renewed := inviteToken(t, e, "/api/invites/"+itoa(list[0].ID)+"/renew", "")
	if _, err := e.f.Auth.InviteEmail(ctx, old); err == nil {
		t.Error("the renewed invite's old link still works")
	}
	if email, name, err := e.f.Auth.InviteWho(ctx, renewed); err != nil || email != "robin@example.com" || name != "Robin" {
		t.Errorf("new link: %q %q %v", email, name, err)
	}

	list = pendingInvites(t, e)
	if len(list) != 1 {
		t.Fatalf("after renewing: %+v", list)
	}
	e.ok(t, 204, "DELETE", "/api/invites/"+itoa(list[0].ID), "")
	if _, err := e.f.Auth.InviteEmail(ctx, renewed); err == nil {
		t.Error("a cancelled invite still works")
	}
	if got := pendingInvites(t, e); len(got) != 0 {
		t.Errorf("after cancelling: %+v", got)
	}
	e.ok(t, 404, "DELETE", "/api/invites/"+itoa(list[0].ID), "")
	e.ok(t, 404, "POST", "/api/invites/"+itoa(list[0].ID)+"/renew", "")
}

func TestASecondInviteForAnAddressVoidsTheFirst(t *testing.T) {
	e := newSettingsEnv(t)
	first := inviteToken(t, e, "/api/invites", `{"name":"Robin","email":"robin@example.com"}`)
	second := inviteToken(t, e, "/api/invites", `{"name":"Robin","email":"Robin@Example.com"}`)
	if _, err := e.f.Auth.InviteEmail(context.Background(), first); err == nil {
		t.Error("the first link still works")
	}
	if _, err := e.f.Auth.InviteEmail(context.Background(), second); err != nil {
		t.Error(err)
	}
	if got := pendingInvites(t, e); len(got) != 1 {
		t.Errorf("pending: %+v", got)
	}
}

func TestAnInviteNamingAMissingGroupCanStillBeAccepted(t *testing.T) {
	e := newSettingsEnv(t)
	ctx := context.Background()
	tok, err := e.f.Auth.IssueInvite(ctx, "robin@example.com", []int64{999}, inviteTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.f.Auth.AcceptInvite(ctx, tok, "Robin"); err != nil {
		t.Fatal(err)
	}
}

func TestPeopleLogEntriesNameWhoAndWhatAtTheTime(t *testing.T) {
	e := newSettingsEnv(t)
	g := inviteGroup(t, e, "Helpers")
	var u api.ManagedUser
	if err := json.Unmarshal([]byte(e.ok(t, 201, "POST", "/api/users", `{"name":"Robin","email":"robin@example.com"}`)), &u); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 200, "PATCH", "/api/users/"+itoa(u.ID), `{"name":"Robyn","group_ids":[]}`)
	e.ok(t, 201, "POST", "/api/users/"+itoa(u.ID)+"/passkey-link", "")
	e.ok(t, 204, "DELETE", "/api/users/"+itoa(u.ID), "")
	e.ok(t, 201, "POST", "/api/invites", `{"name":"Sasha","email":"sasha@example.com"}`)
	e.ok(t, 204, "DELETE", "/api/invites/"+itoa(pendingInvites(t, e)[0].ID), "")
	e.ok(t, 200, "PATCH", "/api/groups/"+itoa(g), `{"version":"`+groupVersionNow(t, e, g)+`","name":"Aides","perms":["view"],"collection_ids":[]}`)
	e.ok(t, 204, "DELETE", "/api/groups/"+itoa(g), "")

	entries, _, err := e.deps.Log.List(context.Background(), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][3]any{}
	for _, en := range entries {
		a, _ := en.Detail["action"].(string)
		got[a] = [3]any{en.Detail["name"], en.Detail["from"], en.Detail["email"]}
	}
	for action, want := range map[string][3]any{
		"created":          {"Robin", nil, "robin@example.com"},
		"updated":          {"Robyn", "Robin", "robin@example.com"},
		"passkey_link":     {"Robyn", nil, "robin@example.com"},
		"deleted":          {"Robyn", nil, "robin@example.com"},
		"invited":          {"Sasha", nil, "sasha@example.com"},
		"invite_cancelled": {"Sasha", nil, "sasha@example.com"},
		"group_updated":    {"Aides", "Helpers", nil},
		"group_deleted":    {"Aides", nil, nil},
	} {
		if got[action] != want {
			t.Errorf("%s: %v, want %v", action, got[action], want)
		}
	}
}

// makeOwner gives Alex every permission and every collection.
func makeOwner(t *testing.T, e *settingsEnv) {
	t.Helper()
	ctx := context.Background()
	g, err := e.f.Auth.CreateGroup(ctx, auth.Group{Name: "Owners", Perms: everyPerm, AllCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.f.Auth.GetUser(ctx, e.f.Alex)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.SetUserGroups(ctx, e.f.Alex, append(u.GroupIDs, g)); err != nil {
		t.Fatal(err)
	}
}

func TestAChangeSaysHowManyInvitesItEnded(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	g := inviteGroup(t, e, "Helpers")
	if _, err := e.f.Auth.IssueInvite(ctx, "robin@example.com", []int64{g}, inviteTTL); err != nil {
		t.Fatal(err)
	}
	got := e.ok(t, 200, "PATCH", "/api/groups/"+itoa(g), `{"version":"`+groupVersionNow(t, e, g)+`","name":"Helpers","perms":["view","edit"],"collection_ids":[]}`)
	if !strings.Contains(got, `"invites_ended":1`) {
		t.Errorf("growing the group: %s", got)
	}
	managers, err := e.f.Auth.CreateGroup(ctx, auth.Group{Name: "Managers", Perms: authz.ManageUsers})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.SetUserGroups(ctx, e.f.Sam, []int64{managers}); err != nil {
		t.Fatal(err)
	}
	maker := func(v auth.View) error { v.MadeBy(e.f.Sam, 0); return nil }
	if _, err := e.f.Auth.IssueNamedInvite(ctx, "", "kim@example.com", nil, inviteTTL, maker); err != nil {
		t.Fatal(err)
	}
	got = e.ok(t, 200, "DELETE", "/api/users/"+itoa(e.f.Sam), "")
	if !strings.Contains(got, `"invites_ended":1`) {
		t.Errorf("removing the maker: %s", got)
	}
}

// Nobody can change an email later, and one with no ending reaches nobody.
func TestAnInviteOrNewPersonWithAMistypedEmailIsRefused(t *testing.T) {
	e := newSettingsEnv(t)
	for _, email := range []string{"robin@mailserver", "robin@example.", "robin@.com", "nope", "Robin <robin@example.com>", "<robin@example.com>"} {
		for _, path := range []string{"/api/invites", "/api/users"} {
			e.ok(t, 400, "POST", path, `{"name":"Robin","email":"`+email+`","group_ids":[]}`)
		}
	}
	e.ok(t, 201, "POST", "/api/invites", `{"name":"Robin","email":"robin@example.com","group_ids":[]}`)
}

func TestAPersonWithAnOddEmailCanStillBeEdited(t *testing.T) {
	e := newSettingsEnv(t)
	id, err := e.f.Auth.AddUser(context.Background(), "robin@mailserver", "Robin", nil)
	if err != nil {
		t.Fatal(err)
	}
	e.ok(t, 200, "PATCH", "/api/users/"+itoa(id), `{"name":"Robin Hale","email":"robin@mailserver","group_ids":[]}`)
}

func TestAGroupMadeForAnInviteGoesOnlyWhileItIsNothingElse(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	made := func(name string) int64 {
		return idOf(t, e.ok(t, 201, "POST", "/api/groups", `{"name":"`+name+`","perms":["view"],"collection_ids":[],"for_invite":true}`))
	}
	invite := func(who string, g int64) string {
		return inviteToken(t, e, "/api/invites", `{"name":"`+who+`","email":"`+who+`@example.com","group_ids":[`+itoa(g)+`]}`)
	}
	person := func(who string, g int64) int64 {
		return idOf(t, e.ok(t, 201, "POST", "/api/users", `{"name":"`+who+`","email":"`+who+`@example.com","group_ids":[`+itoa(g)+`]}`))
	}
	cancelAll := func() {
		for _, in := range pendingInvites(t, e) {
			e.ok(t, 204, "DELETE", "/api/invites/"+itoa(in.ID), "")
		}
	}
	there := func(id int64) bool {
		gs, err := e.f.Auth.ListGroups(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(gs, func(g auth.Group) bool { return g.ID == id })
	}
	edited, given, joined, again := made("Edited"), made("Given"), made("Joined"), made("Again")
	invite("robin", edited)
	e.ok(t, 200, "PATCH", "/api/groups/"+itoa(edited), `{"version":"`+groupVersionNow(t, e, edited)+`","name":"Helpers","perms":["view","edit"],"collection_ids":[]}`)
	invite("noor", given)
	e.ok(t, 204, "DELETE", "/api/users/"+itoa(person("casey", given)), "")
	invite("max", again)
	invite("max", again)
	tok := invite("jo", joined)
	jo, _, err := e.f.Auth.AcceptInvite(context.Background(), tok, "Jo")
	if err != nil {
		t.Fatal(err)
	}
	e.ok(t, 200, "PATCH", "/api/users/"+itoa(jo), `{"name":"Joanna","group_ids":[`+itoa(joined)+`]}`)
	cancelAll()
	for name, id := range map[string]int64{"edited by an admin": edited, "given to another person": given, "joined": joined} {
		if !there(id) {
			t.Errorf("the group %s is gone", name)
		}
	}
	if there(again) {
		t.Error("the group of a cancelled invite that was sent twice is still there")
	}
	e.do(e.f.Alex, "DELETE", "/api/users/"+itoa(jo), "")
	if there(joined) {
		t.Error("the group made for Jo's invite is still there after Jo was removed")
	}
}

func TestAnUnusedGroupMadeForAnInviteIsRemovedByItself(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	group := func(name, forInvite string) int64 {
		return idOf(t, e.ok(t, 201, "POST", "/api/groups", `{"name":"`+name+`","perms":["view"],"collection_ids":[],"for_invite":`+forInvite+`}`))
	}
	there := func(id int64) bool {
		gs, err := e.f.Auth.ListGroups(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(gs, func(g auth.Group) bool { return g.ID == id })
	}
	moved, other := group("Moved on", "true"), group("Elsewhere", "false")
	tok := inviteToken(t, e, "/api/invites", `{"name":"Jo","email":"jo@example.com","group_ids":[`+itoa(moved)+`]}`)
	jo, _, err := e.f.Auth.AcceptInvite(ctx, tok, "Jo")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.EditUser(ctx, jo, "Jo", []int64{other}); err != nil {
		t.Fatal(err)
	}
	if there(moved) {
		t.Error("the group made for Jo's invite stayed after Jo was moved to another")
	}

	unsent, byHand, renamed, waiting := group("Never sent", "true"), group("Made by hand", "false"), group("Renamed since", "true"), group("Waiting", "true")
	e.ok(t, 200, "PATCH", "/api/groups/"+itoa(renamed), `{"version":"`+groupVersionNow(t, e, renamed)+`","name":"Kept","perms":["view"],"collection_ids":[]}`)
	inviteToken(t, e, "/api/invites", `{"name":"Kim","email":"kim@example.com","group_ids":[`+itoa(waiting)+`]}`)
	if _, err := e.f.Auth.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if there(unsent) {
		t.Error("the group whose invite was never sent stayed")
	}
	for name, id := range map[string]int64{"made by hand": byHand, "renamed since": renamed, "with an invite waiting": waiting, "with a person in it": other} {
		if !there(id) {
			t.Errorf("the group %s is gone", name)
		}
	}
}

func TestAnInviteNamingAGroupThatHasGoneSendsNothing(t *testing.T) {
	e := newSettingsEnv(t)
	said := e.ok(t, 400, "POST", "/api/invites", `{"name":"Robin","email":"robin@example.com","group_ids":[999]}`)
	if !strings.Contains(said, "Nothing was sent. Press Create invite link again.") {
		t.Errorf("said %s", said)
	}
	if got := pendingInvites(t, e); len(got) != 0 {
		t.Errorf("pending: %+v", got)
	}
}

func TestAMoveSaysWhichInviteGroupWentWithIt(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	made := idOf(t, e.ok(t, 201, "POST", "/api/groups", `{"name":"Shared with Jo","perms":["view"],"collection_ids":[],"for_invite":true}`))
	tok := inviteToken(t, e, "/api/invites", `{"name":"Jo","email":"jo@example.com","group_ids":[`+itoa(made)+`]}`)
	jo, _, err := e.f.Auth.AcceptInvite(context.Background(), tok, "Jo")
	if err != nil {
		t.Fatal(err)
	}
	got := e.ok(t, 200, "PATCH", "/api/users/"+itoa(jo), `{"version":"`+personVersionNow(t, e, jo)+`","name":"Jo","group_ids":[]}`)
	if !strings.Contains(got, `"groups_deleted":["Shared with Jo"]`) {
		t.Errorf("the answer: %s", got)
	}
}
