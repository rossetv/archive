package web

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/rossetv/archive/internal/auth"
)

// grantEverything adds user to a group holding every permission and collection.
func grantEverything(t *testing.T, f *sweepFixture, user int64) {
	t.Helper()
	ctx := context.Background()
	g, err := f.Auth.CreateGroup(ctx, auth.Group{Name: "Everything " + itoa(user), Perms: everyPerm, AllCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	u, err := f.Auth.GetUser(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Auth.SetUserGroups(ctx, user, append(u.GroupIDs, g)); err != nil {
		t.Fatal(err)
	}
}

func idOf(t *testing.T, body string) int64 {
	t.Helper()
	var v struct{ ID int64 }
	if err := json.Unmarshal([]byte(body), &v); err != nil || v.ID == 0 {
		t.Fatalf("no id in %s", body)
	}
	return v.ID
}
