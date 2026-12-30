package query_test

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

// copies holds papers in two collections:
//
//	1 and 3 are filed; 2 waits and asks about 1; 4 is filed and asks about 3;
//	5 waits with its pair still being looked at; 6 waits and asks about 7,
//	which is in the other collection; 8 waits with no pair left, its status
//	written over; 9 is being read; 10 needs a look for something else.
func copies(t testing.TB) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	sha := strings.Repeat("0", 64)
	stmts := []string{
		`INSERT INTO users (id, email, created_at) VALUES (9, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home'), (2, 'Work')`,
	}
	for _, p := range []struct {
		id, coll, held int
		status         string
	}{
		{1, 1, 0, "ready"}, {2, 1, 1, "needs_look"}, {3, 1, 0, "ready"}, {4, 1, 0, "ready"}, {5, 1, 1, "processing"},
		{6, 1, 1, "needs_look"}, {7, 2, 0, "ready"}, {8, 1, 1, "ready"}, {9, 1, 0, "processing"}, {10, 1, 0, "needs_look"},
	} {
		stmts = append(stmts, fmt.Sprintf(`INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, status, held, created_at, updated_at)
			VALUES (%d, %d, 9, 'Paper %d', '%s', 'upload', '%s', %d, %d, 1)`, p.id, p.coll, p.id, sha, p.status, p.held, p.id))
	}
	stmts = append(stmts, `INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, created_at) VALUES
		(1, 1, 2, 2, 'open', 1), (2, 3, 4, 4, 'open', 1), (3, 1, 5, 5, 'finding', 1), (4, 6, 7, 6, 'open', 1)`)
	for _, s := range stmts {
		if _, err := d.W.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return d
}

const editor = authz.View | authz.Edit | authz.Trash

var copyReaders = map[string]authz.Principal{
	"may answer": {UserID: 1, Collections: []int64{1, 2}, Perms: editor},
	"sees both":  {UserID: 1, Collections: []int64{1, 2}, Perms: authz.View},
	"sees one":   {UserID: 1, Collections: []int64{1}, Perms: editor},
	"Claude":     {UserID: 1, Collections: []int64{1, 2}, Perms: editor, ViaClaude: true},
}

func TestAPaperThatWaitsShowsEachPersonTheirStatus(t *testing.T) {
	d := copies(t)
	want := map[string]map[string][]int64{
		"may answer": {"needs": {2, 4, 6, 10}, "processing": {5, 8, 9}, "ready": {1, 3, 7}},
		"sees both":  {"needs": {10}, "processing": {2, 5, 6, 8, 9}, "ready": {1, 3, 4, 7}},
		"sees one":   {"needs": {2, 4, 10}, "processing": {5, 6, 8, 9}, "ready": {1, 3}},
		"Claude":     {"needs": {2, 6, 10}, "processing": {5, 8, 9}, "ready": {1, 3, 4, 7}},
	}
	for who, by := range want {
		p := copyReaders[who]
		all := []int64{}
		for status, ids := range by {
			got := docIDs(t, d, p, parse(t, "status="+status), query.SortAdded, 100, nil)
			slices.Sort(got)
			if !slices.Equal(got, ids) {
				t.Errorf("%s, %s: %v, want %v", who, status, got, ids)
			}
			all = append(all, ids...)
		}
		f, err := query.Parse(url.Values{"status": {"ready", "needs", "processing"}})
		if err != nil {
			t.Fatal(err)
		}
		got := docIDs(t, d, p, f, query.SortAdded, 100, nil)
		slices.Sort(got)
		slices.Sort(all)
		if !slices.Equal(got, all) {
			t.Errorf("%s, every status: %v, want %v", who, got, all)
		}
	}
}

func TestAPairIsAnsweredOnlyByWhoSeesBothAndMayEditAndTrash(t *testing.T) {
	d := copies(t)
	if _, err := d.W.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	may := func(p authz.Principal, pair int) bool {
		cond, args := query.MayAnswer(p, "cp")
		var ok bool
		if err := d.R.QueryRow(`SELECT EXISTS (SELECT 1 FROM copy_pairs cp WHERE cp.id = ? AND `+cond+`)`, append([]any{pair}, args...)...).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	full := copyReaders["may answer"]
	// One scan in the Trash still counts, for taking back the answer that put it there.
	if !may(full, 1) || !may(full, 4) {
		t.Error("an editor who sees both is refused")
	}
	for who, p := range map[string]authz.Principal{
		"no edit":      {UserID: 1, AllCollections: true, Perms: authz.View | authz.Trash},
		"no trash":     {UserID: 1, AllCollections: true, Perms: authz.View | authz.Edit},
		"sees one":     copyReaders["sees one"],
		"Claude":       copyReaders["Claude"],
		"sees nothing": {UserID: 2, Perms: editor},
	} {
		if may(p, 4) {
			t.Errorf("%s may answer", who)
		}
	}
}

func TestAPaperThatWaitsStandsInNoPile(t *testing.T) {
	d := copies(t)
	for _, q := range []string{
		`INSERT INTO senders (id, name) VALUES (1, 'Acme Energy')`,
		`INSERT INTO types (id, name) VALUES (1, 'Bill')`,
		`UPDATE documents SET sender_id = 1, type_id = 1, title = 'Bill' WHERE id IN (1, 2, 3)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	q, args := query.StandsSQL(authz.Principal{UserID: 1, AllCollections: true, Perms: editor}, authz.Live)
	rows, err := d.R.Query(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		t.Error("two filed papers and one that waits make a pile")
	}
}
