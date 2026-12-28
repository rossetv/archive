package store

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// Alex sees collection 1 and his own documents; Sam's collection is 2.
func boardStore(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	run(t, s, "DELETE FROM documents")
	run(t, s, "UPDATE attributes SET enabled = 1")
	return s
}

type boardDoc struct {
	id, coll, owner, at int64
	source, status      string
}

// arrive adds a document that came by email and is ready, unless d says otherwise.
func arrive(t *testing.T, s *Store, d boardDoc) {
	t.Helper()
	if d.source == "" {
		d.source = "email"
	}
	if d.status == "" {
		d.status = "ready"
	}
	run(t, s, `INSERT INTO documents (id, collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
		VALUES (?, ?, ?, 'doc ' || ?, ?, 'f.pdf', 'application/pdf', ?, ?, ?, ?)`,
		d.id, d.coll, d.owner, d.id, d.status, strings.Repeat("a", 64), d.source, d.at, d.at)
}

func letter(t *testing.T, s *Store, p authz.Principal) (id int64, reading bool) {
	t.Helper()
	got, err := s.LastLetter(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Letter != nil {
		id = got.Letter.ID
	}
	return id, got.Reading
}

func TestTheLetterPassesOverWhatTheCallerMayNotSee(t *testing.T) {
	s := boardStore(t)
	arrive(t, s, boardDoc{id: 1, coll: 1, owner: 1, at: 10})
	arrive(t, s, boardDoc{id: 2, coll: 2, owner: 2, at: 20})
	arrive(t, s, boardDoc{id: 3, coll: 1, owner: 1, at: 30})
	run(t, s, "UPDATE documents SET trashed_at = 100 WHERE id = 3")
	arrive(t, s, boardDoc{id: 4, coll: 1, owner: 2, at: 40})
	run(t, s, "UPDATE documents SET awaiting_rules = 1 WHERE id = 4")
	arrive(t, s, boardDoc{id: 5, coll: 1, owner: 1, at: 50, source: "upload"})

	if id, reading := letter(t, s, alex); id != 1 || reading {
		t.Errorf("letter %d reading %v, want 1 and not reading", id, reading)
	}
	everyone := filer
	if id, _ := letter(t, s, everyone); id != 4 {
		t.Errorf("letter for everyone %d, want 4", id)
	}
}

func TestReadingTellsOnlyOfNewerLettersTheCallerMaySee(t *testing.T) {
	for _, c := range []struct {
		name string
		doc  boardDoc
		want bool
	}{
		{"a newer one", boardDoc{id: 2, coll: 1, owner: 1, at: 20, status: "processing"}, true},
		{"one in a hidden collection", boardDoc{id: 2, coll: 2, owner: 2, at: 20, status: "processing"}, false},
		{"an older one", boardDoc{id: 2, coll: 1, owner: 1, at: 5, status: "processing"}, false},
		{"an upload", boardDoc{id: 2, coll: 1, owner: 1, at: 20, status: "processing", source: "upload"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := boardStore(t)
			arrive(t, s, boardDoc{id: 1, coll: 1, owner: 1, at: 10})
			arrive(t, s, c.doc)
			if id, reading := letter(t, s, alex); id != 1 || reading != c.want {
				t.Errorf("letter %d reading %v, want 1 and %v", id, reading, c.want)
			}
		})
	}
}

func TestTheFirstLetterStillBeingReadIsNotShown(t *testing.T) {
	s := boardStore(t)
	if id, reading := letter(t, s, alex); id != 0 || reading {
		t.Errorf("empty store: letter %d reading %v", id, reading)
	}
	arrive(t, s, boardDoc{id: 1, coll: 1, owner: 1, at: 10, status: "processing"})
	if id, reading := letter(t, s, alex); id != 0 || !reading {
		t.Errorf("letter %d reading %v, want none and reading", id, reading)
	}
}

func TestWithoutViewTheLetterAndTheExamplesAreEmpty(t *testing.T) {
	s := boardStore(t)
	arrive(t, s, boardDoc{id: 1, coll: 1, owner: 1, at: 10})
	arrive(t, s, boardDoc{id: 2, coll: 1, owner: 1, at: 20, status: "processing"})
	run(t, s, "UPDATE documents SET note = 'private' WHERE id = 1")
	p := alex
	p.Perms &^= authz.View
	if id, reading := letter(t, s, p); id != 0 || reading {
		t.Errorf("letter %d reading %v without View", id, reading)
	}
	got, err := s.Examples(context.Background(), p)
	if err != nil || len(got.Examples) != 0 {
		t.Errorf("examples without View: %+v (%v)", got.Examples, err)
	}
}

// accountOn files doc under one account, printing id on it.
func accountOn(t *testing.T, s *Store, doc int64, id string) {
	t.Helper()
	a := attributeID(t, s, "account")
	run(t, s, "INSERT OR IGNORE INTO attribute_values (id, attribute_id, name) VALUES (900, ?, '1111')", a)
	run(t, s, "INSERT OR IGNORE INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, 900, ?)", a, id, id)
	run(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (?, ?, 900, 1, ?)", doc, a, id)
}

func detail(t *testing.T, s *Store, doc int64, key, text string, amount any) {
	t.Helper()
	run(t, s, "INSERT INTO document_details (document_id, attribute_id, text, amount, currency) VALUES (?, ?, ?, ?, ?)",
		doc, attributeID(t, s, key), text, amount, "EUR")
}

func keys(lines []api.AttributeValue) []string {
	var out []string
	for _, l := range lines {
		out = append(out, l.Key)
	}
	return out
}

func TestTheLetterCarriesItsValuesInOrderWithTheNoteInAGap(t *testing.T) {
	s := boardStore(t)
	arrive(t, s, boardDoc{id: 1, coll: 1, owner: 1, at: 10})
	run(t, s, "UPDATE documents SET sender_id = 10, note = 'Price goes up' WHERE id = 1")
	detail(t, s, 1, "due", "2026-12-15", nil)
	accountOn(t, s, 1, "1111")
	read := func() *api.Letter {
		t.Helper()
		got, err := s.LastLetter(context.Background(), alex)
		if err != nil {
			t.Fatal(err)
		}
		return got.Letter
	}
	l := read()
	if want := []string{"account", "due", "note"}; !reflect.DeepEqual(keys(l.Lines), want) {
		t.Errorf("lines %v, want %v", keys(l.Lines), want)
	}
	if l.Sender == nil || l.Sender.Name != "Acme Energy" || l.By.Name != "Alex" || l.Collection.Name != "Household" {
		t.Errorf("letter %+v", l)
	}
	detail(t, s, 1, "amount", "", 84200)
	if want := []string{"account", "amount", "due"}; !reflect.DeepEqual(keys(read().Lines), want) {
		t.Errorf("lines %v, want %v", keys(read().Lines), want)
	}
	run(t, s, "UPDATE attributes SET enabled = 0 WHERE key IN ('account', 'amount', 'due', 'note', 'sender')")
	if l = read(); len(l.Lines) != 0 || l.Sender != nil {
		t.Errorf("with its attributes off the letter shows %+v", l)
	}
}

func TestALetterOfTheCallersInAHiddenCollectionDoesNotNameIt(t *testing.T) {
	s := boardStore(t)
	arrive(t, s, boardDoc{id: 1, coll: 2, owner: 1, at: 10})
	got, err := s.LastLetter(context.Background(), alex)
	if err != nil {
		t.Fatal(err)
	}
	if c := got.Letter.Collection; c != (api.Ref{Name: otherCollection}) {
		t.Errorf("collection %+v", c)
	}
}

func TestExamplesComeOnlyFromDocumentsTheCallerMaySee(t *testing.T) {
	s := boardStore(t)
	a := attributeID(t, s, "number")
	// Document 1 is Alex's to see; 2 is Sam's, 3 trashed and 4 not yet read, each newer.
	arrive(t, s, boardDoc{id: 1, coll: 1, owner: 1, at: 10, source: "upload"})
	arrive(t, s, boardDoc{id: 2, coll: 2, owner: 2, at: 20})
	arrive(t, s, boardDoc{id: 3, coll: 1, owner: 1, at: 30})
	arrive(t, s, boardDoc{id: 4, coll: 1, owner: 1, at: 40, status: "processing"})
	run(t, s, "UPDATE documents SET trashed_at = 100 WHERE id = 3")
	run(t, s, "INSERT INTO types (id, name) VALUES (30, 'Bill'), (31, 'Secret type')")
	run(t, s, "INSERT INTO people (id, name) VALUES (40, 'Robin'), (41, 'Secret person')")
	run(t, s, "UPDATE documents SET sender_id = 10, type_id = 30, note = 'seen' WHERE id = 1")
	run(t, s, "UPDATE documents SET sender_id = 11, type_id = 31, note = 'secret' WHERE id <> 1")
	run(t, s, "INSERT INTO document_people (document_id, person_id) VALUES (1, 40), (2, 41), (3, 41), (4, 41)")
	run(t, s, "INSERT INTO document_tags VALUES (1, 20), (2, 21), (3, 21), (4, 21)")
	for doc, text := range map[int64]string{1: "seen", 2: "secret", 3: "secret", 4: "secret"} {
		run(t, s, "INSERT INTO document_details (document_id, attribute_id, text) VALUES (?, ?, ?)", doc, a, text)
	}
	// The account of Alex's document also has an ID that only Sam's prints.
	accountOn(t, s, 1, "1111")
	accountOn(t, s, 2, "2222")

	got, err := s.Examples(context.Background(), alex)
	if err != nil {
		t.Fatal(err)
	}
	ex := got.Examples
	for key, want := range map[string]string{"sender": "Acme Energy", "type": "Bill", "person": "Robin", "tag": "house"} {
		if v := ex[key]; len(v.Refs) != 1 || v.Refs[0].Name != want {
			t.Errorf("%s example %+v, want %s", key, v, want)
		}
	}
	if ex["note"].Text != "seen" || ex["number"].Text != "seen" {
		t.Errorf("note %+v number %+v", ex["note"], ex["number"])
	}
	if acc := ex["account"].Account; acc == nil || acc.ID != "1111" || acc.Of != "Acme Energy" {
		t.Errorf("account example %+v", acc)
	}
	if _, ok := ex["amount"]; ok {
		t.Error("an example for an amount no document has")
	}

	run(t, s, "UPDATE attributes SET enabled = 0 WHERE key IN ('note', 'number')")
	if got, err = s.Examples(context.Background(), alex); err != nil || got.Examples["note"].Key != "" || got.Examples["number"].Key != "" {
		t.Errorf("examples of attributes that are off: %+v (%v)", got.Examples, err)
	}
}
