package store

import (
	"context"
	"errors"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
)

// secretStore has a200, "Secret thing", that applies only in Sam's collection,
// which alex does not see.
func secretStore(t *testing.T) *Store {
	t.Helper()
	s := attrStore(t)
	exec(t, s, `INSERT INTO attributes (id, key, name, kind, position, everywhere, made_at)
		VALUES (200, 'a200', 'Secret thing', 'several', 200, 0, 0)`)
	exec(t, s, "INSERT INTO attribute_collections (attribute_id, collection_id) VALUES (200, 2)")
	return s
}

func addTo(key string) api.PatchRequest {
	return set(key, api.AttributeChange{Add: names("Chess club")})
}

func entries(t *testing.T, s *Store) int {
	t.Helper()
	return one[int](t, s, "SELECT COUNT(*) FROM history")
}

func TestAnAttributeOfAHiddenCollectionIsAnsweredAsAnUnknownKey(t *testing.T) {
	ctx := context.Background()
	writes := map[string]func(s *Store, key string) error{
		"edit": func(s *Store, key string) error {
			_, err := s.Edit(ctx, alex, 3, addTo(key))
			return err
		},
		"answer": func(s *Store, key string) error {
			_, err := s.Edit(ctx, alex, 9, api.PatchRequest{Confirm: true, Seen: &api.Seen{Attributes: map[string]string{key: "x"}}})
			return err
		},
		"bulk add": func(s *Store, key string) error {
			_, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{3}, Op: "add_value", Attribute: key, Value: &api.SetRef{Name: "Chess club"}}, 0)
			return err
		},
		// The kind is wrong for this op, which is answered by name.
		"bulk set": func(s *Store, key string) error {
			_, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{3}, Op: "set_value", Attribute: key}, 0)
			return err
		},
	}
	for state, enabled := range map[string]string{"on": "1", "off": "0", "deleted": "1, deleted_at = 5"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s := secretStore(t)
			exec(t, s, "UPDATE attributes SET enabled = "+enabled+" WHERE id = 200")
			before := entries(t, s)
			for what, write := range writes {
				unknown, got := write(s, "a999"), write(s, "a200")
				if !errors.Is(got, ErrInvalid) || got.Error() != unknown.Error() {
					t.Errorf("%s: error = %v, want %v", what, got, unknown)
				}
			}
			holds(t, s, 3, "a200", "")
			if n := entries(t, s); n != before {
				t.Errorf("history grew from %d to %d", before, n)
			}
		})
	}
}

func TestAnAttributeWithAValueOnASeenDocumentMayBeSetOnAnother(t *testing.T) {
	s := secretStore(t)
	file(t, s, 1, addTo("a200"))
	if _, err := s.Edit(context.Background(), alex, 3, addTo("a200")); err != nil {
		t.Fatal(err)
	}
	holds(t, s, 3, "a200", "Chess club")

	exec(t, s, "UPDATE attributes SET enabled = 0 WHERE id = 200")
	_, err := s.Edit(context.Background(), alex, 3, addTo("a200"))
	refused(t, err, "is off. Turn it on in Settings first.")
}

func TestSomebodyWhoSeesTheCollectionHearsOfItsAttribute(t *testing.T) {
	ctx := context.Background()
	s := secretStore(t)
	both := alex
	both.Collections = []int64{1, 2}
	if _, err := s.Edit(ctx, both, 3, addTo("a200")); err != nil {
		t.Fatal(err)
	}
	holds(t, s, 3, "a200", "Chess club")

	exec(t, s, "UPDATE attributes SET enabled = 0 WHERE id = 200")
	_, err := s.Edit(ctx, both, 3, addTo("a200"))
	refused(t, err, "is off. Turn it on in Settings first.")
}

// A rule can file somebody's own upload into a collection they do not see.
func TestTheOwnerOfADocumentFiledWhereTheyCannotSeeAnswersForItsAttributes(t *testing.T) {
	ctx := context.Background()
	s := secretStore(t)
	exec(t, s, "UPDATE documents SET owner_id = 1 WHERE id = 6")
	inReview(t, s, 6, `[{"field":"a200","why":"two clubs are named"}]`)
	var secret attributes.Attribute
	for _, a := range loadSet(t, s) {
		if a.Key == "a200" {
			secret = a
		}
	}

	asked, err := s.Review(ctx, alex, 6)
	if err != nil || len(asked.Doubts) != 1 || asked.Doubts[0].Field != "a200" {
		t.Fatalf("review = %+v, %v", asked.Doubts, err)
	}
	if heard, err := Hears(ctx, s.db.R, alex, secret); err != nil || !heard {
		t.Errorf("owner hears = %v, %v", heard, err)
	}
	robin := alex
	robin.UserID = 3
	if heard, err := Hears(ctx, s.db.R, robin, secret); err != nil || heard {
		t.Errorf("somebody else hears = %v, %v", heard, err)
	}
	_, err = s.Edit(ctx, robin, 3, addTo("a200"))
	refused(t, err, "unknown attribute")

	answer := addTo("a200")
	answer.Confirm = true
	if _, err := s.Edit(ctx, alex, 6, answer); err != nil {
		t.Fatal(err)
	}
	holds(t, s, 6, "a200", "Chess club")
}

func TestUndoNamesNoAttributeThatIsOffAndUnheardOf(t *testing.T) {
	ctx := context.Background()
	s := secretStore(t)
	batch := NewBatch()
	// Another person's change: one's own is listed as not found, which names nothing.
	sams := filer
	sams.UserID = 2
	for _, r := range []api.PatchRequest{addTo("a200"), set("a200", api.AttributeChange{Clear: true})} {
		if _, _, err := s.EditAsOne(ctx, sams, 3, r); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, s, "UPDATE history SET batch = '"+batch+"' WHERE id = (SELECT MAX(id) FROM history)")
	hid := entry(t, s, 3, "a200")
	exec(t, s, "UPDATE attributes SET enabled = 0 WHERE id = 200")

	if _, err := s.Undo(ctx, alex, hid); !errors.Is(err, ErrNotFound) {
		t.Errorf("undo: error = %v, want not found", err)
	}
	got, left, err := s.UndoBatchSkips(ctx, alex, batch)
	if err != nil || got.Count != 0 || len(left) != 0 {
		t.Errorf("undo of several: %+v, left %+v, error %v; want nothing done or said", got, left, err)
	}
	holds(t, s, 3, "a200", "")
}
