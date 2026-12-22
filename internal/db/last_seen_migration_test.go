package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestLastSeenStartsFromTheNewestSignInOfThatAccount(t *testing.T) {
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
		if e.Name() < "032" {
			before["m/"+e.Name()] = f
		}
	}
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 10), (2, 'sam@example.com', 'Sam', 10)`,
		// The entry at 5 is older than Sam's account; a refused sign-in is no visit.
		`INSERT INTO security_log (at, user_id, kind) VALUES (20, 1, 'signin'), (30, 1, 'claude_connected'), (40, 1, 'signin_failed'), (5, 2, 'signin')`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	var got string
	err = w.QueryRow(`SELECT group_concat(last_seen_at) FROM (SELECT last_seen_at FROM users ORDER BY id)`).Scan(&got)
	if err != nil || got != "30,0" {
		t.Fatalf("last seen = %q, %v; want 30,0", got, err)
	}
}
