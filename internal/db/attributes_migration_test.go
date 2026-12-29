package db_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/db/dbtest"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// table is every row of a table, in the columns it had when first read.
type table struct {
	columns string
	rows    []string
}

func read(t *testing.T, q *sql.DB, name, columns string) table {
	t.Helper()
	rows, err := q.Query("SELECT " + columns + ` FROM "` + name + `"`) //nolint:gosec // names come from sqlite_master
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	out := table{columns: columns}
	values := make([]any, len(cols))
	for i := range values {
		values[i] = new(any)
	}
	for rows.Next() {
		if err := rows.Scan(values...); err != nil {
			t.Fatal(err)
		}
		var row strings.Builder
		for _, v := range values {
			fmt.Fprintf(&row, "%#v|", *v.(*any))
		}
		out.rows = append(out.rows, row.String())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out.rows)
	return out
}

func strs(t *testing.T, q *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := q.Query(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestUpgradeKeepsEveryRow(t *testing.T) {
	path := dbtest.BeforeAttributes(t)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]table{}
	for _, name := range strs(t, raw, `SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name <> 'schema_migrations'`) {
		columns := strs(t, raw, `SELECT '"' || name || '"' FROM pragma_table_info(?)`, name)
		before[name] = read(t, raw, name, strings.Join(columns, ", "))
	}
	ruleNames := `SELECT substr(text, 1, instr(text, ':') - 1) FROM classification_rules ORDER BY 1`
	rulesBefore := strs(t, raw, ruleNames)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	// Alex's library changed the Senders default and deleted the Tags one.
	rulesAfter := strs(t, d.R, ruleNames)
	gone := slices.DeleteFunc(slices.Clone(rulesBefore), func(n string) bool { return slices.Contains(rulesAfter, n) })
	if !slices.Equal(gone, []string{"Document types", "People"}) || len(rulesAfter) != len(rulesBefore)-1 { // two moved out, one about dates came in
		t.Errorf("rules gone: %q of %q", gone, rulesBefore)
	}
	for _, name := range slices.Sorted(maps.Keys(before)) {
		was := before[name]
		is := read(t, d.R, name, was.columns)
		if name == "classification_rules" {
			is.rows = slices.DeleteFunc(is.rows, func(r string) bool { return strings.Contains(r, `"Dates in text: `) })
			was.rows = slices.DeleteFunc(was.rows, func(r string) bool {
				return strings.Contains(r, `"Document types: `) || strings.Contains(r, `"People: `)
			})
			// Their default wording has changed since.
			reworded := func(r string) bool {
				return strings.Contains(r, `"Needs a look: `) || strings.Contains(r, `"Titles: `)
			}
			was.rows, is.rows = slices.DeleteFunc(was.rows, reworded), slices.DeleteFunc(is.rows, reworded)
		}
		if !slices.Equal(was.rows, is.rows) {
			t.Errorf("%s: %d rows before, %d after, and they differ", name, len(was.rows), len(is.rows))
		}
	}
	if got := strs(t, d.R, `PRAGMA integrity_check`); !slices.Equal(got, []string{"ok"}) {
		t.Errorf("integrity_check: %q", got)
	}
	if got := strs(t, d.R, `SELECT "table" FROM pragma_foreign_key_check`); len(got) != 0 {
		t.Errorf("foreign_key_check: %q", got)
	}
}

// named is what a history entry records of one value, followed to what it is
// called now.
type named struct {
	Name string `json:"name"`
	Now  *named `json:"now"`
}

// recorded is the names a history entry of a list says were there before it.
func recorded(t *testing.T, old sql.NullString) []string {
	t.Helper()
	list := []named{}
	switch {
	case !old.Valid:
	case strings.HasPrefix(old.String, "["):
		if err := json.Unmarshal([]byte(old.String), &list); err != nil {
			t.Fatal(err)
		}
	default:
		var one *named
		if err := json.Unmarshal([]byte(old.String), &one); err != nil {
			t.Fatal(err)
		}
		if one != nil {
			list = append(list, *one)
		}
	}
	out := []string{}
	for _, n := range list {
		for n.Now != nil {
			n = *n.Now
		}
		out = append(out, n.Name)
	}
	slices.Sort(out)
	return out
}

// onDocument reads the names a document carries, by history field.
var onDocument = map[string]string{
	"sender": `SELECT v.name FROM documents d JOIN senders v ON v.id = d.sender_id WHERE d.id = ? ORDER BY 1`,
	"type":   `SELECT v.name FROM documents d JOIN types v ON v.id = d.type_id WHERE d.id = ? ORDER BY 1`,
	"tags":   `SELECT v.name FROM document_tags j JOIN tags v ON v.id = j.tag_id WHERE j.document_id = ? ORDER BY 1`,
	"person": `SELECT v.name FROM document_people j JOIN people v ON v.id = j.person_id WHERE j.document_id = ? ORDER BY 1`,
}

func TestEveryChangeMadeBeforeTheUpgradeCanStillBeUndone(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.BeforeAttributes(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	alex := authz.Principal{UserID: 1, AllCollections: true,
		Perms: authz.View | authz.Edit | authz.Trash | authz.Restore | authz.ManageSettings}

	values := &taxonomy.Service{DB: d, Reindex: store.Reindex}
	tables := map[string]string{"sender": "senders", "type": "types", "tag": "tags", "person": "people"}
	changes := strs(t, d.R, `SELECT json_object('batch', batch, 'kind', kind, 'name', old_name) FROM value_changes
		WHERE action <> 'undo' AND undone_at IS NULL ORDER BY id DESC`)
	if len(changes) != 23 {
		t.Fatalf("%d changes to undo", len(changes))
	}
	for _, c := range changes {
		var change struct{ Batch, Kind, Name string }
		if err := json.Unmarshal([]byte(c), &change); err != nil {
			t.Fatal(err)
		}
		if _, err := values.Undo(ctx, alex, change.Batch); err != nil {
			t.Fatalf("undo %s: %v", c, err)
		}
		if got := strs(t, d.R, "SELECT name FROM "+tables[change.Kind]+" WHERE name = ?", change.Name); len(got) != 1 {
			t.Errorf("undo %s: the name is not back", c)
		}
	}

	documents := store.New(d)
	ids := strs(t, d.R, `SELECT id FROM history WHERE undone_at IS NULL ORDER BY id DESC`)
	undone, refused := 0, 0
	for _, id := range ids {
		var historyID, document int64
		var field string
		var old, now sql.NullString
		if err := d.R.QueryRow(`SELECT id, document_id, field, old, new FROM history WHERE id = ? AND undone_at IS NULL`, id).
			Scan(&historyID, &document, &field, &old, &now); errors.Is(err, sql.ErrNoRows) {
			continue // taken back together with a later one
		} else if err != nil {
			t.Fatal(err)
		}
		if _, err := documents.Undo(ctx, alex, historyID); errors.Is(err, store.ErrInvalid) && strings.Contains(err.Error(), "cannot be undone") {
			refused++
			continue
		} else if err != nil {
			t.Fatalf("undo entry %d, %s of document %d: %v", historyID, field, document, err)
		}
		undone++
		query, ok := onDocument[field]
		if !ok {
			continue
		}
		// What the change took off is back and what it put on is gone; a list
		// may carry names that other changes gave it.
		got := strs(t, d.R, query, document)
		was, set := recorded(t, old), recorded(t, now)
		for _, n := range was {
			if !slices.Contains(set, n) && !slices.Contains(got, n) {
				t.Errorf("entry %d: %s of document %d = %q, without %q", historyID, field, document, got, n)
			}
		}
		for _, n := range set {
			if !slices.Contains(was, n) && slices.Contains(got, n) {
				t.Errorf("entry %d: %s of document %d = %q, still with %q", historyID, field, document, got, n)
			}
		}
	}
	// The one refusal is of the fixture's own making and stands before the upgrade too.
	if refused != 1 || undone < 150 {
		t.Errorf("%d undone, %d refused", undone, refused)
	}
}
