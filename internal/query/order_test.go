package query_test

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

// titled makes one document per title, with ids 1.. in order; an empty date is
// no date.
func titled(t *testing.T, titles, dates []string) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	stmts := []string{
		`INSERT INTO users (id, email, created_at) VALUES (1,'alex@example.com',1)`,
		`INSERT INTO collections (id, name) VALUES (1,'Home')`,
	}
	for _, s := range stmts {
		if _, err := d.W.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	for i, title := range titles {
		var date any
		if i < len(dates) && dates[i] != "" {
			date = dates[i]
		}
		// Creation days fall between the document dates, so an undated document
		// dated by its creation would land in the middle.
		if _, err := d.W.Exec(`INSERT INTO documents (collection_id, owner_id, title, doc_date, sha256, source, created_at, updated_at)
			VALUES (1,1,?,?,?,'upload',?,1)`, title, date, strings.Repeat("0", 64), 1700000000+i); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// paged walks the whole list one row at a time through the cursor.
func paged(t *testing.T, d *db.DB, sort query.Sort) []int64 {
	t.Helper()
	var got []int64
	var c *query.Cursor
	for range 100 {
		ids := docIDs(t, d, all, query.Filter{}, sort, 1, c)
		if len(ids) == 0 {
			return got
		}
		got = append(got, ids[0])
		var key string
		if err := d.R.QueryRow(`SELECT CAST(` + query.KeyExpr("d", sort) + ` AS TEXT) FROM documents d WHERE d.id = ` + strconv.FormatInt(ids[0], 10)).Scan(&key); err != nil {
			t.Fatal(err)
		}
		var err error
		if c, err = query.DecodeCursor(query.Cursor{Key: key, ID: ids[0]}.Encode()); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("paging does not end: %v", got)
	return nil
}

func TestTitleSortIgnoresAccentsAndCaseAndReadsNumbers(t *testing.T) {
	d := titled(t, []string{
		"Zurich", "Érica", "Bill 10", "erica", "Bill 2", "Erica", "Água bill", "Invoice 100000000000000000000", "Invoice 9",
	}, nil)
	want := []int64{7, 5, 3, 2, 4, 6, 9, 8, 1}
	if got := docIDs(t, d, all, query.Filter{}, query.SortTitle, 100, nil); !slices.Equal(got, want) {
		t.Errorf("order: got %v want %v", got, want)
	}
	if got := paged(t, d, query.SortTitle); !slices.Equal(got, want) {
		t.Errorf("paged: got %v want %v", got, want)
	}
}

func TestUndatedDocumentsComeLastInOneGroup(t *testing.T) {
	d := titled(t, []string{"a", "b", "c", "d"}, []string{"2020-01-01", "", "2030-01-01", ""})
	for sort, want := range map[query.Sort][]int64{
		query.SortNewest: {3, 1, 4, 2},
		query.SortOldest: {1, 3, 2, 4},
	} {
		if got := docIDs(t, d, all, query.Filter{}, sort, 100, nil); !slices.Equal(got, want) {
			t.Errorf("%s: got %v want %v", sort, got, want)
		}
		if got := paged(t, d, sort); !slices.Equal(got, want) {
			t.Errorf("%s paged: got %v want %v", sort, got, want)
		}
	}
}

func TestFacetsWithEqualCountsAreNamedInOrder(t *testing.T) {
	d := titled(t, []string{"a", "b", "c"}, nil)
	for _, s := range []string{
		`INSERT INTO senders (id, name) VALUES (1,'Zed'), (2,'Águas'), (3,'bolt')`,
		`UPDATE documents SET sender_id = id`,
	} {
		if _, err := d.W.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	q, args, err := query.FacetSQL(all, query.Filter{}, query.FacetSender)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.R.Query(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id, n int
		var name string
		if err := rows.Scan(&id, &name, &n); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	if want := []string{"Águas", "bolt", "Zed"}; !slices.Equal(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}
