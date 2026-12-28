package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestUpgradeGivesNothingInTheTrashAnAgreement(t *testing.T) {
	ctx := context.Background()
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = w.Close() })
	if err := migrate(ctx, w, migrationsBelow(t, "080"), "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Household')`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at, trashed_by, trashed_via_claude)
			VALUES (1, 1, 1, printf('%064d', 1), 'upload', 1, 1, 5, 1, 1), (2, 1, 1, printf('%064d', 2), 'upload', 1, 1, 5, 1, 0),
			(3, 1, 1, printf('%064d', 3), 'upload', 1, 1, NULL, NULL, 0)`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, w, migrationsBelow(t, "081"), "m"); err != nil {
		t.Fatal(err)
	}
	var rows, agreed int
	if err := w.QueryRow(`SELECT count(*), count(agreed_at) + count(agreed_by) FROM documents`).Scan(&rows, &agreed); err != nil {
		t.Fatal(err)
	}
	if rows != 3 || agreed != 0 {
		t.Fatalf("%d documents with %d marks of agreement", rows, agreed)
	}
}
