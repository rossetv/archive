package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestUpgradeKeepsUploadLinksAndEndsThemWithTheirCollection(t *testing.T) {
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
		if e.Name() < "062" {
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
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (7, 'Trips')`,
		`INSERT INTO upload_links (id, token_hash, user_id, expires_at, used_at, created_at, filename, collection_id)
			VALUES (3, x'01', 1, 100, 60, 50, 'a.pdf', 7), (4, x'02', 1, 200, NULL, 55, '', NULL)`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	links := func() (got string) {
		t.Helper()
		if err := w.QueryRow(`SELECT coalesce(group_concat(concat_ws(',', id, hex(token_hash), user_id, expires_at,
			coalesce(used_at, '-'), created_at, filename, coalesce(collection_id, '-'), tries), ';' ORDER BY id), '')
			FROM upload_links`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got, want := links(), "3,01,1,100,60,50,a.pdf,7,0;4,02,1,200,-,55,,-,0"; got != want {
		t.Fatalf("after the upgrade: %s, want %s", got, want)
	}
	if _, err := w.Exec(`DELETE FROM collections WHERE id = 7`); err != nil {
		t.Fatal(err)
	}
	if got, want := links(), "4,02,1,200,-,55,,-,0"; got != want {
		t.Fatalf("after its collection went: %s, want %s", got, want)
	}
	var n int
	if err := w.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'upload_links_expires'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("expiry index: %d, %v", n, err)
	}
}
