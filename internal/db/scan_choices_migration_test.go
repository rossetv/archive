package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTheUpgradeForScanChoicesAsksAgainOnlyWhatNobodyUndidAndRemembersDroppedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	if err := migrate(context.Background(), w, migrationsBelow(t, "090"), "m"); err != nil {
		t.Fatal(err)
	}
	add := []string{}
	for _, id := range []string{"2", "3", "4", "5", "6", "7"} {
		add = append(add, `INSERT INTO documents (id, collection_id, owner_id, sha256, stamp_sha, source, created_at, updated_at)
			VALUES (`+id+`, 1, 1, '`+strings.Repeat(id, 64)+`', IIF(`+id+` = 2, '1:abc', '1:'), 'upload', 2, 2)`)
	}
	add = append(add,
		`INSERT INTO unlocked_papers (document_id, locked_sha, at) VALUES (2, '`+strings.Repeat("c", 64)+`', 1)`,
		`INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, answer, created_at) VALUES
			(1, 1, 2, 2, 'answered', 'old', 1), (2, 3, 4, 4, 'answered', 'new', 1), (3, 1, 5, 5, 'answered', 'both', 1),
			(4, 1, 6, 6, 'finding', NULL, 1), (5, 1, 7, 7, 'open', NULL, 1), (6, 5, 6, 6, 'open', NULL, 1), (7, 5, 7, 7, 'gone', NULL, 1)`,
		`INSERT INTO history (document_id, at, user_id, field, new, undone_at) VALUES (6, 1, 1, 'copy', '{"pair":6,"answer":"new","this":"new"}', 2)`)
	for _, q := range append(slices.Clone(aDocument), add...) {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	d := upgrade(t, path)

	if got := one[string](t, d, `SELECT group_concat(id || ':' || untried, ' ' ORDER BY id) FROM copy_pairs`); got != "1:0 2:0 3:0 4:1 5:2 6:0 7:0" {
		t.Errorf("untried %s", got)
	}
	got := one[string](t, d, `SELECT group_concat(concat_ws(' ', dropped_id, kept_id, substr(sha256, 1, 1), stamp_sha), ', ' ORDER BY dropped_id, sha256) FROM dropped_scans`)
	if got != "2 1 2 1:abc, 2 1 c, 3 4 3" {
		t.Errorf("remembered %s", got)
	}
}
