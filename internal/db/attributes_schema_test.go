package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// migrationsBelow is the migrations up to, not including, the version.
func migrationsBelow(t *testing.T, version string) fstest.MapFS {
	t.Helper()
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	out := fstest.MapFS{}
	for _, e := range entries {
		if e.Name() >= version {
			continue
		}
		body, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out["m/"+e.Name()] = &fstest.MapFile{Data: body}
	}
	return out
}

// beforeAttributes is a new database as the version before attributes left it,
// with setup run on it, closed. It returns its path.
func beforeAttributes(t *testing.T, setup ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	w.SetMaxOpenConns(1)
	if err := migrate(context.Background(), w, migrationsBelow(t, "070"), "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range setup {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return path
}

func upgrade(t *testing.T, path string) *DB {
	t.Helper()
	d, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func one[T any](t *testing.T, d *DB, q string, args ...any) T {
	t.Helper()
	var v T
	if err := d.W.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

// aDocument is the least a document needs, as setup statements.
var aDocument = []string{
	`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
	`INSERT INTO collections (id, name) VALUES (1, 'Home')`,
	`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at)
		VALUES (1, 1, 1, '` + strings.Repeat("a", 64) + `', 'upload', 1, 1)`,
}

func TestUpgradeMovesADefaultRuleToItsAttributeOnlyWhereTheListStillHoldsIt(t *testing.T) {
	const older = `'People: The person is the individual the document is mainly about or issued to, such as the policy holder, the patient or the employee. Reuse an existing person when the name matches. Leave it empty for documents about a household or a company, or when no one is named.'`
	fresh := []string{"sender", "type", "person", "tag"}
	for name, c := range map[string]struct {
		setup []string
		full  []string // the attributes that get the whole default as their rule
		list  int      // rules left in the list
	}{
		"a new install":                {nil, fresh, 5},
		"the People rule as first out": {[]string{`UPDATE classification_rules SET text = ` + older + ` WHERE text LIKE 'People:%'`}, fresh, 5},
		"a changed Senders rule": {
			[]string{`UPDATE classification_rules SET text = text || ' Always.' WHERE text LIKE 'Senders:%'`},
			[]string{"type", "person", "tag"}, 6,
		},
		"a deleted Tags rule and one of their own": {
			[]string{
				`DELETE FROM classification_rules WHERE text LIKE 'Tags:%'`,
				`INSERT INTO classification_rules (position, text) VALUES (1, 'Receipts from Acme Energy are bills.')`,
			},
			[]string{"sender", "type", "person"}, 6,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := upgrade(t, beforeAttributes(t, c.setup...))
			for _, builtin := range fresh {
				var rule, line string
				if err := d.W.QueryRow(`SELECT rule, line FROM attributes WHERE builtin = ?`, builtin).Scan(&rule, &line); err != nil {
					t.Fatal(err)
				}
				if full := slices.Contains(c.full, builtin); full == (rule == line+".") {
					t.Errorf("%s: rule = %q, want the full default: %v", builtin, rule, full)
				}
			}
			if n := one[int](t, d, `SELECT COUNT(*) FROM classification_rules`); n != c.list {
				t.Errorf("%d rules left, want %d", n, c.list)
			}
		})
	}
}

func TestAnIDOfAListIsNeverGivenOutAgain(t *testing.T) {
	history := func(field, value string) string {
		return `INSERT INTO history (document_id, at, field, old, new) VALUES (1, 1, '` + field + `', ` + value + `, NULL)`
	}
	// In each, the highest id was merged or taken away and only a record remembers it.
	d := upgrade(t, beforeAttributes(t, append(slices.Clone(aDocument),
		`INSERT INTO senders (id, name) VALUES (1, 'Acme Energy')`,
		`INSERT INTO value_changes (batch, at, via_claude, kind, action, old_id, old_name, new_id, new_name, documents)
			VALUES ('b', 1, 0, 'sender', 'merge', 5, 'Acme', 1, 'Acme Energy', 0)`,
		history("type", `'{"id":9,"name":"Bill"}'`),
		history("tags", `'[{"id":11,"name":"tax"}]'`),
		history("person", `'[{"id":3,"name":"Alex","now":{"id":13,"name":"Sam"}}]'`),
	)...))
	for table, seen := range map[string]int64{"senders": 5, "types": 9, "tags": 11, "people": 13} {
		exec(t, d, `INSERT INTO `+table+` (name) VALUES ('Globex Water')`)
		if id := one[int64](t, d, `SELECT id FROM `+table+` WHERE name = 'Globex Water'`); id <= seen {
			t.Errorf("%s gave id %d, though %d was seen", table, id, seen)
		}
		exec(t, d, `DELETE FROM `+table+` WHERE name = 'Globex Water'`)
		exec(t, d, `INSERT INTO `+table+` (name) VALUES ('Umbrella Bank')`)
		if id := one[int64](t, d, `SELECT id FROM `+table+` WHERE name = 'Umbrella Bank'`); id <= seen+1 {
			t.Errorf("%s gave id %d again", table, id)
		}
	}
}

func TestAnAliasGoesWithItsValue(t *testing.T) {
	d := open(t)
	exec(t, d, `INSERT INTO senders (id, name) VALUES (1, 'Acme Energy'), (2, 'Umbrella Bank')`)
	exec(t, d, `INSERT INTO types (id, name) VALUES (1, 'Bill')`)
	exec(t, d, `INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (20, 'a20', 'Club', 'one', 20, 0)`)
	exec(t, d, `INSERT INTO attribute_values (id, attribute_id, name) VALUES (901, 20, 'Chess club')`)
	exec(t, d, `INSERT INTO attribute_aliases (attribute_id, name, value_id)
		SELECT id, 'Acme', IIF(id = 20, 901, 1) FROM attributes WHERE builtin IN ('sender', 'type') OR id = 20`)
	for _, table := range []string{"senders", "attribute_values"} {
		exec(t, d, `DELETE FROM `+table+` WHERE id IN (1, 901)`)
	}
	rows := one[string](t, d, `SELECT group_concat(COALESCE(a.builtin, a.key)) FROM attribute_aliases s JOIN attributes a ON a.id = s.attribute_id`)
	if rows != "type" {
		t.Errorf("aliases left of %q, want only the type's", rows)
	}
}

func TestADocumentHoldsOneValueOfAOneValueAttribute(t *testing.T) {
	d := open(t)
	for _, q := range aDocument {
		exec(t, d, q)
	}
	exec(t, d, `INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (20, 'a20', 'Club', 'one', 20, 0)`)
	exec(t, d, `INSERT INTO attribute_values (id, attribute_id, name) VALUES (901, 20, 'Chess'), (902, 20, 'Judo')`)
	exec(t, d, `INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (1, 20, 901, 1)`)
	if _, err := d.W.Exec(`INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (1, 20, 902, 1)`); err == nil {
		t.Error("a second value was taken")
	}
	// Nor can a value stand under another attribute.
	exec(t, d, `INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (21, 'a21', 'Team', 'several', 21, 0)`)
	if _, err := d.W.Exec(`INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (1, 21, 902, 0)`); err == nil {
		t.Error("another attribute's value was taken")
	}
}

func TestADeletedDocumentLeavesNoRowBehind(t *testing.T) {
	d := open(t)
	for _, q := range aDocument {
		exec(t, d, q)
	}
	for _, q := range []string{
		`INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (20, 'a20', 'Club', 'one', 20, 0)`,
		`INSERT INTO attribute_values (id, attribute_id, name) VALUES (901, 20, 'Chess')`,
		`INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (1, 20, 901, 1)`,
		`INSERT INTO document_details (document_id, attribute_id, text) VALUES (1, 20, 'x')`,
		`INSERT INTO document_by_hand VALUES (1, 20)`,
		`INSERT INTO attribute_moves (batch, what, document_id) VALUES ('b', 'value', 1)`,
		`INSERT INTO attribute_fills (attribute_id, document_id) VALUES (20, 1)`,
		`INSERT INTO held_questions VALUES (1, 'retry', 'r', '[]', 1, 1)`,
		`INSERT INTO document_guessed VALUES (1, 'a20', 'guessed')`,
		`DELETE FROM documents`,
	} {
		exec(t, d, q)
	}
	for _, table := range []string{"document_values", "document_details", "document_by_hand", "attribute_moves", "attribute_fills", "held_questions", "document_guessed"} {
		if n := one[int](t, d, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Errorf("%s kept %d rows", table, n)
		}
	}
}

func TestADatabaseOfANewerArchiveIsRefusedUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	d, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, `INSERT INTO schema_migrations VALUES (999, '999_later.sql', 0)`)
	// An upgrade this version would apply, were it not for the newer one.
	exec(t, d, `DELETE FROM schema_migrations WHERE version = 1`)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if d, err := Open(context.Background(), path); err == nil {
		_ = d.Close()
		t.Fatal("opened")
	} else if !strings.Contains(err.Error(), "newer Archive") {
		t.Errorf("err = %v", err)
	}
}

func copies(t *testing.T, path string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(filepath.Dir(path), "backup", "*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func version(t *testing.T, path string) string {
	t.Helper()
	w, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	var v int
	if err := w.QueryRow(`SELECT max(version) FROM schema_migrations`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return strconv.Itoa(v)
}

func TestTheUpgradeFirstCopiesADatabaseThatHasDocuments(t *testing.T) {
	path := beforeAttributes(t, aDocument...)
	day := time.Now().Format("20060102")
	upgrade(t, path)
	found := copies(t, path)
	if len(found) != 1 || !strings.HasPrefix(filepath.Base(found[0]), "archive-before-attributes-") ||
		filepath.Base(found[0]) < "archive-before-attributes-"+day {
		t.Fatalf("copies = %q", found)
	}
	if v := version(t, found[0]); v != "69" {
		t.Errorf("the copy is at %s", v)
	}
	// A later start writes no other.
	if err := os.Remove(found[0]); err != nil {
		t.Fatal(err)
	}
	upgrade(t, path)
	if found := copies(t, path); len(found) != 0 {
		t.Errorf("copied again: %q", found)
	}
}

func TestAnUpgradeOfAnEmptyArchiveWritesNoCopy(t *testing.T) {
	path := beforeAttributes(t)
	upgrade(t, path)
	if found := copies(t, path); len(found) != 0 {
		t.Errorf("copies = %q", found)
	}
}

func TestAnUpgradeThatCannotBeCopiedIsNotMade(t *testing.T) {
	path := beforeAttributes(t, aDocument...)
	// A file where the folder of the copy belongs.
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "backup"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := Open(context.Background(), path); err == nil {
		_ = d.Close()
		t.Fatal("upgraded without a copy")
	}
	if v := version(t, path); v != "69" {
		t.Errorf("the database is at %s", v)
	}
}
