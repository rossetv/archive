package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestAnIndexedArchiveIsListedToBeIndexedAgain(t *testing.T) {
	ctx := context.Background()
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	before, upgrade := fstest.MapFS{}, fstest.MapFS{}
	for _, e := range entries {
		body, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		f := &fstest.MapFile{Data: body}
		upgrade["m/"+e.Name()] = f
		if e.Name() < "056" {
			before["m/"+e.Name()] = f
		}
	}
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = w.Close() })
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1,'alex@example.com',1)`,
		`INSERT OR IGNORE INTO collections (id, name) VALUES (1,'Home')`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at) VALUES
			(1,1,1,printf('%064d',1),'upload',1,1), (2,1,1,printf('%064d',2),'upload',1,1)`,
		// One is still waiting from an earlier upgrade.
		`INSERT INTO fts_stale (document_id) VALUES (2)`,
		`INSERT INTO fts (rowid, text) VALUES (100001, 'gas statement')`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	var listed, rows int
	if err := w.QueryRow(`SELECT (SELECT COUNT(*) FROM fts_stale), (SELECT COUNT(*) FROM fts WHERE fts MATCH 'statement')`).Scan(&listed, &rows); err != nil {
		t.Fatal(err)
	}
	if listed != 2 || rows != 1 {
		t.Fatalf("%d documents to index again, %d old rows found; want 2 and 1", listed, rows)
	}
}
