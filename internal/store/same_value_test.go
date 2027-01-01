package store

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// detailed is paper 1 and the waiting paper 9 with a value for every kind of detail.
func detailed(t *testing.T) *Store {
	t.Helper()
	s := billed(t)
	for _, q := range []string{
		`INSERT INTO types (id, name) VALUES (30, 'Bill')`,
		`INSERT INTO people (id, name) VALUES (40, 'Mia')`,
		`INSERT INTO attributes (id, key, name, kind, position, made_at, enabled) VALUES (50, 'a50', 'Policy', 'text', 50, 0, 1)`,
		`INSERT INTO attribute_values (id, attribute_id, name) SELECT 900, id, 'AE-20417' FROM attributes WHERE key = 'account'`,
		`INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) SELECT id, 'AE20417', 900, 'AE-20417' FROM attributes WHERE key = 'account'`,
		`UPDATE documents SET type_id = 30, sender_id = 10 WHERE id IN (1, 9)`,
		`INSERT INTO document_tags VALUES (9, 20), (9, 21)`,
		`INSERT INTO document_people (person_id, document_id) VALUES (40, 1), (40, 9)`,
		`INSERT INTO document_values (document_id, attribute_id, value_id, one, printed)
			SELECT d.id, a.id, 900, 1, 'AE-20417' FROM attributes a, documents d WHERE a.key = 'account' AND d.id IN (1, 9)`,
		`INSERT INTO document_details (document_id, attribute_id, text) VALUES (1, 50, 'P-7'), (9, 50, 'P-7')`,
	} {
		exec(t, s, q)
	}
	return s
}

// marks tells which details of a paper a person is on record as having set.
func marks(t *testing.T, s *Store, doc int64) string {
	t.Helper()
	return one[string](t, s, `SELECT set_by_person || ' ' || (SELECT COALESCE(group_concat(a.key, ' ' ORDER BY a.key), '')
		FROM document_by_hand h JOIN attributes a ON a.id = h.attribute_id WHERE h.document_id = d.id) FROM documents d WHERE id = ?`, doc)
}

