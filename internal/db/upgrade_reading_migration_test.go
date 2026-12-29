package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheUpgradeOwesEveryFiledPDFALookAndAsksForTheRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), w, migrationsBelow(t, "081"), "m"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO collections (id, name) VALUES (1, 'Home'); INSERT INTO users (id, email, created_at) VALUES (1, 'a@example.com', 1)`); err != nil {
		t.Fatal(err)
	}
	for i, mime := range []string{"application/pdf", "image/jpeg"} {
		if _, err := w.Exec(`INSERT INTO documents (id, collection_id, owner_id, sha256, source, mime, created_at, updated_at) VALUES (?, 1, 1, ?, 'upload', ?, 1, 1)`,
			i+1, strings.Repeat(string(rune('a'+i)), 64), mime); err != nil {
			t.Fatal(err)
		}
	}
	_ = w.Close()

	d, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	var owed, release string
	if err := d.R.QueryRow(`SELECT (SELECT group_concat(document_id) FROM notes_unchecked),
		(SELECT count(*) FROM date_release_due)`).Scan(&owed, &release); err != nil {
		t.Fatal(err)
	}
	if owed != "1" || release != "1" {
		t.Errorf("owed a look: %q, releases asked for: %s", owed, release)
	}
}
