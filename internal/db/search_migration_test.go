package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestTheUpgradeForSearchMarksTheVectorsItFindsAsOfTheOldKind(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	if err := migrate(ctx, w, migrationsBelow(t, "079"), "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range append(append([]string{}, aDocument...),
		`INSERT INTO embeddings VALUES (1, 0, 1, 'm', 1.0, x'00')`,
		`INSERT INTO fts (rowid, text) VALUES (100001, 'boiler')`) {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if prep := one[int](t, d, `SELECT prep FROM embeddings`); prep != 1 {
		t.Errorf("an old vector has prep %d", prep)
	}
	if term := one[string](t, d, `SELECT term FROM fts_words WHERE term = 'boiler'`); term != "boiler" {
		t.Errorf("term %q", term)
	}
	exec(t, d, `INSERT INTO passages VALUES (1, 0, 1, 'm', 7, 'a line', 1.0, x'00')`)
	exec(t, d, `DELETE FROM documents`)
	if n := one[int](t, d, `SELECT COUNT(*) FROM passages`); n != 0 {
		t.Errorf("%d passages of a deleted document", n)
	}
}
