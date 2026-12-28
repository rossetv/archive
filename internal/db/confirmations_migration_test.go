package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestMailHeldBeforeThereWereKindsIsAMailboxs(t *testing.T) {
	t.Parallel()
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
		if e.Name() < "075" {
			before["m/"+e.Name()] = f
		}
	}
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO held_mail (from_addr, subject, received_at, blob_sha256, size, attachments, expires_at)
		VALUES ('stranger@example.net', 'Water bill', 1, ?, 1, '[]', 2)`, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	var kind string
	if err := w.QueryRow(`SELECT kind FROM held_mail`).Scan(&kind); err != nil || kind != "imap" {
		t.Fatalf("kind = %q, %v", kind, err)
	}
}
