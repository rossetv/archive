package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestIdsStartAboveTheHighestRecordedAtTheUpgrade(t *testing.T) {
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
	before, upgrade := fstest.MapFS{}, fstest.MapFS{}
	for _, e := range entries {
		body, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		f := &fstest.MapFile{Data: body}
		upgrade["m/"+e.Name()] = f
		if e.Name() < "023" {
			before["m/"+e.Name()] = f
		}
	}
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES (2, 'alex@example.com', 'Alex', 1)`,
		`INSERT INTO security_log (at, user_id, kind, detail) VALUES (1, 5, 'x', '{"user":7,"group":4}')`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home')`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	var got string
	err = w.QueryRow(`SELECT group_concat(tbl || '=' || last, ' ') FROM (SELECT * FROM ids_used ORDER BY tbl)`).Scan(&got)
	if err != nil || got != "collections=1 groups=4 users=7" {
		t.Fatalf("floors = %q, %v", got, err)
	}
}
