package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// upgradedForCopies is a database with a document, 1, and what the statements
// add, brought up from before copies were asked about.
func upgradedForCopies(t *testing.T, add ...string) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	if err := migrate(context.Background(), w, migrationsBelow(t, "085"), "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(aDocument), add...) {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return upgrade(t, path)
}

func TestTheUpgradeForCopiesKeepsWhatAICallsCostAndChecksEveryPaperOnce(t *testing.T) {
	d := upgradedForCopies(t,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at)
			VALUES (2, 1, 1, '`+strings.Repeat("b", 64)+`', 'upload', 2, 2, 3)`,
		`INSERT INTO ai_use VALUES ('p', 'm', 'filing', 3, 100, 20, 5), ('p', 'm', 'redo', 1, 2, 3, 4)`)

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

func TestTheUpgradeForCopiesTakesNoEntryThatMayBeADeletedPersonsForArchives(t *testing.T) {
	d := upgradedForCopies(t,
		`UPDATE documents SET set_by_person = 1 | 16 WHERE id = 1`,
		`INSERT INTO attributes (id, key, name, kind, position, made_at, deleted_at, cleared_at) VALUES (20, 'a20', 'Policy', 'text', 20, 5, NULL, NULL),
			(21, 'a21', 'Meter', 'text', 21, 5, NULL, NULL), (22, 'a22', 'Club', 'text', 22, 5, 6, 7)`,
		`INSERT INTO document_by_hand VALUES (1, 20)`,
		`INSERT INTO history (id, document_id, at, user_id, via_claude, field, batch, undone_at) VALUES
			(1, 1, 1, NULL, 0, 'date', NULL, NULL), (2, 1, 1, NULL, 0, 'a21', NULL, NULL),
			(4, 1, 1, 1, 0, 'title', NULL, NULL), (5, 1, 1, NULL, 1, 'title', NULL, NULL),
			(11, 1, 1, NULL, 0, 'title', NULL, NULL), (12, 1, 1, NULL, 0, 'tags', NULL, NULL), (13, 1, 1, NULL, 0, 'a20', NULL, NULL),
			(14, 1, 1, NULL, 0, 'a22', NULL, NULL), (15, 1, 1, NULL, 0, 'type', NULL, 2), (16, 1, 1, NULL, 0, 'split', 'b', NULL),
			(17, 1, 1, NULL, 0, 'restored', NULL, NULL)`)
	if got := one[string](t, d, `SELECT group_concat(id, ',' ORDER BY id) FROM history WHERE user_gone = 1`); got != "11,12,13,14,15,16,17" {
		t.Errorf("counted as a deleted person's: %s", got)
	}
}

func TestTheUpgradeForCopiesTellsABatchOfAPersonsFromAReprocessings(t *testing.T) {
	const run = `INSERT INTO reprocess_runs (batch, way, attribute_id, rules, name, scope, provider, model, rate, state, started_at, estimate, tokens, priced, first_estimate, first_tokens)
			VALUES ('run', 'redo', NULL, '[]', '', '{}', 'p', 'm', 'full', 'ended', 1, 0, 0, 0, 0, 0)`
	for name, c := range map[string]struct{ add, batch, want string }{
		"no batch, and no run in the table": {`SELECT 1`, `NULL`, "0"},
		"a run since pruned":                {run, `'pruned'`, "0"},
		"a run still there":                 {run, `'run'`, "0"},
		"a person's merge of attributes": {`INSERT INTO attribute_changes (batch, at, via_claude, action, attribute_id, into_id, name, into_name, documents)
			SELECT 'merge', 1, 0, 'merge', a.id, b.id, a.name, b.name, 1 FROM attributes a, attributes b WHERE a.key = 'type' AND b.key = 'sender'`, `'merge'`, "1"},
		"a person's merge of senders": {`INSERT INTO value_changes (batch, at, via_claude, kind, action, old_id, old_name, new_id, new_name, documents)
			VALUES ('merge', 1, 0, 'sender', 'merge', 1, 'Acme', 2, 'Acme Energy', 1)`, `'merge'`, "1"},
	} {
		d := upgradedForCopies(t, c.add, `INSERT INTO history (document_id, at, field, batch) VALUES (1, 1, 'sender', `+c.batch+`)`)
		if got := one[string](t, d, `SELECT user_gone FROM history`); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}
