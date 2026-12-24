package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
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

func TestTakingBackTheAnswerWhoItIsAboutLetsTheAINamePeopleAgain(t *testing.T) {
	ctx := context.Background()
	bit := strconv.Itoa(int(classify.FieldPerson))
	day, title, noDate := "1969-05-06", "Mine", ""
	alex, sam := "Alex Example", "Sam Example"
	for name, c := range map[string]struct {
		has, answer []string
		with        api.PatchRequest // answered together with it
		step, said  string
	}{
		"everyone":            {[]string{alex, sam}, []string{alex, sam}, api.PatchRequest{}, "retry", "Said it is about Alex Example and Sam Example"},
		"the only one":        {[]string{alex}, []string{alex}, api.PatchRequest{}, "retry", "Said it is about Alex Example"},
		"one of two":          {[]string{alex, sam}, []string{alex}, api.PatchRequest{}, "retry", "Removed Sam Example from people"},
		"nobody, as it was":   {nil, nil, api.PatchRequest{}, "retry", "Said it is about nobody"},
		"nobody, of two":      {[]string{alex, sam}, nil, api.PatchRequest{}, "retry", "Removed Alex Example and Sam Example from people"},
		"with a title":        {[]string{alex}, []string{alex}, api.PatchRequest{Title: &title}, "retry", "Said it is about Alex Example"},
		"with a date":         {[]string{alex}, []string{alex}, api.PatchRequest{Date: &day}, "date", "Said it is about Alex Example"},
		"with having no date": {[]string{alex}, []string{alex}, api.PatchRequest{Date: &noDate}, "date", "Said it is about Alex Example"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			exec(t, s, `INSERT INTO people (id, name) VALUES (1, 'Alex Example'), (2, 'Sam Example')`)
			exec(t, s, `UPDATE documents SET doc_date = NULL, set_by_person = 0, status = 'needs_look', step = '`+c.step+`', reason = 'unsure' WHERE id = 1`)
			exec(t, s, `UPDATE documents SET doubt = 1 WHERE id = 1 AND step = 'retry'`)
			for _, n := range c.has {
				exec(t, s, `INSERT INTO document_people SELECT 1, id FROM people WHERE name = '`+n+`'`)
			}
			marks := func() string {
				return one[string](t, s, "SELECT status || '/' || (set_by_person & "+bit+" <> 0) FROM documents WHERE id = 1")
			}
			doc, err := s.Get(ctx, boss, 1)
			if err != nil {
				t.Fatal(err)
			}
			before := map[int64]bool{}
			for _, h := range doc.History {
				before[h.ID] = true
			}
			r := c.with
			r.Confirm, r.People = true, &[]api.SetRef{}
			for _, n := range c.answer {
				*r.People = append(*r.People, api.SetRef{Name: n})
			}
			if doc, err = s.Edit(ctx, boss, 1, r); err != nil {
				t.Fatal(err)
			}
			if got := marks(); got != "ready/1" {
				t.Fatalf("answered: %s", got)
			}
			var said []string
			// As the page's Undo does: every new entry, newest first.
			slices.SortFunc(doc.History, func(a, b api.HistoryEntry) int { return cmp.Compare(b.ID, a.ID) })
			for _, h := range doc.History {
				if before[h.ID] {
					continue
				}
				if h.Field == "person" {
					said = append(said, h.What)
				}
				if _, err := s.Undo(ctx, boss, h.ID); err != nil {
					t.Fatalf("%s: %v", h.What, err)
				}
			}
			if got := marks(); got != "needs_look/0" {
				t.Errorf("taken back: %s", got)
			}
			if want := strings.Join(c.has, ", "); namesOf(t, s, 1) != want {
				t.Errorf("people %q, want %q", namesOf(t, s, 1), want)
			}
			if !slices.Equal(said, []string{c.said}) {
				t.Errorf("history says %q, want %q", said, c.said)
			}
		})
	}
}

func TestAChoiceOfPeopleMadeAfterAnAnswerOutlastsTakingTheAnswerBack(t *testing.T) {
	ctx := context.Background()
	s := withPeople(t)
	exec(t, s, `UPDATE documents SET set_by_person = 0, status = 'needs_look', step = 'retry', reason = 'unsure', doubt = 1 WHERE id = 1`)
	doc, err := s.Edit(ctx, boss, 1, api.PatchRequest{Confirm: true, People: &[]api.SetRef{{ID: 1}, {ID: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(doc.History, func(h api.HistoryEntry) bool { return h.Field == "person" })
	if i < 0 {
		t.Fatal("the answer has no entry of its own")
	}
	answer := doc.History[i].ID
	if _, err := s.Edit(ctx, boss, 1, api.PatchRequest{AddPeople: []api.SetRef{{Name: "Robin"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(ctx, boss, answer); !errors.Is(err, ErrInvalid) {
		t.Errorf("undo of the answer: %v", err)
	}
	if got := one[int](t, s, "SELECT set_by_person & "+strconv.Itoa(int(classify.FieldPerson))+" FROM documents WHERE id = 1"); got == 0 {
		t.Error("the later choice lost its mark")
	}
}
