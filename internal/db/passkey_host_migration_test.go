package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestExistingPasskeysTakeTheHostOfTheSavedPublicAddress(t *testing.T) {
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
		if e.Name() < "031" {
			before["m/"+e.Name()] = f
		}
	}
	for saved, want := range map[string]string{
		`"https://Docs.example.com:8443"`: "docs.example.com",
		`"http://localhost:8080"`:         "localhost",
		`"https://docs.example.com"`:      "docs.example.com",
		"":                                "",
	} {
		w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = w.Close() })
		if err := migrate(ctx, w, before, "m"); err != nil {
			t.Fatal(err)
		}
		if saved != "" {
			if _, err := w.Exec(`INSERT INTO settings (key, value) VALUES ('public_url', ?)`, saved); err != nil {
				t.Fatal(err)
			}
		}
		for _, q := range []string{
			`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 1)`,
			`INSERT INTO passkeys (user_id, credential_id, public_key, created_at) VALUES (1, x'01', x'02', 1)`,
		} {
			if _, err := w.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if err := migrate(ctx, w, upgrade, "m"); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := w.QueryRow(`SELECT host FROM passkeys`).Scan(&got); err != nil || got != want {
			t.Errorf("saved %s: host = %q, %v; want %q", saved, got, err, want)
		}
	}
}
