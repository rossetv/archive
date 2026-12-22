package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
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

	// Someone who manages settings sees every name, but may still give only their own.
	admin, body := groupsAs(t, e, e.f.Alex)
	if !strings.Contains(body, "Sam household") {
		t.Errorf("an admin should see the name: %s", body)
	}
	if got := ids(admin.Collections); !slices.Equal(got, []int64{e.f.AlexCol}) {
		t.Errorf("offered to Alex: %v", got)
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
	e.ok(t, 200, "PATCH", "/api/users/"+itoa(id), `{"name":"Robin","group_ids":[]}`)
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
