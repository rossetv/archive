package taxonomy_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

var ctx = context.Background()

// Users 1 (Alex), 2 (Sam); collections 1 Home, 2 Work.
// Docs: 1 Home/Alex sender Acme tag bills; 2 Work/Alex sender Acme tags bills,tax;
// 3 Work/Sam sender Acme (trashed); 4 Work/Sam sender Zed tag bills.
func setup(t *testing.T) (*taxonomy.Service, *db.DB) {
	t.Helper()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	sha := strings.Repeat("0", 64)
	stmts := []string{
		// Origin's own two values, so that the tests' own ids are free.
		`DELETE FROM attribute_values`,
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1), (2, 'sam@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home'), (2, 'Work')`,
		`INSERT INTO senders (id, name) VALUES (1, 'Acme'), (2, 'Zed'), (3, 'Unused')`,
		`INSERT INTO tags (id, name) VALUES (1, 'bills'), (2, 'tax')`,
		`INSERT INTO documents (id, collection_id, owner_id, title, sender_id, sha256, source, created_at, updated_at, trashed_at) VALUES
			(1, 1, 1, 'Power', 1, '` + sha + `', 'upload', 1, 1, NULL),
			(2, 2, 1, 'Water', 1, '` + sha + `', 'upload', 1, 1, NULL),
			(3, 2, 2, 'Old', 1, '` + sha + `', 'upload', 1, 1, 5),
			(4, 2, 2, 'Gas', 2, '` + sha + `', 'upload', 1, 1, NULL)`,
		`INSERT INTO document_tags VALUES (1,1),(2,1),(2,2),(4,1)`,
	}
	for _, s := range stmts {
		if _, err := d.W.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	return &taxonomy.Service{DB: d, Now: func() time.Time { return time.Unix(1000, 0) }}, d
}

var (
	admin   = authz.Principal{UserID: 1, Perms: authz.View | authz.ManageSettings, AllCollections: true}
	homeGuy = authz.Principal{UserID: 1, Perms: authz.View, Collections: []int64{1}}
)

func counts(vs []taxonomy.Value) map[string]int {
	m := map[string]int{}
	for _, v := range vs {
		m[v.Name] = v.Count
	}
	return m
}

func TestValuesCountOnlyInScopeLiveDocuments(t *testing.T) {
	s, _ := setup(t)
	got, err := s.Values(ctx, admin, taxonomy.Sender, "", 0)
	if err != nil || !reflect.DeepEqual(counts(got), map[string]int{"Acme": 2, "Zed": 1}) {
		t.Fatalf("admin: %v %v", got, err)
	}
	// Alex limited to Home sees his own Work doc 2 too, but not Sam's Zed.
	got, _ = s.Values(ctx, homeGuy, taxonomy.Sender, "", 0)
	if !reflect.DeepEqual(counts(got), map[string]int{"Acme": 2}) {
		t.Fatalf("scoped: %v", got)
	}
	got, _ = s.Values(ctx, homeGuy, taxonomy.Tag, "ill", 5)
	if !reflect.DeepEqual(counts(got), map[string]int{"bills": 2}) {
		t.Fatalf("tags: %v", got)
	}
}

func TestListShowsUnusedValuesWithScopedCountsAndNeedsAdmin(t *testing.T) {
	s, _ := setup(t)
	got, err := s.List(ctx, admin, taxonomy.Sender)
	if err != nil || !reflect.DeepEqual(counts(got), map[string]int{"Acme": 2, "Zed": 1, "Unused": 0}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := s.List(ctx, homeGuy, taxonomy.Sender); !errors.Is(err, taxonomy.ErrForbidden) {
		t.Fatalf("err = %v", err)
	}
}

func TestUpsertIsCaseInsensitiveTrimmedAndConcurrencySafe(t *testing.T) {
	s, d := setup(t)
	var wg sync.WaitGroup
	ids := make([]int64, 8)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := []string{"  Initech ", "initech", "INITECH"}[i%3]
			_ = d.Write(ctx, func(tx *sql.Tx) error {
				var err error
				ids[i], err = taxonomy.Upsert(ctx, tx, taxonomy.Sender, name)
				return err
			})
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id == 0 || id != ids[0] {
			t.Fatalf("ids = %v", ids)
		}
	}
	var n int
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM senders WHERE name = 'Initech'`).Scan(&n)
	if n != 1 {
		t.Fatalf("rows = %d", n)
	}
	err := d.Write(ctx, func(tx *sql.Tx) error {
		id, err := taxonomy.Upsert(ctx, tx, taxonomy.Sender, "acme")
		if id != 1 {
			t.Errorf("existing name gave id %d", id)
		}
		if _, e := taxonomy.Upsert(ctx, tx, taxonomy.Sender, "  "); !errors.Is(e, taxonomy.ErrBadName) {
			t.Errorf("blank = %v", e)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = s
}

func TestMergeMovesLinksAndWritesHistoryWithIDsAndNames(t *testing.T) {
	s, d := setup(t)
	var reindexed []int64
	s.Reindex = func(_ context.Context, _ *sql.Tx, ids []int64) error { reindexed = ids; return nil }
	if err := s.Merge(ctx, admin, taxonomy.Sender, 1, 2); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM documents WHERE sender_id = 2`).Scan(&n)
	if n != 4 {
		t.Fatalf("docs on Zed = %d", n)
	}
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM senders WHERE id = 1`).Scan(&n)
	if n != 0 {
		t.Fatal("merged value still there")
	}
	var old, nw string
	if err := d.R.QueryRow(`SELECT old, new FROM history WHERE document_id = 3 AND field = 'sender'`).Scan(&old, &nw); err != nil {
		t.Fatal(err)
	}
	if old != `{"id":1,"name":"Acme","by_list":true}` || nw != `{"id":2,"name":"Zed"}` {
		t.Fatalf("history %s -> %s", old, nw)
	}
	if !reflect.DeepEqual(reindexed, []int64{1, 2, 3}) {
		t.Fatalf("reindexed %v", reindexed)
	}
}

func TestMergeTagsDoesNotDuplicateAndRecordsFullLists(t *testing.T) {
	s, d := setup(t)
	if err := s.Merge(ctx, admin, taxonomy.Tag, 2, 1); err != nil { // doc 2 has both
		t.Fatal(err)
	}
	var old, nw string
	_ = d.R.QueryRow(`SELECT old, new FROM history WHERE document_id = 2 AND field = 'tags'`).Scan(&old, &nw)
	if nw != `[{"id":1,"name":"bills"}]` || !strings.Contains(old, `"tax"`) {
		t.Fatalf("%s -> %s", old, nw)
	}
	var n int
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM document_tags WHERE document_id = 2`).Scan(&n)
	if n != 1 {
		t.Fatalf("tags on doc 2 = %d", n)
	}
}

func TestDeleteClearsFieldAndRenameToExistingNameMerges(t *testing.T) {
	s, d := setup(t)
	if err := s.Delete(ctx, admin, taxonomy.Sender, 2); err != nil {
		t.Fatal(err)
	}
	var sid sql.NullInt64
	_ = d.R.QueryRow(`SELECT sender_id FROM documents WHERE id = 4`).Scan(&sid)
	if sid.Valid {
		t.Fatal("sender not cleared")
	}
	id, merged, err := s.Rename(ctx, admin, taxonomy.Tag, 2, "BILLS")
	if err != nil || !merged || id != 1 {
		t.Fatalf("rename = %d %v %v", id, merged, err)
	}
	id, merged, err = s.Rename(ctx, admin, taxonomy.Sender, 1, "ACME Corp")
	if err != nil || merged || id != 1 {
		t.Fatalf("rename = %d %v %v", id, merged, err)
	}
}

func TestChangesNeedManageSettings(t *testing.T) {
	s, d := setup(t)
	if err := s.Delete(ctx, homeGuy, taxonomy.Sender, 1); !errors.Is(err, taxonomy.ErrForbidden) {
		t.Fatalf("delete %v", err)
	}
	if err := s.Merge(ctx, homeGuy, taxonomy.Sender, 1, 2); !errors.Is(err, taxonomy.ErrForbidden) {
		t.Fatalf("merge %v", err)
	}
	if _, _, err := s.Rename(ctx, homeGuy, taxonomy.Sender, 1, "X"); !errors.Is(err, taxonomy.ErrForbidden) {
		t.Fatalf("rename %v", err)
	}
	if _, err := s.Impact(ctx, homeGuy, taxonomy.Sender, 1); !errors.Is(err, taxonomy.ErrForbidden) {
		t.Fatalf("impact %v", err)
	}
	var n int
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM senders`).Scan(&n)
	if n != 3 {
		t.Fatal("something changed")
	}
}

