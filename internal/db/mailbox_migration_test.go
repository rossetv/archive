package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestSeenMailSurvivesBeingKeyedByMailbox(t *testing.T) {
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
		if e.Name() < "013" {
			before["m/"+e.Name()] = f
		}
	}
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO mail_seen VALUES (7, 3, 'id', 'pending', 'held', 100, 2, 50, 60)`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	var got string
	err = w.QueryRow(`SELECT concat_ws('|', mailbox, uidvalidity, uid, message_id, state, outcome, at, attempts, first_failed_at, last_attempt_at) FROM mail_seen`).Scan(&got)
	if err != nil || got != "|7|3|id|pending|held|100|2|50|60" {
		t.Fatalf("row = %q, %v", got, err)
	}
}
