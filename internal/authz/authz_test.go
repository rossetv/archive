package authz_test

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/authz/system"
	"github.com/rossetv/archive/internal/db"
)

func TestPermNamesRoundTrip(t *testing.T) {
	all := authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash |
		authz.Restore | authz.EmptyTrash | authz.ManageSettings | authz.ManageUsers
	names := all.Names()
	if len(names) != 9 || names[6] != "empty_trash" || names[8] != "manage_users" {
		t.Fatalf("names = %v", names)
	}
	got, err := authz.ParsePerms(names)
	if err != nil || got != all {
		t.Fatalf("parse = %v, %v", got, err)
	}
	if _, err := authz.ParsePerms([]string{"view", "root"}); err == nil {
		t.Fatal("unknown permission accepted")
	}
}

func TestHasNeedsEveryBit(t *testing.T) {
	p := authz.Principal{Perms: authz.View | authz.Edit}
	if !p.Has(authz.View|authz.Edit) || p.Has(authz.View|authz.Trash) || p.Admin() {
		t.Fatal("Has/Admin wrong")
	}
	if !(authz.Principal{Perms: authz.ManageSettings}).Admin() {
		t.Fatal("manage_settings is not admin")
	}
}

func TestBadAliasPanics(t *testing.T) {
	for _, a := range []string{"", "d; DROP TABLE x", "d.x", "1d", "d d", "d)--"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("alias %q accepted", a)
				}
			}()
			authz.Visible(authz.Principal{}, a, authz.Live)
		}()
	}
}

// Fixture: users 1 (Alex) and 2 (Sam); collections 1 Home, 2 Work, 3 Tax.
// Documents (id: collection, owner, trashed):
//
//	1: Home, 1   2: Work, 1   3: Work, 2   4: Tax, 2   5: Home, 2, trashed   6: Tax, 1, trashed
func fixture(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	stmts := []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1), (2, 'sam@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home'), (2, 'Work'), (3, 'Tax')`,
	}
	for _, s := range stmts {
		if _, err := d.W.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	sha := strings.Repeat("0", 64)
	rows := []struct {
		id, coll, owner int
		trashed         any
	}{{1, 1, 1, nil}, {2, 2, 1, nil}, {3, 2, 2, nil}, {4, 3, 2, nil}, {5, 1, 2, 5}, {6, 3, 1, 5}}
	for _, r := range rows {
		_, err := d.W.Exec(`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at)
			VALUES (?, ?, ?, ?, 'upload', 1, 1, ?)`, r.id, r.coll, r.owner, sha, r.trashed)
		if err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func visibleIDs(t *testing.T, d *db.DB, p authz.Principal, which authz.Which) []int {
	t.Helper()
	cond, args := authz.Visible(p, "d", which)
	rows, err := d.R.Query(`SELECT d.id FROM documents d WHERE `+cond+` ORDER BY d.id`, args...)
	if err != nil {
		t.Fatalf("%s: %v", cond, err)
	}
	defer rows.Close()
	ids := []int{}
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestVisibleScope(t *testing.T) {
	d := fixture(t)
	cases := []struct {
		name  string
		p     authz.Principal
		live  []int
		trash []int
	}{
		{"collection member sees its collections and own documents",
			authz.Principal{UserID: 1, Collections: []int64{1}}, []int{1, 2}, []int{5, 6}},
		{"owner override across collections",
			authz.Principal{UserID: 2, Collections: []int64{1}}, []int{1, 3, 4}, []int{5}},
		{"two collections",
			authz.Principal{UserID: 1, Collections: []int64{2, 3}}, []int{1, 2, 3, 4}, []int{6}},
		{"no collections sees only own",
			authz.Principal{UserID: 1}, []int{1, 2}, []int{6}},
		{"all collections",
			authz.Principal{UserID: 1, AllCollections: true}, []int{1, 2, 3, 4}, []int{5, 6}},
		{"unknown user without collections sees nothing",
			authz.Principal{UserID: 99}, []int{}, []int{}},
		{"system sees everything",
			system.Principal(), []int{1, 2, 3, 4}, []int{5, 6}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := visibleIDs(t, d, c.p, authz.Live); !reflect.DeepEqual(got, c.live) {
				t.Errorf("live = %v, want %v", got, c.live)
			}
			if got := visibleIDs(t, d, c.p, authz.InTrash); !reflect.DeepEqual(got, c.trash) {
				t.Errorf("trash = %v, want %v", got, c.trash)
			}
		})
	}
}

func TestVisibleWorksWithAnyAliasAndKeepsArgsAligned(t *testing.T) {
	cond, args := authz.Visible(authz.Principal{UserID: 7, Collections: []int64{1, 2}}, "doc_1", authz.Live)
	want := "(((doc_1.collection_id IN (?,?) AND doc_1.awaiting_rules = 0) OR doc_1.owner_id = ?) AND doc_1.trashed_at IS NULL)"
	if cond != want || !slices.Equal(args, []any{int64(1), int64(2), int64(7)}) {
		t.Fatalf("%q %v", cond, args)
	}
}

func TestVisibleComposesWithOrAndNot(t *testing.T) {
	d := fixture(t)
	for _, p := range []authz.Principal{
		{UserID: 1, Collections: []int64{1}},
		{UserID: 1},
		{UserID: 1, AllCollections: true},
	} {
		cond, args := authz.Visible(p, "d", authz.Live)
		q := `SELECT d.id FROM documents d WHERE d.id = 6 OR ` + cond
		var n, want int
		rows, err := d.R.Query(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			n++
		}
		rows.Close()
		want = len(visibleIDs(t, d, p, authz.Live)) + 1 // plus the trashed document 6
		if n != want {
			t.Errorf("%+v: OR gave %d rows, want %d", p, n, want)
		}
		var neg int
		nargs := args
		if err := d.R.QueryRow(`SELECT COUNT(*) FROM documents d WHERE NOT `+cond, nargs...).Scan(&neg); err != nil {
			t.Fatal(err)
		}
		if neg != 6-len(visibleIDs(t, d, p, authz.Live)) {
			t.Errorf("%+v: NOT gave %d rows", p, neg)
		}
	}
}
