package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestUpgradeStartsTheThirtyDaysOfWhatClaudeTrashed(t *testing.T) {
	ctx := context.Background()
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = w.Close() })
	if err := migrate(ctx, w, migrationsBelow(t, "086"), "m"); err != nil {
		t.Fatal(err)
	}
	// 1 a person's, 2 Claude's and agreed to, 3 Claude's and waiting, 4 live.
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Household')`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at, trashed_by, trashed_via_claude, agreed_at, agreed_by)
			VALUES (1, 1, 1, printf('%064d', 1), 'upload', 1, 1, 5, 1, 0, NULL, NULL), (2, 1, 1, printf('%064d', 2), 'upload', 1, 1, 5, 1, 1, 900, 1),
			(3, 1, 1, printf('%064d', 3), 'upload', 1, 1, 5, 1, 1, NULL, NULL), (4, 1, 1, printf('%064d', 4), 'upload', 1, 1, NULL, NULL, 0, NULL, NULL)`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Now().Unix()
	if err := migrate(ctx, w, migrationsBelow(t, "087"), "m"); err != nil {
		t.Fatal(err)
	}
	after := time.Now().Unix()
	for id, c := range map[int]struct {
		at, from, to int64 // 0 for NULL; from and to are what trash_from lies between
		claude       bool
	}{
		1: {5, 0, 0, false},
		2: {5, 900, 900, true},
		3: {5, before, after, true},
		4: {0, 0, 0, false},
	} {
		var at, from int64
		var claude bool
		if err := w.QueryRow(`SELECT COALESCE(trashed_at, 0), COALESCE(trash_from, 0), trashed_via_claude FROM documents WHERE id = ?`, id).Scan(&at, &from, &claude); err != nil {
			t.Fatal(err)
		}
		if at != c.at || from < c.from || from > c.to || claude != c.claude {
			t.Errorf("document %d: trashed at %d, counted from %d, claude %v", id, at, from, claude)
		}
	}
	var columns int
	if err := w.QueryRow(`SELECT count(*) FROM pragma_table_info('documents') WHERE name IN ('agreed_at', 'agreed_by')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 0 {
		t.Errorf("%d columns of the agreement left", columns)
	}
}
