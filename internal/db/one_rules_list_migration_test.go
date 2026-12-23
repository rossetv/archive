package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestOneRulesListKeepsTheHouseholdsRulesAfterTheDefaultsThatWereOn(t *testing.T) {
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
		if e.Name() < "061" {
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
	awkward := "Zoë's \"café\";  two  spaces\nand a second line"
	for _, q := range []string{
		`INSERT INTO builtin_rules (id, enabled) VALUES ('money', 0), ('dates', 1)`,
		`INSERT INTO classification_rules (id, position, text) VALUES (7, 1, 'second'), (9, 0, ''), (4, 2, ' ' || char(10))`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Exec(`INSERT INTO classification_rules (id, position, text) VALUES (12, 0, ?)`, awkward); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	rows, err := w.Query(`SELECT id, text FROM classification_rules ORDER BY position, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	var texts, names []string
	for rows.Next() {
		var id int64
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			t.Fatal(err)
		}
		name, _, _ := strings.Cut(text, ":")
		ids, texts, names = append(ids, id), append(texts, text), append(names, name)
	}
	if err := rows.Err(); err != nil || len(texts) != 9 {
		t.Fatalf("rules = %q, %v", texts, err)
	}
	wantNames := []string{"Document date", "Document types", "Needs a look", "People", "Senders", "Tags", "Titles"}
	if !slices.Equal(names[:7], wantNames) {
		t.Errorf("defaults = %q, want %q", names[:7], wantNames)
	}
	if !slices.Equal(ids[7:], []int64{12, 7}) || !slices.Equal(texts[7:], []string{awkward, "second"}) {
		t.Errorf("own rules: ids %v, texts %q", ids[7:], texts[7:])
	}
}
