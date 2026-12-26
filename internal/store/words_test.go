package store

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/search"
)

func found(t *testing.T, s *Store, q string) bool {
	t.Helper()
	c, _ := search.MatchClause(filer, q)
	var n int
	if err := s.db.R.QueryRow("SELECT COUNT(*) FROM documents d WHERE d.id = 1 AND "+c.SQL, c.Args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// filed is a store with one document that has a type, a person and a date, as
// indexed before those could be searched.
func filed(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	for _, q := range []string{
		`INSERT INTO types (id, name) VALUES (1,'Invoice')`,
		`INSERT INTO people (id, name) VALUES (1,'Robin'), (2,'Sam Example')`,
		`UPDATE documents SET title = 'Boiler', type_id = 1, doc_date = '2025-06-15' WHERE id = 1`,
		`INSERT INTO document_people VALUES (1, 1), (1, 2)`,
		`DELETE FROM fts WHERE rowid BETWEEN 100000 AND 199999`,
		`INSERT INTO fts (rowid, title, sender, tags, notes, text) VALUES (100000,'Boiler','','','',''), (100001,'','','','','ref AB-1234')`,
		`INSERT INTO fts_stale (document_id) VALUES (1)`,
	} {
		if _, err := s.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestOlderDocumentsAreFoundByTypePersonDateAndSpellingAfterReindexing(t *testing.T) {
	s := filed(t)
	if err := s.ReindexStale(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"invoices", "robin", "sam example", "June 2025", "15/06/2025", "2025-06-15", "boiler ab1234"} {
		if !found(t, s, q) {
			t.Errorf("%q does not find the document", q)
		}
	}
	var left int
	if err := s.db.R.QueryRow("SELECT COUNT(*) FROM fts_stale").Scan(&left); err != nil || left != 0 {
		t.Fatalf("still to do: %d %v", left, err)
	}
}

func TestReindexingStopsWithItsContext(t *testing.T) {
	s := filed(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.ReindexStale(ctx); err == nil {
		t.Fatal("no error from a cancelled context")
	}
	var left int
	if err := s.db.R.QueryRow("SELECT COUNT(*) FROM fts_stale").Scan(&left); err != nil || left != 1 {
		t.Fatalf("still to do: %d %v, want 1", left, err)
	}
}
