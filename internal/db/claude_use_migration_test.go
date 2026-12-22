package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestClaudeUseStartsFromTheGatewayConnectionsInTheLog(t *testing.T) {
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
		if e.Name() < "055" {
			before["m/"+e.Name()] = f
		}
	}
	for mode, want := range map[string]string{"cloudflare": "1:20:40", "own": ""} {
		w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = w.Close() })
		if err := migrate(ctx, w, before, "m"); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`INSERT INTO settings (key, value) VALUES ('signin', '{"mode":"` + mode + `"}')`,
			`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 10),
				(2, 'removed-2@removed.invalid', 'Robin', 10), (3, 'sam@example.com', 'Sam', 10)`,
			// A consent in Archive's own mode, a retired person, one who is gone and an entry naming nobody count for nothing.
			`INSERT INTO security_log (at, user_id, kind, detail) VALUES
				(40, 1, 'claude_connected', '{"via":"cloudflare"}'), (20, 1, 'claude_connected', '{"via":"cloudflare"}'),
				(50, 1, 'signin', '{"via":"cloudflare"}'), (20, 2, 'claude_connected', '{"via":"cloudflare"}'),
				(20, 3, 'claude_connected', '{"client":"Claude"}'), (20, 9, 'claude_connected', '{"via":"cloudflare"}'),
				(20, NULL, 'claude_connected', '{"via":"cloudflare"}')`,
		} {
			if _, err := w.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if err := migrate(ctx, w, upgrade, "m"); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := w.QueryRow(`SELECT COALESCE(group_concat(user_id || ':' || since || ':' || last_used), '') FROM claude_use`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s sign-in: filled with %q, want %q", mode, got, want)
		}
	}
}
