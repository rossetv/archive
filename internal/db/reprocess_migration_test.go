package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// beforeReprocess is a database as version 75 left it, with setup run on it,
// closed. It returns its path.
func beforeReprocess(t *testing.T, setup ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	w.SetMaxOpenConns(1)
	if err := migrate(context.Background(), w, migrationsBelow(t, "076"), "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range setup {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return path
}

// everyRow is the rows of every table, and the indexes and triggers.
func everyRow(t *testing.T, path string) map[string][]string {
	t.Helper()
	w, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	read := func(q string) (out []string) {
		rows, err := w.Query(q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		defer func() { _ = rows.Close() }()
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		values := make([]any, len(cols))
		for i := range values {
			values[i] = new(any)
		}
		for rows.Next() {
			if err := rows.Scan(values...); err != nil {
				t.Fatal(err)
			}
			var row strings.Builder
			for i, v := range values {
				// A later migration puts another column in its place.
				if cols[i] == "ask" {
					continue
				}
				fmt.Fprintf(&row, "%#v|", *v.(*any))
			}
			out = append(out, row.String())
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := map[string][]string{"schema": read(`SELECT name, sql FROM sqlite_master WHERE type IN ('index', 'trigger') AND sql IS NOT NULL`)}
	rows, err := w.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite%' AND name NOT LIKE '%fts%'
		AND name <> 'schema_migrations'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	_ = rows.Close()
	for _, n := range names {
		out[n] = read(`SELECT * FROM "` + n + `"`)
	}
	return out
}

func TestTheUpgradeForReprocessingKeepsEveryRowButTheFillsProgress(t *testing.T) {
	path := beforeReprocess(t, append(slices.Clone(aDocument),
		`INSERT INTO senders (id, name) VALUES (1, 'Acme Energy')`,
		`UPDATE documents SET sender_id = 1, title = 'Bill', set_by_person = 1`,
		`INSERT INTO attributes (id, key, name, kind, position, made_at, deleted_at) VALUES (20, 'a20', 'Club', 'one', 20, 5, NULL), (21, 'a21', 'Old', 'text', 21, 5, 6)`,
		`UPDATE attributes SET merged_into = 20 WHERE id = 21`,
		`INSERT INTO attribute_values (id, attribute_id, name) VALUES (7, 20, 'Chess')`,
		`INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (1, 20, 7, 1)`,
		`INSERT INTO document_details (document_id, attribute_id, text) VALUES (1, 21, 'kept')`,
		`INSERT INTO document_by_hand VALUES (1, 20)`,
		`INSERT INTO attribute_collections VALUES (20, 1)`,
		`INSERT INTO attribute_fills (attribute_id, document_id, tries, after) VALUES (20, 1, 1, 9)`,
		`INSERT INTO attribute_filled VALUES (20, 1)`,
		`INSERT INTO attribute_aliases (attribute_id, name, value_id) SELECT id, 'Acme', 1 FROM attributes WHERE builtin = 'sender'`,
		`INSERT INTO history (document_id, at, user_id, field, old, new) VALUES (1, 1, 1, 'a20', NULL, '{"id":7,"name":"Chess"}')`,
		// Ids above every row, which must not come back.
		`UPDATE sqlite_sequence SET seq = 300 WHERE name = 'attributes'`,
	)...)
	before := everyRow(t, path)
	d := upgrade(t, path)
	after := everyRow(t, path)

	// How far a fill had come goes, with its index; what it still has to do stays.
	if _, ok := after["attribute_filled"]; ok {
		t.Error("attribute_filled is still there")
	}
	delete(before, "attribute_filled")
	before["schema"] = slices.DeleteFunc(before["schema"], func(row string) bool {
		// A later migration rebuilds documents_facets with one more column.
		return strings.Contains(row, "attribute_filled_document") || strings.Contains(row, "documents_facets")
	})

	// Its default wording has changed since.
	for i, row := range before["classification_rules"] {
		if at := strings.Index(row, `"Titles: `); at >= 0 {
			before["classification_rules"][i] = row[:at+len(`"Titles: `)]
		}
	}

	added := map[string]int{"attributes": 1, "attribute_values": 2, "classification_rules": 1}
	for name, rows := range before {
		for _, row := range rows {
			// A later migration's columns come last.
			if !slices.ContainsFunc(after[name], func(got string) bool { return strings.HasPrefix(got, row) }) {
				t.Errorf("%s lost %s", name, row)
			}
		}
		if name != "schema" && len(after[name]) != len(rows)+added[name] {
			t.Errorf("%s: %d rows, was %d", name, len(after[name]), len(rows))
		}
	}
	if id := one[int](t, d, `SELECT id FROM attributes WHERE builtin = 'origin'`); id != 301 {
		t.Errorf("origin has id %d, want one above 300", id)
	}
	got := one[string](t, d, `SELECT concat_ws('|', key, name, kind, enabled, unsure, everywhere, position) FROM attributes WHERE builtin = 'origin'`)
	if got != "origin|Origin|one|0|leave|1|22" {
		t.Errorf("origin is %s", got)
	}
	got = one[string](t, d, `SELECT group_concat(o.which || '=' || v.name, ',') FROM origin_values o JOIN attribute_values v ON v.id = o.value_id AND v.name = o.name`)
	if got != "digital=Digital-born,scanned=Scanned" {
		t.Errorf("values %s", got)
	}
}

func TestAnAttributeOfTheHouseholdsNamedOriginKeepsItsName(t *testing.T) {
	for deleted, want := range map[string]string{"NULL": "Digital or scanned", "5": "Origin"} {
		d := upgrade(t, beforeReprocess(t,
			`INSERT INTO attributes (id, key, name, kind, position, made_at, deleted_at) VALUES (20, 'a20', 'ORIGIN', 'one', 20, 0, `+deleted+`)`))
		if got := one[string](t, d, `SELECT name FROM attributes WHERE builtin = 'origin'`); got != want {
			t.Errorf("deleted at %s: ours is called %q, want %q", deleted, got, want)
		}
	}
}
