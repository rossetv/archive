package store_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// together puts documents 3, 4 and 5 on one new account with the IDs A-1 and
// B-2 and returns the entry of each.
func together(t *testing.T) (merging, []int64) {
	t.Helper()
	m := accounts(t)
	if _, err := m.d.W.Exec(`INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at)
		SELECT id + 2, 1, 1, title, sha256, source, 1, 1 FROM documents UNION ALL
		SELECT 5, 1, 1, title, sha256, source, 1, 1 FROM documents WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	out, err := m.docs.Bulk(context.Background(), person, api.BulkRequest{IDs: []int64{3, 4, 5}, Op: "set_value", Attribute: "account",
		Change: &api.AttributeChange{IDs: []string{"A-1", "B-2"}}}, 0)
	if err != nil || out.Count != 3 {
		t.Fatal(out, err)
	}
	return m, []int64{m.last(3), m.last(4), m.last(5)}
}

func (m merging) last(doc int64) (id int64) {
	m.t.Helper()
	if err := m.d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = ?`, doc).Scan(&id); err != nil {
		m.t.Fatal(err)
	}
	return id
}

func (m merging) undo(p authz.Principal, entries ...int64) {
	m.t.Helper()
	for _, hid := range entries {
		if _, _, err := m.docs.UndoAsOne(context.Background(), p, hid); err != nil {
			m.t.Fatalf("undo of %d: %v", hid, err)
		}
	}
}

// has checks the IDs there are beside those of the accounts of documents 1 and 2.
func (m merging) has(when string, want ...string) {
	m.t.Helper()
	var all string
	if err := m.d.R.QueryRow(`SELECT COALESCE(group_concat(shown, ',' ORDER BY norm), '') FROM attribute_ids WHERE shown NOT IN (?, ?)`,
		firstID, secondID).Scan(&all); err != nil {
		m.t.Fatal(err)
	}
	if got := strings.FieldsFunc(all, func(r rune) bool { return r == ',' }); !slices.Equal(got, want) {
		m.t.Errorf("%s: the IDs are %q, want %q", when, got, want)
	}
}

func TestAnIDStaysForADocumentThatHasTheChangeAgain(t *testing.T) {
	m, entries := together(t)
	other := claude
	other.UserID = 2
	if _, err := m.d.W.Exec(`INSERT INTO users (id, email, created_at) VALUES (2, 'sam@example.com', 1)`); err != nil {
		t.Fatal(err)
	}
	m.undo(other, entries[0])
	m.undo(person, m.last(3)) // the undo is undone
	m.undo(person, entries[1:]...)
	m.has("one has the change again", "A-1", "B-2")
}

func TestAnIDStaysForADocumentChangedSinceButStillOnTheAccount(t *testing.T) {
	m, entries := together(t)
	if _, err := m.docs.Edit(context.Background(), person, 4, api.PatchRequest{Attributes: map[string]api.AttributeChange{
		"account": {IDs: []string{"A-1", "C-3"}}}}); err != nil {
		t.Fatal(err)
	}
	later := m.last(4)
	m.undo(person, entries[0], entries[2])
	m.has("one is on the account", "A-1", "B-2", "C-3")
	m.undo(person, later)
	m.has("its later change is undone", "A-1", "B-2")
	m.undo(person, entries[1])
	m.has("all are undone")
}

func TestAnIDTypedInSettingsOutlastsTheUndoOfTheChangeThatAddedIt(t *testing.T) {
	ctx := context.Background()
	for name, removed := range map[string]bool{"typed again": true, "typed while it is there": false} {
		t.Run(name, func(t *testing.T) {
			m, entries := together(t)
			m.undo(person, entries[0])
			account := m.account("B-2")
			if removed {
				if err := m.values.RemoveID(ctx, person, "account", account, "B-2"); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.values.AddID(ctx, person, "account", account, "B-2"); err != nil {
				t.Fatal(err)
			}
			m.undo(person, entries[1:]...)
			m.has("all are undone", "A-1", "B-2")
		})
	}
}

func TestAnAccountStaysWhenItsOneIDWasTypedInSettings(t *testing.T) {
	m, entries := together(t)
	if err := m.values.AddID(context.Background(), person, "account", m.account("A-1"), "A-1"); err != nil {
		t.Fatal(err)
	}
	m.undo(person, entries...)
	m.has("all are undone", "A-1")
}
