package attributes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/db"
)

func open(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func exec(t *testing.T, d *db.DB, q ...string) {
	t.Helper()
	for _, s := range q {
		if _, err := d.W.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func load(t *testing.T, d *db.DB) Set {
	t.Helper()
	s, err := Load(context.Background(), d.R)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(t *testing.T, s Set, key string) Attribute {
	t.Helper()
	a, ok := s.ByKey(key)
	if !ok {
		t.Fatalf("no %q", key)
	}
	return a
}

func write(t *testing.T, d *db.DB, fn func(tx *sql.Tx) error) {
	t.Helper()
	if err := d.Write(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func TestANewArchiveHoldsTheReadyMadeOnes(t *testing.T) {
	d := open(t)
	got, want := load(t, d), Ready()
	if len(got) != 12 || len(want) != 12 {
		t.Fatalf("%d in the database, %d ready-made", len(got), len(want))
	}
	for i := range got {
		g, w := got[i], want[i]
		g.ID = 0
		if g.Key != w.Key || g.Builtin != w.Builtin || g.Name != w.Name || g.Kind != w.Kind || g.Rule != w.Rule || g.Line != w.Line ||
			g.Enabled != w.Enabled || g.Unsure != w.Unsure || !g.Everywhere || g.OnRows != w.OnRows || g.Position != w.Position {
			t.Errorf("database %+v\nready-made %+v", g, w)
		}
	}
	on := []string{}
	for _, a := range got {
		if got.On(a.Key) {
			on = append(on, a.Key)
		}
	}
	if !slices.Equal(on, []string{"sender", "type", "person", "tag", "note"}) {
		t.Errorf("on: %v", on)
	}
}

func TestOnlyWhatIsEnabledAndNotDeletedIsOnAndAppliesWhereItIsLimitedTo(t *testing.T) {
	d := open(t)
	exec(t, d,
		`INSERT INTO collections (id, name) VALUES (1, 'Home'), (2, 'School')`,
		`UPDATE attributes SET everywhere = 0 WHERE key = 'type'`,
		`INSERT INTO attribute_collections SELECT id, 2 FROM attributes WHERE key = 'type'`,
		`UPDATE attributes SET everywhere = 0 WHERE key = 'person'`,
		`UPDATE attributes SET deleted_at = 1 WHERE key = 'tag'`,
		`UPDATE attributes SET enabled = 0 WHERE key = 'note'`)
	s := load(t, d)
	for _, key := range []string{"tag", "note", "account", "missing"} {
		if s.On(key) {
			t.Errorf("%s is on", key)
		}
	}
	if _, ok := s.ByKey("tag"); !ok {
		t.Error("a deleted attribute cannot be looked up")
	}
	keys := func(s Set) (out []string) {
		for _, a := range s {
			out = append(out, a.Key)
		}
		return out
	}
	// People is limited to no collection at all.
	if got := keys(s.Applies(1)); !slices.Equal(got, []string{"sender"}) {
		t.Errorf("collection 1: %v", got)
	}
	if got := keys(s.Applies(2)); !slices.Equal(got, []string{"sender", "type"}) {
		t.Errorf("collection 2: %v", got)
	}
}

func TestEachListReadsItsOwnValuesAndLinks(t *testing.T) {
	d := open(t)
	exec(t, d,
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home')`,
		`INSERT INTO senders (id, name) VALUES (1, 'Acme Energy')`,
		`INSERT INTO types (id, name) VALUES (2, 'Bill')`,
		`INSERT INTO people (id, name) VALUES (3, 'Alex')`,
		`INSERT INTO tags (id, name) VALUES (4, 'tax')`,
		`INSERT INTO documents (id, collection_id, owner_id, sender_id, type_id, sha256, source, created_at, updated_at)
			VALUES (7, 1, 1, 1, 2, printf('%064d', 1), 'upload', 1, 1), (8, 1, 1, NULL, NULL, printf('%064d', 2), 'upload', 1, 1)`,
		`INSERT INTO document_people VALUES (7, 3)`,
		`INSERT INTO document_tags VALUES (7, 4)`,
		`INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (20, 'a20', 'Club', 'several', 20, 0), (21, 'a21', 'Team', 'several', 21, 0)`,
		`INSERT INTO attribute_values (id, attribute_id, name) VALUES (5, 20, 'Chess club'), (6, 21, 'Under-12s')`,
		`INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (7, 20, 5, 0), (7, 21, 6, 0)`)
	s := load(t, d)
	for key, want := range map[string]string{
		"sender": "Acme Energy", "type": "Bill", "person": "Alex", "tag": "tax", "a20": "Chess club",
	} {
		src := get(t, s, key).Source()
		rows, err := d.R.Query("SELECT l.document_id, v.name FROM " + src.Links + " l JOIN " + src.Values + " v ON v.id = l.value_id")
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		var got []string
		for rows.Next() {
			var doc int64
			var name string
			if err := rows.Scan(&doc, &name); err != nil || doc != 7 {
				t.Fatalf("%s: document %d, %v", key, doc, err)
			}
			got = append(got, name)
		}
		_ = rows.Close()
		if !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %v", key, got)
		}
	}
}

func TestANameIsFoundAmongTheValuesFirstThenTheOtherNames(t *testing.T) {
	d := open(t)
	exec(t, d, `INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (20, 'a20', 'Club', 'one', 20, 0)`)
	s := load(t, d)
	ctx := context.Background()
	for _, key := range []string{"sender", "a20"} {
		a := get(t, s, key)
		var first, second int64
		write(t, d, func(tx *sql.Tx) error {
			var err error
			if first, err = Upsert(ctx, tx, a, "Acme Energy"); err != nil {
				return err
			}
			if second, err = Upsert(ctx, tx, a, "Umbrella Bank"); err != nil {
				return err
			}
			return AddAlias(ctx, tx, a, "ACME Énergie", first, "batch")
		})
		find := func(name string) (int64, error) { return Find(ctx, d.R, a, name) }
		for _, name := range []string{"acme energy", " Acme Energy ", "acme énergie"} {
			if id, err := find(name); err != nil || id != first {
				t.Errorf("%s: %q = %d, %v", key, name, id, err)
			}
		}
		write(t, d, func(tx *sql.Tx) error {
			// An alias that is also another value's name: the value wins.
			if err := AddAlias(ctx, tx, a, "umbrella bank", first, "batch"); err != nil {
				return err
			}
			id, err := Upsert(ctx, tx, a, "ACME Énergie")
			if err != nil || id != first {
				t.Errorf("%s: an alias made a value: %d, %v", key, id, err)
			}
			return nil
		})
		if id, err := find("Umbrella Bank"); err != nil || id != second {
			t.Errorf("%s: the value lost to an alias: %d, %v", key, id, err)
		}
		write(t, d, func(tx *sql.Tx) error { return DropAlias(ctx, tx, a, "acme ÉNERGIE") })
		if _, err := find("ACME Énergie"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("%s: the alias is still there: %v", key, err)
		}
	}
	// Another attribute's names are not this one's.
	if _, err := Find(ctx, d.R, get(t, s, "type"), "Acme Energy"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("found in the types: %v", err)
	}
}

func TestAnEmptyNameMakesNoValue(t *testing.T) {
	d := open(t)
	a := get(t, load(t, d), "sender")
	err := d.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := Upsert(context.Background(), tx, a, "  ")
		return err
	})
	if err == nil {
		t.Error("an empty name was taken")
	}
}

func TestHistoryCallsTagsByTheirOwnWord(t *testing.T) {
	for key, field := range map[string]string{"tag": "tags", "person": "person", "sender": "sender", "a14": "a14"} {
		if got := HistoryField(key); got != field {
			t.Errorf("HistoryField(%q) = %q", key, got)
		}
		if got := KeyOfHistoryField(field); got != key {
			t.Errorf("KeyOfHistoryField(%q) = %q", field, got)
		}
	}
}

func TestAnAttributeIsCalledByItsWordUntilItIsRenamed(t *testing.T) {
	d := open(t)
	exec(t, d,
		`UPDATE attributes SET name = 'Who sent it' WHERE key = 'sender'`,
		`INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (20, 'a20', 'Chess Club', 'one', 20, 0)`)
	s := load(t, d)
	for field, want := range map[string]string{
		"type": "type", "person": "people", "tags": "tags", "note": "note", // default names
		"sender": "Who sent it", "a20": "Chess Club", "account": "Account",
		"title": "title", "a99": "a99", // not attributes
	} {
		if got := s.Word(field); got != want {
			t.Errorf("Word(%q) = %q, want %q", field, got, want)
		}
	}
}

func TestOnlyOriginIsFilledInByArchive(t *testing.T) {
	for _, a := range Ready() {
		if a.ByArchive() != (a.Key == "origin") {
			t.Errorf("%s: by Archive = %v", a.Key, a.ByArchive())
		}
	}
}

func TestAValueOfOriginIsFoundThroughARenameAMergeAndADeletion(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	value := func(digital bool) (id int64) {
		t.Helper()
		write(t, d, func(tx *sql.Tx) (err error) {
			id, err = OriginValue(ctx, tx, digital)
			return err
		})
		return id
	}
	name := func(id int64) (n string) {
		t.Helper()
		if err := d.R.QueryRow(`SELECT name FROM attribute_values WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	digital, scanned := value(true), value(false)
	if name(digital) != "Digital-born" || name(scanned) != "Scanned" {
		t.Fatalf("%q and %q", name(digital), name(scanned))
	}
	exec(t, d, `UPDATE attribute_values SET name = 'On paper' WHERE name = 'Scanned'`)
	if got := value(false); got != scanned {
		t.Errorf("renamed: %d, want %d", got, scanned)
	}
	// Merged into another value, which keeps the name as an alias.
	exec(t, d,
		`INSERT INTO attribute_values (id, attribute_id, name) SELECT 900, id, 'Paper' FROM attributes WHERE key = 'origin'`,
		`DELETE FROM attribute_values WHERE name = 'On paper'`,
		`INSERT INTO attribute_aliases (attribute_id, name, value_id) SELECT id, 'On paper', 900 FROM attributes WHERE key = 'origin'`)
	if got := value(false); got != 900 {
		t.Errorf("merged: %d, want 900", got)
	}
	if got := value(true); got != digital {
		t.Errorf("the other one moved: %d", got)
	}
	exec(t, d, `DELETE FROM attribute_values WHERE id = 900`)
	if got := value(false); got == 900 || name(got) != "On paper" || value(false) != got {
		t.Errorf("deleted: %d, %q", got, name(got))
	}
}

func TestAnUndoneMergeOfTheValuesOfOriginGivesScansTheirOwnBack(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	scan := func() (id int64) {
		t.Helper()
		write(t, d, func(tx *sql.Tx) (err error) {
			id, err = OriginValue(ctx, tx, false)
			return err
		})
		return id
	}
	scanned := scan()
	exec(t, d,
		`INSERT INTO attribute_aliases (attribute_id, name, value_id) SELECT attribute_id, 'Scanned', id FROM attribute_values WHERE name = 'Digital-born'`,
		`DELETE FROM attribute_values WHERE name = 'Scanned'`)
	if merged := scan(); merged == scanned {
		t.Fatalf("merged: %d", merged)
	}
	exec(t, d,
		`DELETE FROM attribute_aliases WHERE name = 'Scanned'`,
		fmt.Sprintf(`INSERT INTO attribute_values (id, attribute_id, name) SELECT %d, id, 'Scanned' FROM attributes WHERE key = 'origin'`, scanned))
	if got := scan(); got != scanned {
		t.Errorf("after the undo: %d, want %d", got, scanned)
	}
}
