package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestAddingTheSenderRuleKeepsEveryRuleAndWhatPointsToIt(t *testing.T) {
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
		if e.Name() < "033" {
			before["m/"+e.Name()] = f
		}
	}
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = w.Close() })
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO collections (id, name, is_default) VALUES (1, 'Home', 1), (2, 'Alex', 0)`,
		`INSERT INTO collection_rules (id, position, kind, value, collection_id) VALUES
			(3, 1, 'received_at', 'bills@example.com', 2), (5, 0, 'brought_by', '7', 1), (9, 2, 'ai', 'Payslips', 2)`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	const rules = `SELECT group_concat(id || ',' || position || ',' || kind || ',' || value || ',' || collection_id, ';')
		FROM (SELECT * FROM collection_rules ORDER BY id)`
	want := "3,1,received_at,bills@example.com,2;5,0,brought_by,7,1;9,2,ai,Payslips,2"
	var got string
	if err := w.QueryRow(rules).Scan(&got); err != nil || got != want {
		t.Fatalf("rules = %q, %v; want %q", got, err, want)
	}
	if _, err := w.Exec(`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (3, 'sender', 'a@example.com', 2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (4, 'other', 'x', 2)`); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
	if _, err := w.Exec(`DELETE FROM collections WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := w.QueryRow(`SELECT count(*) FROM collection_rules`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rules after removing their collection: %d, %v; want 1", n, err)
	}
}
