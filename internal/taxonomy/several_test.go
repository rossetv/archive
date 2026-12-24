package taxonomy_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestSeveralValuesAreMergedOrDeletedTogetherOrNotAtAll(t *testing.T) {
	s, d := setup(t)
	var reindexed [][]int64
	s.Reindex = func(_ context.Context, _ *sql.Tx, ids []int64) error {
		reindexed = append(reindexed, slices.Clone(ids))
		return nil
	}
	all := map[string]int{"Acme": 2, "Zed": 1, "Unused": 0}
	list := func(kind string) map[string]int {
		t.Helper()
		got, err := s.List(ctx, admin, kind)
		if err != nil {
			t.Fatal(err)
		}
		return counts(got)
	}
	if _, err := s.DeleteAll(ctx, admin, taxonomy.Sender, []int64{1, 99}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("one missing: %v", err)
	}
	if _, err := s.MergeAll(ctx, admin, taxonomy.Sender, []int64{1, 2}, 2); err == nil {
		t.Error("merged a value into itself")
	}
	if got := list(taxonomy.Sender); !reflect.DeepEqual(got, all) || reindexed != nil {
		t.Fatalf("a refused change left %v, reindexed %v", got, reindexed)
	}

	names, err := s.MergeAll(ctx, admin, taxonomy.Sender, []int64{1, 2}, 3)
	if err != nil || !slices.Equal(names, []string{"Acme", "Zed"}) {
		t.Fatalf("%v %v", names, err)
	}
	if got := list(taxonomy.Sender); !reflect.DeepEqual(got, map[string]int{"Unused": 3}) {
		t.Errorf("after the merge: %v", got)
	}
	if _, err := s.DeleteAll(ctx, admin, taxonomy.Tag, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}
	if got := list(taxonomy.Tag); len(got) != 0 {
		t.Errorf("after the delete: %v", got)
	}
	// Document 2 had both tags.
	if want := [][]int64{{1, 2, 3, 4}, {1, 2, 4}}; !reflect.DeepEqual(reindexed, want) {
		t.Errorf("reindexed %v, want %v", reindexed, want)
	}

	changes, err := s.Changes(ctx, admin, false, 0)
	if err != nil || len(changes) != 4 {
		t.Fatalf("%d changes, want one for each value (%v)", len(changes), err)
	}
	for _, c := range changes {
		if _, err := s.Undo(ctx, admin, c.Batch); err != nil {
			t.Fatalf("undo of %s: %v", c.OldName, err)
		}
	}
	if got := list(taxonomy.Sender); !reflect.DeepEqual(got, all) {
		t.Errorf("senders after undo: %v", got)
	}
	var links int
	if err := d.R.QueryRow(`SELECT COUNT(*) FROM document_tags`).Scan(&links); err != nil || links != 4 {
		t.Errorf("%d tag links after undo, want 4 (%v)", links, err)
	}
}

func TestTheImpactOfSeveralValuesCountsEachDocumentOnce(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`INSERT INTO document_tags VALUES (3,1),(3,2)`); err != nil {
		t.Fatal(err)
	}
	p := admin
	p.Perms |= authz.Trash
	im, err := s.ImpactAll(ctx, p, taxonomy.Tag, []int64{1, 2})
	if err != nil || im.Documents != 3 || im.InTrash != 1 || len(im.Samples) != 3 {
		t.Errorf("%+v %v", im, err)
	}
	if _, err := s.ImpactAll(ctx, p, taxonomy.Tag, []int64{1, 99}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("one missing: %v", err)
	}
}
