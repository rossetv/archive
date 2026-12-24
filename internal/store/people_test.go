package store

import (
	"context"
	"errors"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// namesOf is the people a document names, in order.
func namesOf(t *testing.T, s *Store, doc int64) string {
	t.Helper()
	return one[string](t, s, `SELECT coalesce(group_concat(name, ', ' ORDER BY name), '') FROM people JOIN document_people ON person_id = id WHERE document_id = ?`, doc)
}

// withPeople is a store whose document 1 names Alex and Sam and document 2 Sam.
func withPeople(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	exec(t, s, `INSERT INTO people (id, name) VALUES (1, 'Alex'), (2, 'Sam'), (3, 'Robin')`)
	exec(t, s, `INSERT INTO document_people VALUES (1, 1), (1, 2), (2, 2)`)
	return s
}

func TestReplacingOrClearingSeveralPeopleIsRecordedAndUndoneAsAWhole(t *testing.T) {
	ctx := context.Background()
	for says, c := range map[string]struct {
		to    api.SetRef
		after string
	}{
		"Added Robin to people, removed Alex and Sam from people": {api.SetRef{Name: "Robin"}, "Robin"},
		"Removed Sam from people":                                 {api.SetRef{ID: 1}, "Alex"},
		"Removed Alex and Sam from people":                        {api.SetRef{}, ""},
	} {
		t.Run(says, func(t *testing.T) {
			s := withPeople(t)
			doc, err := s.Edit(ctx, boss, 1, api.PatchRequest{Person: &c.to})
			if err != nil {
				t.Fatal(err)
			}
			if got := namesOf(t, s, 1); got != c.after || doc.History[0].What != says {
				t.Fatalf("names %q, says %q", got, doc.History[0].What)
			}
			if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
				t.Fatal(err)
			}
			if got := namesOf(t, s, 1); got != "Alex, Sam" {
				t.Errorf("after the undo it names %q", got)
			}
		})
	}
}

func TestABulkChangeOfPeopleIsUndoneOnEachDocument(t *testing.T) {
	ctx := context.Background()
	s := withPeople(t)
	out, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "set_person", Value: &api.SetRef{ID: 2}}, 0)
	if err != nil || out.Count != 2 || namesOf(t, s, 1)+"/"+namesOf(t, s, 3) != "Sam/Sam" {
		t.Fatalf("%+v %v", out, err)
	}
	if _, err := s.UndoBatch(ctx, boss, out.Batch); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(t, s, 1) + "/" + namesOf(t, s, 2) + "/" + namesOf(t, s, 3); got != "Alex, Sam/Sam/" {
		t.Errorf("after the undo: %s", got)
	}
}

func TestAnAnswerIsRefusedWhenSomeoneWasAddedSinceItWasShown(t *testing.T) {
	s := withPeople(t)
	exec(t, s, `DELETE FROM document_people WHERE document_id = 1 AND person_id = 2`)
	answer := api.PatchRequest{Person: &api.SetRef{Name: "Robin"}, Seen: &api.Seen{Person: str("Alex")}}
	exec(t, s, `INSERT INTO document_people VALUES (1, 2)`)
	if _, err := s.Edit(context.Background(), boss, 1, answer); !errors.Is(err, ErrChanged) {
		t.Errorf("err = %v, want ErrChanged", err)
	}
	if got := namesOf(t, s, 1); got != "Alex, Sam" {
		t.Errorf("it names %q", got)
	}
	exec(t, s, `DELETE FROM document_people WHERE document_id = 1 AND person_id = 2`)
	if _, err := s.Edit(context.Background(), boss, 1, answer); err != nil {
		t.Errorf("with nothing changed: %v", err)
	}
}

func TestUndoingWhatSettledAMissingListFieldAsksAgainOnlyIfItIsEmpty(t *testing.T) {
	for old, want := range map[string]string{
		`[]`:                       "needs_look/person",
		`[{"id":1,"name":"Alex"}]`: "ready/",
	} {
		s := withPeople(t)
		exec(t, s, `DELETE FROM document_people WHERE document_id = 1 AND person_id = 1`)
		exec(t, s, `INSERT INTO history (id, document_id, at, user_id, field, old, new) VALUES
			(100, 1, 50, 1, 'person', '`+old+`', '[{"id":2,"name":"Sam"}]'), (101, 1, 50, NULL, 'settled', NULL, 100)`)
		if _, err := s.Undo(context.Background(), boss, 100); err != nil {
			t.Fatal(err)
		}
		if got := one[string](t, s, "SELECT status || '/' || step FROM documents WHERE id = 1"); got != want {
			t.Errorf("back to %s: %s, want %s", old, got, want)
		}
	}
}
