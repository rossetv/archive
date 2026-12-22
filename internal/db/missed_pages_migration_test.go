package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestUpgradingListsThePagesWithNoStoredTextAsMissed(t *testing.T) {
	ctx := context.Background()
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, e := range entries {
		body, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if e.Name() < "017" {
			before["m/"+e.Name()] = &fstest.MapFile{Data: body}
		}
	}
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home')`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, pages, created_at, updated_at) VALUES
			(1, 1, 1, printf('%064d', 1), 'upload', 4, 1, 1), (2, 1, 1, printf('%064d', 2), 'upload', 1, 1, 1), (3, 1, 1, printf('%064d', 3), 'upload', 0, 1, 1)`,
		`INSERT INTO pages (document_id, page, text, source) VALUES (1, 1, 'x', 'layer'), (1, 3, '', 'ai'), (2, 1, 'x', 'ai')`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, w, migrationFiles, "migrations"); err != nil {
		t.Fatal(err)
	}
	var got string
	err = w.QueryRow(`SELECT group_concat(id || ':' || missed_pages, ' ') FROM (SELECT id, missed_pages FROM documents ORDER BY id)`).Scan(&got)
	if err != nil || got != "1:[2,4] 2:[] 3:[]" {
		t.Fatalf("missed = %q, %v", got, err)
	}
}
