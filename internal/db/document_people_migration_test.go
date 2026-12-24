package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestEveryDocumentKeepsItsPersonAndItsHistoryAtTheUpgrade(t *testing.T) {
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
	before := fstest.MapFS{}
	for _, e := range entries {
		if e.Name() < "067" {
			body, err := migrationFiles.ReadFile("migrations/" + e.Name())
			if err != nil {
				t.Fatal(err)
			}
			before["m/"+e.Name()] = &fstest.MapFile{Data: body}
		}
	}
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Household')`,
		`INSERT INTO people (id, name) VALUES (1, 'Alex Example'), (2, 'Sam Example')`,
		`INSERT INTO documents (id, collection_id, owner_id, title, person_id, sha256, source, created_at, updated_at, trashed_at) VALUES
			(1, 1, 1, 'a', 1, printf('%064d', 1), 'upload', 1, 1, NULL), (2, 1, 1, 'b', 2, printf('%064d', 2), 'upload', 1, 1, NULL),
			(3, 1, 1, 'c', NULL, printf('%064d', 3), 'upload', 1, 1, NULL), (4, 1, 1, 'd', 1, printf('%064d', 4), 'upload', 1, 1, 5)`,
		`INSERT INTO history (id, document_id, at, field, old, new) VALUES
			(1, 1, 1, 'person', NULL, '{"id":1,"name":"Alex Example"}'),
			(2, 2, 1, 'person', '{"id":1,"name":"Alex Example","now":{"id":2,"name":"Sam Example"}}', '{"id":2,"name":"Sam Example"}'),
			(3, 3, 1, 'person', '{"id":2,"name":"Sam Example","by_list":true}', NULL),
			(4, 3, 1, 'sender', NULL, '{"id":1,"name":"Acme"}'),
			(5, 3, 1, 'tags', '[]', '[{"id":1,"name":"tax"}]')`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := migrate(ctx, w, migrationFiles, "migrations"); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string][2]string{
		"people": {`SELECT group_concat(document_id || ':' || person_id, ' ' ORDER BY document_id) FROM document_people`, "1:1 2:2 4:1"},
		"history": {`SELECT group_concat(coalesce(old, '-') || ' > ' || coalesce(new, '-'), char(10) ORDER BY id) FROM history`,
			`[] > [{"id":1,"name":"Alex Example"}]
[{"id":1,"name":"Alex Example","now":{"id":2,"name":"Sam Example"}}] > [{"id":2,"name":"Sam Example"}]
[{"id":2,"name":"Sam Example","by_list":true}] > []
- > {"id":1,"name":"Acme"}
[] > [{"id":1,"name":"tax"}]`},
	} {
		var got string
		if err := w.QueryRow(c[0]).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != c[1] {
			t.Errorf("%s:\n got %s\nwant %s", what, got, c[1])
		}
	}
}
