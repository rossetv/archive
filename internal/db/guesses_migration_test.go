package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

func TestTheUpgradeForGuessesMarksNoPaperOfBeforeAndTakesNoOtherState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	if err := migrate(context.Background(), w, migrationsBelow(t, "091"), "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range slices.Clone(aDocument) {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	d := upgrade(t, path)

	if n := one[int](t, d, `SELECT COUNT(*) FROM document_guessed`); n != 0 {
		t.Errorf("%d guesses from before", n)
	}
	exec(t, d, `INSERT INTO document_guessed VALUES (1, 'sender', 'guessed'), (1, 'type', 'empty')`)
	if _, err := d.W.Exec(`INSERT INTO document_guessed VALUES (1, 'date', 'sure')`); err == nil {
		t.Error("another state was taken")
	}
}
