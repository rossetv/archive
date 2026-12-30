package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTheUpgradeForCopiesKeepsWhatAICallsCostAndChecksEveryPaperOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	if err := migrate(context.Background(), w, migrationsBelow(t, "085"), "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(aDocument),
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at)
			VALUES (2, 1, 1, '`+strings.Repeat("b", 64)+`', 'upload', 2, 2, 3)`,
		`INSERT INTO ai_use VALUES ('p', 'm', 'filing', 3, 100, 20, 5), ('p', 'm', 'redo', 1, 2, 3, 4)`,
	) {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	d := upgrade(t, path)

	if got := one[string](t, d, `SELECT group_concat(concat_ws('|', way, calls, bytes, input_tokens, output_tokens), ',' ORDER BY way) FROM ai_use`); got != "filing|3|100|20|5,redo|1|2|3|4" {
		t.Errorf("ai_use holds %s", got)
	}
	if _, err := d.W.Exec(`INSERT INTO ai_use VALUES ('p', 'm', 'copy', 1, 1, 1, 1)`); err != nil {
		t.Errorf("a new way is refused: %v", err)
	}
	if got := one[string](t, d, `SELECT group_concat(document_id, ',' ORDER BY document_id) FROM copy_check_due`); got != "1,2" {
		t.Errorf("due %s, want every paper, the trashed one too", got)
	}
	if got := one[int](t, d, `SELECT COUNT(*) FROM documents WHERE held = 0 AND stamp_sha IS NULL`); got != 2 {
		t.Errorf("%d papers unheld and unstamped", got)
	}

	// A paper gone for good takes its pairs and print with it.
	for _, q := range []string{
		`INSERT INTO copy_pairs (old_id, new_id, asks_id, state, created_at) VALUES (1, 2, 2, 'finding', 1)`,
		`INSERT INTO copy_prints VALUES (2, x'00')`,
		`DELETE FROM documents WHERE id = 2`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if got := one[int](t, d, `SELECT (SELECT COUNT(*) FROM copy_pairs) + (SELECT COUNT(*) FROM copy_prints) + (SELECT COUNT(*) FROM copy_check_due WHERE document_id = 2)`); got != 0 {
		t.Errorf("%d rows of the deleted paper remain", got)
	}
}