func TestSavingTheValueAGuessHasMarksItForThePersonAndChangesNothingElse(t *testing.T) {
	ctx := context.Background()
	claude := boss
	claude.ViaClaude = true
	account, policy := "AE-20417", "P-7"
	for name, c := range map[string]struct {
		key, marked string
		patch       func(d api.DocumentResponse) api.PatchRequest
		bulk        *api.BulkRequest
	}{
		"title":  {key: "title", marked: "1 ", patch: func(d api.DocumentResponse) api.PatchRequest { return api.PatchRequest{Title: &d.Title} }},
		"date":   {key: "date", marked: "2 ", patch: func(d api.DocumentResponse) api.PatchRequest { return api.PatchRequest{Date: &d.Date} }},
		"sender": {key: "sender", marked: "4 ", patch: func(api.DocumentResponse) api.PatchRequest { return api.PatchRequest{Sender: &api.SetRef{ID: 10}} }, bulk: &api.BulkRequest{Op: "set_sender", Value: &api.SetRef{ID: 10}}},
		"type":   {key: "type", marked: "8 ", patch: func(api.DocumentResponse) api.PatchRequest { return api.PatchRequest{Type: &api.SetRef{ID: 30}} }, bulk: &api.BulkRequest{Op: "set_type", Value: &api.SetRef{ID: 30}}},
		"a tag": {key: "tag", marked: "16 ", patch: func(api.DocumentResponse) api.PatchRequest { return api.PatchRequest{AddTags: []api.SetRef{{ID: 20}}} },
			bulk: &api.BulkRequest{Op: "add_tag", Value: &api.SetRef{ID: 20}}},
		"people": {key: "person", marked: "32 ", patch: func(api.DocumentResponse) api.PatchRequest { return api.PatchRequest{People: &[]api.SetRef{{ID: 40}}} },
			bulk: &api.BulkRequest{Op: "add_people", Value: &api.SetRef{ID: 40}}},
		"account": {key: "account", marked: "0 account", patch: func(api.DocumentResponse) api.PatchRequest {
			return api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &account}}}
		}, bulk: &api.BulkRequest{Op: "set_value", Attribute: "account", Change: &api.AttributeChange{ID: &account}}},
		"a detail of the person's own": {key: "a50", marked: "0 a50", patch: func(api.DocumentResponse) api.PatchRequest {
			return api.PatchRequest{Attributes: map[string]api.AttributeChange{"a50": {Text: &policy}}}
		}, bulk: &api.BulkRequest{Op: "set_value", Attribute: "a50", Change: &api.AttributeChange{Text: &policy}}},
	} {
		for how, p := range map[string]authz.Principal{"one paper": boss, "the connector": claude, "a bulk change": boss} {
			if how == "a bulk change" && c.bulk == nil {
				continue
			}
			t.Run(name+", "+how, func(t *testing.T) {
				s := detailed(t)
				unsure(t, s, 9, Unsure{Guessed: []string{c.key}})
				before := one[string](t, s, "SELECT status || step || reason || doubt || updated_at FROM documents WHERE id = 9")
				save := func(id int64) {
					if how == "a bulk change" {
						r := *c.bulk
						r.IDs = []int64{id}
						if _, err := s.Bulk(ctx, p, r, 0); err != nil {
							t.Fatal(err)
						}
						return
					}
					doc, err := s.Get(ctx, p, id)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.Edit(ctx, p, id, c.patch(doc)); err != nil {
						t.Fatal(err)
					}
				}
				save(9)
				marked, guessed := c.marked, ""
				if how == "the connector" { // it confirms nothing
					marked, guessed = "0 ", c.key
				}
				if got := marks(t, s, 9); got != marked {
					t.Errorf("guessed: marks %q, want %q", got, marked)
				}
				if got := guesses(t, s, 9); got != guessed {
					t.Errorf("guessed %q, want %q", got, guessed)
				}
				if now := one[string](t, s, "SELECT status || step || reason || doubt || updated_at FROM documents WHERE id = 9"); now != before {
					t.Errorf("the paper went from %q to %q", before, now)
				}
				if h := hist(t, s, 9); len(h) != 0 {
					t.Errorf("history %q", h)
				}
				// Nothing on this one is a guess.
				save(1)
				if got := marks(t, s, 1); got != "0 " {
					t.Errorf("sure: marks %q", got)
				}
			})
		}
	}
}

func TestTakingOffWhatAGuessDoesNotHaveAnswersNothing(t *testing.T) {
	s := detailed(t)
	exec(t, s, `INSERT INTO attributes (id, key, name, kind, position, made_at, enabled) VALUES (51, 'a51', 'Clubs', 'several', 51, 0, 1)`)
	exec(t, s, `INSERT INTO attribute_values (id, attribute_id, name) VALUES (901, 51, 'Chess'), (902, 51, 'Golf')`)
	exec(t, s, `INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (1, 51, 901, 0)`)
	unsure(t, s, 1, Unsure{Guessed: []string{"a51", "tag"}})
	exec(t, s, "DELETE FROM document_tags WHERE document_id = 1 AND tag_id = 21")
	if _, err := s.Edit(context.Background(), boss, 1, api.PatchRequest{RemoveTags: []int64{21},
		Attributes: map[string]api.AttributeChange{"a51": {Remove: []int64{902}}}}); err != nil {
		t.Fatal(err)
	}
	if got := guesses(t, s, 1); got != "a51 tag" {
		t.Errorf("guessed %q", got)
	}
}

func TestSavingAGuessAsItIsBesideAnotherChangeKeepsBothMarks(t *testing.T) {
	s := detailed(t)
	unsure(t, s, 1, Unsure{Guessed: []string{"sender"}})
	title := "Gas bill"
	if _, err := s.Edit(context.Background(), boss, 1, api.PatchRequest{Title: &title, Sender: &api.SetRef{ID: 10}}); err != nil {
		t.Fatal(err)
	}
	if got := marks(t, s, 1); got != "5 " {
		t.Errorf("marks %q", got)
	}
}
