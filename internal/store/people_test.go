package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/classify"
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
		to    []api.SetRef
		after string
	}{
		"Added Robin to people, removed Alex and Sam from people": {[]api.SetRef{{Name: "Robin"}}, "Robin"},
		"Removed Sam from people":                                 {[]api.SetRef{{ID: 1}}, "Alex"},
		"Removed Alex and Sam from people":                        {[]api.SetRef{}, ""},
		"Added Robin to people":                                   {[]api.SetRef{{ID: 1}, {ID: 2}, {Name: "Robin"}}, "Alex, Robin, Sam"},
	} {
		t.Run(says, func(t *testing.T) {
			s := withPeople(t)
			doc, err := s.Edit(ctx, boss, 1, api.PatchRequest{People: &c.to})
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
	out, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "add_people", Value: &api.SetRef{Name: "Robin"}}, 0)
	if err != nil || out.Count != 3 || namesOf(t, s, 1)+"/"+namesOf(t, s, 3) != "Alex, Robin, Sam/Robin" {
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
	answer := api.PatchRequest{People: &[]api.SetRef{{Name: "Robin"}}, Seen: &api.Seen{People: &[]string{"Sam", "Alex"}}}
	exec(t, s, `INSERT INTO document_people VALUES (1, 3)`)
	if _, err := s.Edit(context.Background(), boss, 1, answer); !errors.Is(err, ErrChanged) {
		t.Errorf("err = %v, want ErrChanged", err)
	}
	if got := namesOf(t, s, 1); got != "Alex, Robin, Sam" {
		t.Errorf("it names %q", got)
	}
	// The order the page saw them in does not matter.
	exec(t, s, `DELETE FROM document_people WHERE document_id = 1 AND person_id = 3`)
	if _, err := s.Edit(context.Background(), boss, 1, answer); err != nil {
		t.Errorf("with nothing changed: %v", err)
	}
}

func TestAddingAndRemovingPeopleLeavesTheOthersAndCannotAlsoSetThemAll(t *testing.T) {
	ctx := context.Background()
	s := withPeople(t)
	doc, err := s.Edit(ctx, boss, 1, api.PatchRequest{AddPeople: []api.SetRef{{Name: "Robin"}}, RemovePeople: []int64{1}})
	if err != nil || namesOf(t, s, 1) != "Robin, Sam" || len(doc.People) != 2 {
		t.Fatalf("%q %+v %v", namesOf(t, s, 1), doc.People, err)
	}
	all := []api.SetRef{{ID: 1}}
	for says, r := range map[string]api.PatchRequest{
		"with add":    {People: &all, AddPeople: all},
		"with remove": {People: &all, RemovePeople: []int64{2}},
	} {
		if _, err := s.Edit(ctx, boss, 1, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", says, err)
		}
	}
	out, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "remove_people", Value: &api.SetRef{Name: "sam"}}, 0)
	if err != nil || out.Count != 2 || namesOf(t, s, 1) != "Robin" {
		t.Errorf("%+v %v %q", out, err, namesOf(t, s, 1))
	}
	out, err = s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "add_people", Value: &api.SetRef{Name: "Alex"}}, 0)
	if err != nil || out.Count != 3 || namesOf(t, s, 1) != "Alex, Robin" {
		t.Errorf("%+v %v %q", out, err, namesOf(t, s, 1))
	}
}

// The doubt is as it was stored when a document named one person.
func TestAStoredDoubtAboutOnePersonIsAskedAboutEveryoneNamedAndAnswered(t *testing.T) {
	ctx := context.Background()
	s := withPeople(t)
	exec(t, s, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'unsure', doubts =
		'[{"field":"person","why":"two names","printed":"A. Example","others":[{"value":"sam","printed":"S. Example"},{"value":"Robin"}]}]' WHERE id = 1`)
	exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 1")
	r, err := s.Review(ctx, boss, 1)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(r.Doubts)
	if want := `[{"field":"person","why":"two names","guess":null,"people":[{"value":"Alex"},{"value":"Sam"}],"others":[{"value":"Robin"}]}]`; string(got) != want {
		t.Fatalf("doubts = %s", got)
	}
	// Answering with everyone already there is still a person saying who it is about.
	if _, err := s.Edit(ctx, boss, 1, api.PatchRequest{People: &[]api.SetRef{{Name: "Alex"}, {Name: "Sam"}}, Confirm: true, Seen: &api.Seen{People: &[]string{"Alex", "Sam"}}}); err != nil {
		t.Fatal(err)
	}
	if got := one[string](t, s, "SELECT status || '/' || (set_by_person & "+strconv.Itoa(int(classify.FieldPerson))+" <> 0) FROM documents WHERE id = 1"); got != "ready/1" {
		t.Errorf("after the answer: %s", got)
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
