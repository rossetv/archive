package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestTheUpgradeAsksToLookAtThePapersThatWaitInDoubt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), w, migrationsBelow(t, "082"), "m"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO collections (id, name) VALUES (1, 'Home');
		INSERT INTO users (id, email, created_at) VALUES (1, 'a@example.com', 1);
		INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, status)
			SELECT value, 1, 1, printf('%064d', value), 'upload', 1, 1, iif(value = 3, 'ready', 'needs_look') FROM json_each('[1, 2, 3]');
		UPDATE documents SET doubt = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()

	d, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	var due string
	if err := d.R.QueryRow(`SELECT group_concat(document_id) FROM date_order_due`).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if due != "1" {
		t.Errorf("papers to look at: %s, want 1", due)
	}
}
