package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestSearchUpgradeKeepsRowsAndListsThemToUpdate(t *testing.T) {
	ctx := context.Background()
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "a.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	w.SetMaxOpenConns(1)
	older := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() < "014" {
			body, err := fs.ReadFile(migrationFiles, "migrations/"+e.Name())
			if err != nil {
				t.Fatal(err)
			}
			older["migrations/"+e.Name()] = &fstest.MapFile{Data: body}
		}
	}
	if err := migrate(ctx, w, older, "migrations"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1,'alex@example.com',1)`,
		`INSERT OR IGNORE INTO collections (id, name) VALUES (1,'Home')`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at) VALUES (1,1,1,printf('%064d',1),'upload',1,1)`,
		`INSERT INTO fts (rowid, text) VALUES (100001, 'gas statement')`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, w, migrationFiles, "migrations"); err != nil {
		t.Fatal(err)
	}
	count := func(q string) (n int) {
		if err := w.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(`SELECT COUNT(*) FROM fts WHERE fts MATCH 'statement'`) != 1 || count(`SELECT COUNT(*) FROM fts_stale WHERE document_id = 1`) != 1 {
		t.Fatal("the old row was not kept and listed")
	}
	if _, err := w.Exec(`INSERT INTO fts_extra (rowid, extra) VALUES (100001, 'spelled')`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`DELETE FROM documents WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM fts`)+count(`SELECT COUNT(*) FROM fts_extra WHERE fts_extra MATCH 'spelled'`)+count(`SELECT COUNT(*) FROM fts_stale`) != 0 {
		t.Fatal("deleting a document left index rows behind")
	}
}