func TestImpactCountsScopedLiveDocumentsAndMissingIsNotFound(t *testing.T) {
	s, _ := setup(t)
	im, err := s.Impact(ctx, admin, taxonomy.Sender, 1)
	if err != nil || im.Documents != 2 || im.Name != "Acme" || len(im.Samples) != 2 {
		t.Fatalf("%+v %v", im, err)
	}
	if _, err := s.Impact(ctx, admin, taxonomy.Sender, 99); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

var scopedAdmin = authz.Principal{UserID: 1, Perms: authz.View | authz.ManageSettings, Collections: []int64{1}}

func TestScopedAdminListHidesValuesUsedOnDocumentsItCannotSee(t *testing.T) {
	s, _ := setup(t)
	got, err := s.List(ctx, scopedAdmin, taxonomy.Sender)
	// Zed is only on Sam's private Work document; Acme is also on Sam's trashed one.
	if err != nil || !reflect.DeepEqual(counts(got), map[string]int{}) {
		t.Fatalf("%v %v", got, err)
	}
	got, _ = s.List(ctx, scopedAdmin, taxonomy.Tag)
	if !reflect.DeepEqual(counts(got), map[string]int{"tax": 1}) {
		t.Fatalf("tags: %v", got)
	}
}

func TestScopedAdminCannotChangeValuesUsedOnHiddenDocuments(t *testing.T) {
	s, d := setup(t)
	if err := s.Delete(ctx, scopedAdmin, taxonomy.Sender, 2); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete %v", err)
	}
	if err := s.Merge(ctx, scopedAdmin, taxonomy.Sender, 2, 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("merge %v", err)
	}
	if _, _, err := s.Rename(ctx, scopedAdmin, taxonomy.Sender, 2, "Zed Ltd"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rename %v", err)
	}
	if _, _, err := s.Rename(ctx, scopedAdmin, taxonomy.Tag, 1, "invoices"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("tag rename %v", err)
	}
	var n int
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM senders WHERE name IN ('Zed','Acme')`).Scan(&n)
	if n != 2 {
		t.Fatal("something changed")
	}
}

func TestImpactOfAValueUsedOnHiddenDocumentsIsNotFound(t *testing.T) {
	s, _ := setup(t)
	for _, c := range []struct {
		kind string
		id   int64
	}{{taxonomy.Sender, 2}, {taxonomy.Tag, 1}} {
		if im, err := s.Impact(ctx, scopedAdmin, c.kind, c.id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s %d: %+v %v", c.kind, c.id, im, err)
		}
	}
}

func TestImpactSamplesNeverIncludeHiddenTitles(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`INSERT INTO tags (id, name) VALUES (3, 'mine'); INSERT INTO document_tags VALUES (1,3)`); err != nil {
		t.Fatal(err)
	}
	im, err := s.Impact(ctx, scopedAdmin, taxonomy.Tag, 3)
	if err != nil || im.Documents != 1 || !reflect.DeepEqual(im.Samples, []string{"Power"}) {
		t.Fatalf("%+v %v", im, err)
	}
}

func TestScopedAdminCannotMergeIntoAValueUsedOnHiddenDocuments(t *testing.T) {
	s, d := setup(t)
	// Sender 4 is Alex's own (visible); Zed (2) is only on Sam's private document.
	if _, err := d.W.Exec(`INSERT INTO senders (id, name) VALUES (4, 'Mine'); UPDATE documents SET sender_id = 4 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := s.Merge(ctx, scopedAdmin, taxonomy.Sender, 4, 2); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("merge %v", err)
	}
	var n int
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM senders WHERE id IN (2, 4)`).Scan(&n)
	if n != 2 {
		t.Fatal("a value was merged away")
	}
}

func TestScopedAdminRenameToAHiddenValuesNameIsRefusedNotMerged(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`INSERT INTO senders (id, name) VALUES (4, 'Mine'); UPDATE documents SET sender_id = 4 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, merged, err := s.Rename(ctx, scopedAdmin, taxonomy.Sender, 4, "zed"); !errors.Is(err, taxonomy.ErrNameUnusable) || merged {
		t.Fatalf("rename %v merged=%v", err, merged)
	}
	var n int
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM senders WHERE id IN (2, 4)`).Scan(&n)
	if n != 2 {
		t.Fatal("a value was merged away")
	}
}

func TestANameIsTheSameInCapitalsWhateverItsLetters(t *testing.T) {
	s, d := setup(t)
	id := func(name string) (id int64) {
		t.Helper()
		if err := d.Write(ctx, func(tx *sql.Tx) (err error) {
			id, err = taxonomy.Upsert(ctx, tx, taxonomy.Sender, name)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	muller, edf := id("Müller GmbH"), id("Électricité de France")
	// The second spelling of the É is a plain E and a separate accent.
	for name, want := range map[string]int64{"MÜLLER GMBH": muller, "ÉLECTRICITÉ DE FRANCE": edf, "E\u0301lectricite\u0301 de France": edf} {
		if got := id(name); got != want {
			t.Errorf("%q is sender %d, want %d", name, got, want)
		}
	}
	if got := id("Muller GmbH"); got == muller {
		t.Error("a name without its accent was taken as the one with it")
	}
	other := id("Zed")
	got, merged, err := s.Rename(ctx, editor, taxonomy.Sender, other, "müller gmbh")
	if err != nil || !merged || got != muller {
		t.Errorf("rename to a name held in other capitals: id %d merged %v %v", got, merged, err)
	}
}

func TestRenamingOntoANameNoDocumentUsesTakesItOver(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`INSERT INTO senders (id, name) VALUES (4, 'Mine'); UPDATE documents SET sender_id = 4 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	id, merged, err := s.Rename(ctx, scopedAdmin, taxonomy.Sender, 4, "unused")
	if err != nil || !merged || id != 3 {
		t.Fatalf("id %d, merged %v, %v", id, merged, err)
	}
}
