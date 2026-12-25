package taxonomy_test

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// listKind is a list field as the tests below drive it.
type listKind struct {
	kind, table, join, column string
	add                       func(name string) api.PatchRequest
	drop                      func(id int64) api.PatchRequest
	// attribute is the id of an added one, 0 for the two of the start.
	attribute int64
	holds     attributes.Kind
}

// addedKinds are attributes of one's own, one of each kind that keeps a list.
var addedKinds = []listKind{
	addedKind(100, "team", attributes.Several),
	addedKind(101, "club", attributes.One),
	addedKind(102, "member", attributes.ID),
}

func addedKind(attribute int64, key string, kind attributes.Kind) listKind {
	id := strconv.FormatInt(attribute, 10)
	one := func(c api.AttributeChange) api.PatchRequest {
		return api.PatchRequest{Attributes: map[string]api.AttributeChange{key: c}}
	}
	return listKind{kind: key, attribute: attribute, holds: kind, column: "value_id",
		table: "(SELECT id, name FROM attribute_values WHERE attribute_id = " + id + ")",
		join:  "(SELECT document_id, value_id, printed FROM document_values WHERE attribute_id = " + id + ")",
		add: func(name string) api.PatchRequest {
			switch kind {
			case attributes.Several:
				return one(api.AttributeChange{Add: []api.SetRef{{Name: name}}})
			case attributes.One:
				return one(api.AttributeChange{Ref: &api.SetRef{Name: name}})
			}
			return one(api.AttributeChange{ID: &name})
		},
		drop: func(value int64) api.PatchRequest {
			if kind == attributes.Several {
				return one(api.AttributeChange{Remove: []int64{value}})
			}
			return one(api.AttributeChange{Clear: true})
		}}
}

// attribute adds one of one's own to the database.
func attribute(t *testing.T, d *db.DB, id int64, key string, kind attributes.Kind) {
	t.Helper()
	if _, err := d.W.Exec(`INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (?, ?, ?, ?, ?, 1)`,
		id, key, key, kind, id); err != nil {
		t.Fatal(err)
	}
}

// value gives an added attribute a value; an account has its name as its ID.
func value(t *testing.T, d *db.DB, k listKind, id int64, name string) {
	t.Helper()
	if _, err := d.W.Exec(`INSERT INTO attribute_values (id, attribute_id, name) VALUES (?, ?, ?)`, id, k.attribute, name); err != nil {
		t.Fatal(err)
	}
	if k.holds != attributes.ID {
		return
	}
	if _, err := d.W.Exec(`INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, ?, ?)`,
		k.attribute, idmatch.Norm(name), id, name); err != nil {
		t.Fatal(err)
	}
}

var listKinds = []listKind{
	{kind: taxonomy.Tag, table: "tags", join: "document_tags", column: "tag_id",
		add:  func(name string) api.PatchRequest { return api.PatchRequest{AddTags: []api.SetRef{{Name: name}}} },
		drop: func(id int64) api.PatchRequest { return api.PatchRequest{RemoveTags: []int64{id}} }},
	{kind: taxonomy.Person, table: "people", join: "document_people", column: "person_id",
		add:  func(name string) api.PatchRequest { return api.PatchRequest{AddPeople: []api.SetRef{{Name: name}}} },
		drop: func(id int64) api.PatchRequest { return api.PatchRequest{RemovePeople: []int64{id}} }},
}

// setupList is setup with the values named, numbered from 1, and none on a document.
func setupList(t *testing.T, k listKind, names ...string) (*taxonomy.Service, *db.DB) {
	t.Helper()
	s, d := setup(t)
	if k.attribute != 0 {
		attribute(t, d, k.attribute, k.kind, k.holds)
		for i, name := range names {
			value(t, d, k, int64(i+1), name)
		}
		return s, d
	}
	run(t, d, "DELETE FROM document_tags; DELETE FROM "+k.table)
	for i, name := range names {
		if _, err := d.W.Exec("INSERT INTO "+k.table+" (id, name) VALUES (?, ?)", i+1, name); err != nil {
			t.Fatal(err)
		}
	}
	return s, d
}

// under makes a value under a number another has had. Numbers are no longer given
// out twice, but an upgraded database may hold one that was.
func under(t *testing.T, d *db.DB, k listKind, id int64, name string) {
	t.Helper()
	if _, err := d.W.Exec("INSERT INTO "+k.table+" (id, name) VALUES (?, ?)", id, name); err != nil {
		t.Fatal(err)
	}
}

