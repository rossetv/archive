package app

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestEveryMatchListsAndShowsItsLine(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const n = 1005
	err := f.app.DB.Write(ctx, func(tx *sql.Tx) error {
		for i := int64(1); i <= n; i++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at)
				VALUES (?, 1, ?, 'Letter', ?, 'upload', ?, 1)`, i, f.alex.UserID, fmt.Sprintf("%064d", i), i); err != nil {
				return err
			}
			if err := search.IndexPages(ctx, tx, i, []search.PageText{{Page: 1, Text: "household paper"}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, sort := range []query.Sort{query.SortBest, query.SortNewest} {
		listed, cursor := map[int64]bool{}, ""
		for range n {
			r, err := f.app.Store.List(ctx, f.alex, query.Filter{Q: "paper"}, sort, cursor, 200)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range r.Documents {
				if d.Match == nil || d.Match.Page != 1 || d.Match.Text != "household paper" {
					t.Fatalf("%s: document %d shows %+v", sort, d.ID, d.Match)
				}
				listed[d.ID] = true
			}
			if cursor = r.NextCursor; cursor == "" {
				break
			}
		}
		if len(listed) != n {
			t.Fatalf("%s listed %d of %d", sort, len(listed), n)
		}
	}
}

func TestARowCarriesBothLines(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	err := f.app.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at)
			VALUES (1, 1, ?, 'Letter', ?, 'upload', 1, 1)`, f.alex.UserID, fmt.Sprintf("%064d", 1)); err != nil {
			return err
		}
		return search.IndexPages(ctx, tx, 1, []search.PageText{{Page: 1, Text: "The fence is new.\nThe fence is old."}})
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.app.Store.List(ctx, f.alex, query.Filter{Q: "fence"}, "", "", 10)
	if err != nil || len(r.Documents) != 1 {
		t.Fatal(r, err)
	}
	m := r.Documents[0].Match
	if m == nil || m.Text != "The fence is new" || m.More == nil || m.More.Text != "The fence is old" || len(m.More.Ranges) != 1 {
		t.Errorf("match %+v", m)
	}
}