func give(t *testing.T, d *db.DB, k listKind, doc int, ids ...int) {
	t.Helper()
	for _, id := range ids {
		query, args := "INSERT INTO "+k.join+" (document_id, "+k.column+") VALUES (?, ?)", []any{doc, id}
		if k.attribute != 0 {
			query = `INSERT INTO document_values (document_id, attribute_id, value_id, one, printed)
				SELECT ?, attribute_id, id, ?, IIF(?, name, '') FROM attribute_values WHERE id = ?`
			args = []any{doc, k.holds != attributes.Several, k.holds == attributes.ID, id}
		}
		if _, err := d.W.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
}

// change edits a document and returns the id of the history entry it made.
func change(t *testing.T, d *db.DB, doc int64, r api.PatchRequest) int64 {
	t.Helper()
	if _, err := store.New(d).Edit(ctx, editor, doc, r); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = ?`, doc).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func revert(t *testing.T, d *db.DB, id int64) {
	t.Helper()
	if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
		t.Fatal(err)
	}
}

func wantNames(t *testing.T, d *db.DB, k listKind, doc int, want string) {
	t.Helper()
	var got string
	if err := d.R.QueryRow("SELECT COALESCE(group_concat(name, ',' ORDER BY name), '') FROM "+k.join+" j JOIN "+k.table+
		" v ON v.id = j."+k.column+" WHERE j.document_id = ?", doc).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("document %d holds %q, want %q", doc, got, want)
	}
}

var removals = map[string]func(s *taxonomy.Service, kind string, id, into int64) error{
	"delete": func(s *taxonomy.Service, kind string, id, _ int64) error { return s.Delete(ctx, admin, kind, id) },
	"merge": func(s *taxonomy.Service, kind string, id, into int64) error {
		return s.Merge(ctx, admin, kind, id, into)
	},
}

func TestANameTypedAgainSurvivesUndoingBothTheRemovalAndTheTyping(t *testing.T) {
	for _, k := range listKinds {
		for how, remove := range removals {
			for _, takenOffBetween := range []bool{false, true} {
				name := k.kind + " " + how
				if takenOffBetween {
					name += ", typed, taken off and typed again"
				}
				t.Run(name, func(t *testing.T) {
					s, d := setupList(t, k, "Bob", "Cat", "Dan")
					give(t, d, k, 1, 1, 2)
					if err := remove(s, k.kind, 2, 3); err != nil {
						t.Fatal(err)
					}
					batch := last(t, s)
					if how == "merge" {
						forget(t, s, k.kind, 3, "Cat")
					}
					typed := []int64{change(t, d, 1, k.add("Cat"))}
					if takenOffBetween {
						var cat int64
						if err := d.R.QueryRow("SELECT id FROM " + k.table + " WHERE name = 'Cat'").Scan(&cat); err != nil {
							t.Fatal(err)
						}
						typed = append(typed, change(t, d, 1, k.drop(cat)))
					}
					undo(t, s, admin, batch)
					for i := len(typed) - 1; i >= 0; i-- {
						revert(t, d, typed[i])
					}
					wantNames(t, d, k, 1, "Bob,Cat")
				})
			}
		}
	}
}

func TestUndoingAnAdditionTakesOffThatNameThoughItsNumberWasReused(t *testing.T) {
	for _, k := range listKinds {
		for how, remove := range removals {
			t.Run(k.kind+" "+how, func(t *testing.T) {
				s, d := setupList(t, k, "Bob", "Cat", "Dan")
				give(t, d, k, 1, 1)
				give(t, d, k, 2, 2)
				added := change(t, d, 1, k.add("Dan"))
				var batches []string
				for _, id := range []int64{1, 3} {
					if err := remove(s, k.kind, id, 2); err != nil {
						t.Fatal(err)
					}
					batches = append(batches, last(t, s))
				}
				under(t, d, k, 3, "Bob") // the number Dan had
				change(t, d, 4, k.add("Bob"))
				undo(t, s, admin, batches[1])
				undo(t, s, admin, batches[0])
				revert(t, d, added)
				wantNames(t, d, k, 1, "Bob")
			})
		}
	}
}

// The name the merge gave goes with the merge, typed again since or not, and in
// whatever capitals.
func TestUndoingAMergeAfterTheDeletionLeavesNoNameTypedInBetween(t *testing.T) {
	for target, typedAs := range map[string]string{"Cat": "Cat", "École": "école"} {
		for _, k := range listKinds {
			t.Run(k.kind+" "+typedAs, func(t *testing.T) {
				s, d := setupList(t, k, target, "Dan")
				give(t, d, k, 1, 2)
				if err := s.Merge(ctx, admin, k.kind, 2, 1); err != nil {
					t.Fatal(err)
				}
				merged := last(t, s)
				deleted := remove(t, s, k.kind, 1)
				under(t, d, k, 1, typedAs)
				typed := change(t, d, 1, k.add(typedAs))
				dropped := change(t, d, 1, k.drop(numbered(t, d, k, typedAs)))
				undo(t, s, admin, deleted)
				undo(t, s, admin, merged)
				revert(t, d, dropped)
				revert(t, d, typed)
				wantNames(t, d, k, 1, "Dan")
			})
		}
	}
}

// numbered is the number of the value so named.
func numbered(t *testing.T, d *db.DB, k listKind, name string) int64 {
	t.Helper()
	var id int64
	if err := d.R.QueryRow("SELECT id FROM "+k.table+" WHERE name = ?", name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// The document gets back a deleted value under the number that the one typed
// after it had, and that one under another.
func TestUndoingAnAdditionLeavesAnotherNameUnderItsNumber(t *testing.T) {
	for _, k := range listKinds {
		for _, renamed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s renamed %v", k.kind, renamed), func(t *testing.T) {
				s, d := setupList(t, k, "Bob", "Dan")
				give(t, d, k, 1, 2)
				dan := remove(t, s, k.kind, 2)
				under(t, d, k, 2, "Cat")
				added := change(t, d, 1, k.add("Cat"))
				cat := remove(t, s, k.kind, 2)
				undo(t, s, admin, dan)
				undo(t, s, admin, cat)
				wantNames(t, d, k, 1, "Cat,Dan")
				if renamed {
					rename(t, s, k.kind, numbered(t, d, k, "Cat"), "Kit")
				}
				revert(t, d, added)
				wantNames(t, d, k, 1, "Dan")
			})
		}
	}
}

// The added value was merged away while off the document, so nothing there is it.
func TestUndoingAnAdditionLeavesAnotherValueWhenTheAddedOneIsGone(t *testing.T) {
	for _, k := range listKinds {
		t.Run(k.kind, func(t *testing.T) {
			s, d := setupList(t, k, "Bob", "Dan")
			give(t, d, k, 1, 2)
			dan := remove(t, s, k.kind, 2)
			added := change(t, d, 1, k.add("Cat"))
			cat := numbered(t, d, k, "Cat")
			taken := change(t, d, 1, k.drop(cat))
			merge(t, s, k.kind, cat, 1)
			undo(t, s, admin, dan)
			revert(t, d, taken)
			revert(t, d, added)
			var left bool
			if err := d.R.QueryRow("SELECT EXISTS (SELECT 1 FROM "+k.join+" WHERE document_id = 1 AND "+k.column+" = ?)",
				numbered(t, d, k, "Dan")).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if !left {
				t.Error("the document lost Dan")
			}
		})
	}
}

func TestUndoingAnAdditionLeavesAValueGivenItsOldName(t *testing.T) {
	for _, k := range listKinds {
		t.Run(k.kind, func(t *testing.T) {
			s, d := setupList(t, k, "Kit")
			give(t, d, k, 1, 1)
			added := change(t, d, 1, k.add("Cat"))
			rename(t, s, k.kind, numbered(t, d, k, "Cat"), "Zed")
			rename(t, s, k.kind, 1, "Cat")
			revert(t, d, added)
			wantNames(t, d, k, 1, "Cat")
		})
	}
}

func TestUndoingAnAdditionTakesOffAValueSpeltAnotherWaySince(t *testing.T) {
	for _, k := range listKinds {
		t.Run(k.kind, func(t *testing.T) {
			s, d := setupList(t, k, "Pat")
			give(t, d, k, 1, 1)
			added := change(t, d, 1, k.add("O’Brien"))
			rename(t, s, k.kind, numbered(t, d, k, "O’Brien"), "O'Brien")
			revert(t, d, added)
			wantNames(t, d, k, 1, "Pat")
		})
	}
}

// Renames were not always recorded.
func TestUndoingAnAdditionTakesOffAValueWhoseRenameIsNotOnRecord(t *testing.T) {
	for _, k := range listKinds {
		t.Run(k.kind, func(t *testing.T) {
			_, d := setupList(t, k, "Pat")
			give(t, d, k, 1, 1)
			added := change(t, d, 1, k.add("Kim"))
			run(t, d, "UPDATE "+k.table+" SET name = 'Kim Smith' WHERE name = 'Kim'")
			change(t, d, 2, k.add("Kim"))
			revert(t, d, added)
			wantNames(t, d, k, 1, "Pat")
		})
	}
}

func TestANameTypedAgainAndThenRenamedGoesWithTheTyping(t *testing.T) {
	for _, k := range listKinds {
		t.Run(k.kind, func(t *testing.T) {
			s, d := setupList(t, k, "Bob", "Kim")
			give(t, d, k, 1, 1, 2)
			deleted := remove(t, s, k.kind, 2)
			under(t, d, k, 2, "Kim")
			typed := change(t, d, 1, k.add("Kim"))
			rename(t, s, k.kind, numbered(t, d, k, "Kim"), "Zed")
			undo(t, s, admin, deleted)
			wantNames(t, d, k, 1, "Bob,Kim,Zed")
			revert(t, d, typed)
			wantNames(t, d, k, 1, "Bob,Kim")
		})
	}
}

func TestUndoingAChangeTakesOffARenamedValueThoughAnotherHasItsOldName(t *testing.T) {
	for name, c := range map[string]struct {
		before, since func(t *testing.T, s *taxonomy.Service, d *db.DB, k listKind)
	}{
		"renamed": {since: func(t *testing.T, s *taxonomy.Service, _ *db.DB, k listKind) {
			rename(t, s, k.kind, 2, "Kim Smith")
		}},
		"renamed twice": {since: func(t *testing.T, s *taxonomy.Service, _ *db.DB, k listKind) {
			rename(t, s, k.kind, 2, "Kim Smith")
			rename(t, s, k.kind, 2, "Kim Sample")
		}},
		"renamed, merged and the merge undone": {since: func(t *testing.T, s *taxonomy.Service, _ *db.DB, k listKind) {
			rename(t, s, k.kind, 2, "Kim Smith")
			undo(t, s, admin, merge(t, s, k.kind, 2, 1))
		}},
		"an earlier rename undone": {
			before: func(t *testing.T, s *taxonomy.Service, d *db.DB, k listKind) {
				run(t, d, "UPDATE "+k.table+" SET name = 'Kimberley' WHERE id = 2")
				rename(t, s, k.kind, 2, "Kim")
			},
			since: func(t *testing.T, s *taxonomy.Service, _ *db.DB, _ listKind) {
				undo(t, s, admin, last(t, s))
			},
		},
		"renamed, deleted and made again under another number": {since: func(t *testing.T, s *taxonomy.Service, d *db.DB, k listKind) {
			rename(t, s, k.kind, 2, "Kim Smith")
			batch := remove(t, s, k.kind, 2)
			under(t, d, k, 2, "Dan")
			change(t, d, 4, k.add("Dan"))
			undo(t, s, admin, batch)
		}},
	} {
		for _, k := range listKinds {
			t.Run(k.kind+" "+name, func(t *testing.T) {
				s, d := setupList(t, k, "Pat", "Kim")
				give(t, d, k, 1, 1)
				if c.before != nil {
					c.before(t, s, d, k)
				}
				swap, drop := k.add("Kim"), k.drop(1)
				swap.RemoveTags, swap.RemovePeople = drop.RemoveTags, drop.RemovePeople
				changed := change(t, d, 1, swap)
				c.since(t, s, d, k)
				change(t, d, 2, k.add("Kim"))
				revert(t, d, changed)
				wantNames(t, d, k, 1, "Pat")
			})
		}
	}
}

// The undo holds the only write transaction, and many later entries give the same
// value. Its queries cannot be counted from here, so this is a generous time
// limit: asking once per entry takes many times longer.
func TestUndoingADeletionAsksOncePerValueWhetherItWasRenamed(t *testing.T) {
	const docs, entries, changes = 200, 10, 50000
	k := listKinds[1]
	s, d := setupList(t, k, "Cat", "Kit", "Dan")
	run(t, d, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 10 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at)
		SELECT i, 1, 1, 'd', printf('%%064d', i), 'upload', 1, 1 FROM n`, docs+9))
	run(t, d, `INSERT INTO document_people SELECT id, 1 FROM documents WHERE id >= 10`)
	deleted := remove(t, s, k.kind, 1)
	// Each later entry gives Cat again as number 2, which is called Kit since.
	run(t, d, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO history (document_id, at, user_id, field, old, new)
		SELECT d.id, 2000, 1, 'person', '[]', '[{"id":2,"name":"Cat"}]' FROM n, documents d WHERE d.id >= 10`, entries))
	run(t, d, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO value_changes (batch, at, user_id, via_claude, kind, action, old_id, old_name, new_id, new_name, documents)
		SELECT 'c' || i, 2000, 1, 0, 'person', 'rename', 100 + i, 'a' || i, 100 + i, 'b' || i, 0 FROM n`, changes))
	run(t, d, `INSERT INTO value_changes (batch, at, user_id, via_claude, kind, action, old_id, old_name, new_id, new_name, documents)
		VALUES ('last', 2000, 1, 0, 'person', 'rename', 2, 'Cat', 2, 'Kit', 0)`)
	start := time.Now()
	undo(t, s, admin, deleted)
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("undoing the deletion took %s", took)
	}
}
