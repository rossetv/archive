package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
)

// attrStore is newStore with every kind of attribute on: the five, the
// ready-made account, amount, due, about and number, and two of the household's
// own that hold several names, Clubs (a100) and Teams (a101).
func attrStore(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	exec(t, s, "UPDATE attributes SET enabled = 1")
	exec(t, s, `INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES
		(100, 'a100', 'Clubs', 'several', 100, 0), (101, 'a101', 'Teams', 'several', 101, 0)`)
	return s
}

func do(t *testing.T, s *Store, doc int64, r api.PatchRequest) {
	t.Helper()
	if _, err := s.Edit(context.Background(), boss, doc, r); err != nil {
		t.Fatalf("edit %+v: %v", r, err)
	}
}

func set(key string, c api.AttributeChange) api.PatchRequest {
	return api.PatchRequest{Attributes: map[string]api.AttributeChange{key: c}}
}

func names(n ...string) []api.SetRef {
	out := []api.SetRef{}
	for _, v := range n {
		out = append(out, api.SetRef{Name: v})
	}
	return out
}

func inEditor(t *testing.T, s *Store, f func(e *editor) error) {
	t.Helper()
	tx, err := s.db.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := f(s.newEditor(context.Background(), tx, boss, "")); err != nil {
		t.Fatal(err)
	}
}

// value is what a document holds for an attribute, as history would record it,
// and whether a person set it.
func value(t *testing.T, s *Store, doc int64, key string) (v string, byHand bool) {
	t.Helper()
	inEditor(t, s, func(e *editor) error {
		field := attributes.HistoryField(key)
		held, err := e.held(doc, field)
		if err != nil {
			return err
		}
		if text, ok := held.(string); ok {
			v = text
		}
		byHand, err = e.marked(doc, field)
		return err
	})
	return v, byHand
}

func holds(t *testing.T, s *Store, doc int64, key, want string) {
	t.Helper()
	got, _ := value(t, s, doc, key)
	if want == "" && (got == "" || got == "[]") {
		return
	}
	if want == "" || !strings.Contains(got, want) {
		t.Errorf("%s of document %d = %q, want %q", key, doc, got, want)
	}
}

func entry(t *testing.T, s *Store, doc int64, key string) int64 {
	t.Helper()
	return one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = ? AND field = ?", doc, attributes.HistoryField(key))
}

func undo(t *testing.T, s *Store, hid int64) {
	t.Helper()
	if _, err := s.Undo(context.Background(), boss, hid); err != nil {
		t.Fatalf("undo %d: %v", hid, err)
	}
}

func refused(t *testing.T, err error, words string) {
	t.Helper()
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), words) {
		t.Errorf("error = %v, want one saying %q", err, words)
	}
}

func TestEveryKindOfAttributeIsSetClearedAndUndone(t *testing.T) {
	ref := func(n string) api.AttributeChange { return api.AttributeChange{Ref: &api.SetRef{Name: n}} }
	str := func(v string) *string { return &v }
	for key, c := range map[string]struct {
		first, second       api.AttributeChange
		wantFirst, wantNext string
	}{
		"about": {ref("Car"), ref("Boiler"), "Car", "Boiler"},
		"a100": {api.AttributeChange{Add: names("Chess club")}, api.AttributeChange{Refs: names("Choir")},
			"Chess club", "Choir"},
		"account": {api.AttributeChange{ID: str("1234 5678")}, api.AttributeChange{ID: str("AE-20417")}, "1234 5678", "AE-20417"},
		"number":  {api.AttributeChange{Text: str("INV-1")}, api.AttributeChange{Text: str("INV-2")}, "INV-1", "INV-2"},
		"due":     {api.AttributeChange{Date: str("2199-12-31")}, api.AttributeChange{Date: str("1900-01-01")}, "2199-12-31", "1900-01-01"},
		"amount": {api.AttributeChange{Amount: &api.AmountValue{Figure: "£132.08"}},
			api.AttributeChange{Amount: &api.AmountValue{Figure: "20", Currency: "CHF"}},
			`{"amount":132080,"currency":"GBP"}`, `{"amount":20000,"currency":"CHF"}`},
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			do(t, s, 1, set(key, c.first))
			holds(t, s, 1, key, c.wantFirst)
			first := entry(t, s, 1, key)
			do(t, s, 1, set(key, c.second))
			holds(t, s, 1, key, c.wantNext)
			second := entry(t, s, 1, key)
			_, err := s.Undo(context.Background(), boss, first)
			refused(t, err, "later change")
			do(t, s, 1, set(key, api.AttributeChange{Clear: true}))
			holds(t, s, 1, key, "")
			if _, byHand := value(t, s, 1, key); !byHand {
				t.Error("emptied by a person, but not marked")
			}
			undo(t, s, entry(t, s, 1, key))
			holds(t, s, 1, key, c.wantNext)
			undo(t, s, second)
			holds(t, s, 1, key, c.wantFirst)
			undo(t, s, first)
			holds(t, s, 1, key, "")
			if _, byHand := value(t, s, 1, key); byHand {
				t.Error("still marked after undoing the first value")
			}
		})
	}
}

func TestAChangeToOneAttributeLeavesTheOthersAlone(t *testing.T) {
	s := attrStore(t)
	do(t, s, 1, api.PatchRequest{Attributes: map[string]api.AttributeChange{
		"a100": {Add: names("Chess club")}, "a101": {Add: names("Under-12s")}, "about": {Ref: &api.SetRef{Name: "Car"}},
	}})
	do(t, s, 1, set("a100", api.AttributeChange{Clear: true}))
	holds(t, s, 1, "a100", "")
	holds(t, s, 1, "a101", "Under-12s")
	holds(t, s, 1, "about", "Car")
	holds(t, s, 1, "tag", "house")

	day := "2026-03-01"
	do(t, s, 1, typedID("1234 5678"))
	do(t, s, 1, set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: "£20"}}))
	do(t, s, 1, set("due", api.AttributeChange{Date: &day}))
	do(t, s, 1, set("about", api.AttributeChange{Clear: true}))
	holds(t, s, 1, "account", "1234 5678")
	do(t, s, 1, set("due", api.AttributeChange{Clear: true}))
	holds(t, s, 1, "amount", "20000")
}

func TestUndoingSeveralNamesKeepsOneAddedSinceWithoutAnEntry(t *testing.T) {
	s := attrStore(t)
	do(t, s, 1, set("a100", api.AttributeChange{Add: names("Chess club")}))
	exec(t, s, "INSERT INTO attribute_values (id, attribute_id, name) VALUES (900, 100, 'Choir')")
	exec(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (1, 100, 900, 0)")
	undo(t, s, entry(t, s, 1, "a100"))
	holds(t, s, 1, "a100", "Choir")
	if got, _ := value(t, s, 1, "a100"); strings.Contains(got, "Chess") {
		t.Errorf("the undone name stayed: %s", got)
	}
}

func idsOf(t *testing.T, s *Store) int {
	t.Helper()
	return one[int](t, s, "SELECT COUNT(*) FROM attribute_ids")
}

func TestOnlyAnAccountThatNothingCarriesCanTakeAnotherID(t *testing.T) {
	both := set("account", api.AttributeChange{IDs: []string{"1111 2222", "AE-20417"}})
	for name, tc := range map[string]struct {
		filed bool     // each account is on a document again, 1 and 3
		keep  []string // and then this
		apart bool
	}{
		"two tried and undone": {},
		"both on hidden documents": {filed: true, apart: true,
			keep: []string{"UPDATE documents SET collection_id = 2 WHERE id IN (1, 3)"}},
		"both on trashed documents": {filed: true, apart: true,
			keep: []string{"UPDATE documents SET trashed_at = 1 WHERE id IN (1, 3)"}},
		"both named by a person": {apart: true, keep: []string{"UPDATE attribute_values SET own_name = 'Flat ' || id"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			for _, id := range []string{"1111 2222", "AE-20417"} {
				do(t, s, 9, typedID(id))
				undo(t, s, entry(t, s, 9, "account"))
			}
			if tc.filed {
				file(t, s, 1, typedID("1111 2222"))
				file(t, s, 3, typedID("AE-20417"))
			}
			for _, q := range tc.keep {
				exec(t, s, q)
			}
			run(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, '1111 2222 or AE-20417', 'ai')")
			inReview(t, s, 9, `[{"field":"account","why":"two","accounts":[{"ids":["1111 2222"]},{"ids":["AE-20417"]}]}]`)
			review, err := s.Review(context.Background(), filer, 9)
			if err != nil {
				t.Fatal(err)
			}
			if got := review.Doubts[0].Apart; got != tc.apart {
				t.Errorf("apart = %v, want %v", got, tc.apart)
			}
			_, err = s.Edit(context.Background(), filer, 9, both)
			if tc.apart {
				refused(t, err, "different accounts")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if n := one[int](t, s, "SELECT COUNT(DISTINCT value_id) FROM attribute_ids"); n != 1 {
				t.Errorf("the two IDs are on %d accounts", n)
			}
			if n := one[int](t, s, "SELECT COUNT(*) FROM attribute_values WHERE attribute_id = ?", attributeID(t, s, "account")); n != 1 {
				t.Errorf("%d accounts are left, want the one", n)
			}
		})
	}
}

func TestUndoingASecondIDTakesItOffAndRedoingPutsItBack(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	first := "1234 5678"
	do(t, s, 1, set("account", api.AttributeChange{ID: &first}))
	do(t, s, 1, set("account", api.AttributeChange{IDs: []string{"12345678", "AE-20417"}}))
	if n := idsOf(t, s); n != 2 {
		t.Fatalf("%d IDs after putting both on one account", n)
	}
	claude := boss
	claude.ViaClaude = true
	_, batch, err := s.UndoAsOne(ctx, claude, entry(t, s, 1, "account"))
	if err != nil {
		t.Fatal(err)
	}
	if n := idsOf(t, s); n != 1 {
		t.Errorf("%d IDs after the undo", n)
	}
	holds(t, s, 1, "account", first)
	if _, err := s.UndoBatch(ctx, claude, batch); err != nil {
		t.Fatal(err)
	}
	if n := idsOf(t, s); n != 2 {
		t.Errorf("%d IDs after undoing the undo", n)
	}
}

func TestAnAnswerThatSawNoAccountDoesNotReplaceOneSetSince(t *testing.T) {
	s := attrStore(t)
	do(t, s, 1, typedID("1234 5678"))
	late := typedID("AE-20417")
	late.Seen = &api.Seen{Attributes: map[string]string{"account": ""}}
	if _, err := s.Edit(context.Background(), boss, 1, late); !errors.Is(err, ErrChanged) {
		t.Errorf("error = %v, want ErrChanged", err)
	}
	holds(t, s, 1, "account", "1234 5678")
}

func TestIDsOfTwoAccountsAreNotPutTogether(t *testing.T) {
	s := attrStore(t)
	a, b := "1234 5678", "AE-20417"
	do(t, s, 1, set("account", api.AttributeChange{ID: &a}))
	do(t, s, 2, set("account", api.AttributeChange{ID: &b}))
	_, err := s.Edit(context.Background(), boss, 3, set("account", api.AttributeChange{IDs: []string{a, b}}))
	refused(t, err, "different accounts")
	holds(t, s, 3, "account", "")
}

func TestAWriteThatNamesAnAttributeThatIsOffOrDeletedIsRefusedWhole(t *testing.T) {
	ctx := context.Background()
	clear := &api.SetRef{}
	empty, was := "", "x"
	tag := int64(20)
	acct := "1234 5678"
	for key, c := range map[string]struct {
		give   api.PatchRequest
		writes []api.PatchRequest
		seen   api.Seen
		bulk   api.BulkRequest
	}{
		"sender": {api.PatchRequest{Sender: &api.SetRef{Name: "Globex Water"}},
			[]api.PatchRequest{{Sender: clear}, {Sender: &api.SetRef{Name: "Umbrella Bank"}}},
			api.Seen{Sender: &was}, api.BulkRequest{Op: "set_sender"}},
		"type": {api.PatchRequest{Type: &api.SetRef{Name: "Bill"}},
			[]api.PatchRequest{{Type: clear}}, api.Seen{Type: &was}, api.BulkRequest{Op: "set_value", Attribute: "type"}},
		"person": {api.PatchRequest{AddPeople: names("Alex")},
			[]api.PatchRequest{{People: &[]api.SetRef{}}, {AddPeople: names("Sam")}},
			api.Seen{People: &[]string{}}, api.BulkRequest{Op: "add_people", Value: &api.SetRef{Name: "Sam"}}},
		"tag": {api.PatchRequest{AddTags: names("Home")},
			[]api.PatchRequest{{RemoveTags: []int64{tag}}},
			api.Seen{Attributes: map[string]string{"tag": "x"}}, api.BulkRequest{Op: "remove_tag", Value: &api.SetRef{ID: tag}}},
		"note": {api.PatchRequest{Note: &was}, []api.PatchRequest{{Note: &empty}},
			api.Seen{Attributes: map[string]string{"note": "x"}}, api.BulkRequest{}},
		"account": {set("account", api.AttributeChange{ID: &acct}),
			[]api.PatchRequest{set("account", api.AttributeChange{Clear: true})},
			api.Seen{Attributes: map[string]string{"account": acct}}, api.BulkRequest{}},
		"a100": {set("a100", api.AttributeChange{Add: names("Chess club")}),
			[]api.PatchRequest{set("a100", api.AttributeChange{Clear: true})},
			api.Seen{Attributes: map[string]string{"a100": "Chess club"}},
			api.BulkRequest{Op: "add_value", Attribute: "a100", Value: &api.SetRef{Name: "Choir"}}},
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			batch := NewBatch()
			c.bulk.IDs = []int64{1, 2}
			give := c.give
			if err := s.db.Write(ctx, func(tx *sql.Tx) error {
				_, err := s.newEditor(ctx, tx, boss, batch).edit(1, give)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			hid := entry(t, s, 1, key)
			before, _ := value(t, s, 1, key)
			for _, gone := range [][2]string{
				{"enabled = 0", "is off. Turn it on in Settings first."},
				{"enabled = 1, deleted_at = 5", "is deleted. Bring it back in Activity first."},
			} {
				off, words := gone[0], gone[1]
				exec(t, s, fmt.Sprintf("UPDATE attributes SET %s WHERE key = '%s'", off, key))
				check := func(what string, err error) {
					t.Helper()
					if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), words) {
						t.Errorf("%s: error = %v, want one saying %q", what, err, words)
					}
					if got, _ := value(t, s, 1, key); got != before {
						t.Errorf("%s: value went from %q to %q", what, before, got)
					}
				}
				for _, r := range c.writes {
					r.Title = &was // the whole save is refused, not only this part
					_, err := s.Edit(ctx, boss, 1, r)
					check("save", err)
					_, _, err = s.EditAsOne(ctx, boss, 1, r)
					check("edit by Claude", err)
				}
				_, err := s.Edit(ctx, boss, 1, api.PatchRequest{Title: &was, Seen: &c.seen})
				check("seen", err)
				if c.bulk.Op != "" {
					_, err = s.Bulk(ctx, boss, c.bulk, 0)
					check("bulk change", err)
				}
				_, err = s.Undo(ctx, boss, hid)
				check("undo", err)
				_, err = s.UndoBatch(ctx, boss, batch)
				check("undo of several", err)
			}
			if got := one[string](t, s, "SELECT title FROM documents WHERE id = 1"); got != "beta" {
				t.Errorf("title = %q after refused saves", got)
			}
		})
	}
}

func TestSearchLeavesOutWhatIsOffAndFindsItAgain(t *testing.T) {
	ctx := context.Background()
	text := func(v string) *string { return &v }
	for key, c := range map[string]struct {
		give api.PatchRequest
		word string
	}{
		"sender":  {api.PatchRequest{Sender: &api.SetRef{Name: "Zyxwater"}}, "zyxwater"},
		"type":    {api.PatchRequest{Type: &api.SetRef{Name: "Zyxbill"}}, "zyxbill"},
		"person":  {api.PatchRequest{AddPeople: names("Zyxalex")}, "zyxalex"},
		"tag":     {api.PatchRequest{AddTags: names("Zyxtag")}, "zyxtag"},
		"note":    {api.PatchRequest{Note: text("zyxnote")}, "zyxnote"},
		"account": {set("account", api.AttributeChange{ID: text("7777 8888")}), "77778888"},
		"a100":    {set("a100", api.AttributeChange{Add: names("Zyxclub")}), "zyxclub"},
		"number":  {set("number", api.AttributeChange{Text: text("zyxnumber")}), "zyxnumber"},
		"amount":  {set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: "4321.09"}}), "4321"},
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			do(t, s, 1, c.give)
			found := func() bool {
				return one[int](t, s, `SELECT EXISTS (SELECT 1 FROM fts WHERE fts MATCH ?1) OR EXISTS (SELECT 1 FROM fts_extra WHERE fts_extra MATCH ?1)`,
					`"`+c.word+`"`) == 1
			}
			for _, step := range []struct {
				enabled int
				want    bool
			}{{1, true}, {0, false}, {1, true}} {
				exec(t, s, fmt.Sprintf("UPDATE attributes SET enabled = %d WHERE key = '%s'", step.enabled, key))
				if err := s.db.Write(ctx, func(tx *sql.Tx) error { return Reindex(ctx, tx, []int64{1}) }); err != nil {
					t.Fatal(err)
				}
				if got := found(); got != step.want {
					t.Errorf("enabled %d: found = %v", step.enabled, got)
				}
			}
		})
	}
}

func TestANameMergedAwayGetsTheKeptValueWhenTyped(t *testing.T) {
	s := attrStore(t)
	do(t, s, 1, set("a100", api.AttributeChange{Add: names("Chess club")}))
	exec(t, s, `INSERT INTO attribute_aliases (attribute_id, name, value_id)
		SELECT 100, 'Chess society', id FROM attribute_values WHERE name = 'Chess club'`)
	exec(t, s, "INSERT INTO attribute_aliases (attribute_id, name, value_id) SELECT id, 'Acme Power', 10 FROM attributes WHERE key = 'sender'")
	do(t, s, 2, api.PatchRequest{Sender: &api.SetRef{Name: "acme power"},
		Attributes: map[string]api.AttributeChange{"a100": {Add: names("Chess Society")}}})
	holds(t, s, 2, "sender", `"Acme Energy"`)
	holds(t, s, 2, "a100", `"Chess club"`)
}

func TestAnAmountWithoutACurrencyKeepsTheDocumentsElseTheMostUsed(t *testing.T) {
	s := attrStore(t)
	give := func(doc int64, figure string) {
		t.Helper()
		do(t, s, doc, set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: figure}}))
	}
	give(1, "5")
	holds(t, s, 1, "amount", `{"amount":5000,"currency":""}`)
	give(1, "€5")
	give(2, "£1")
	give(3, "£1")
	give(1, "6")
	holds(t, s, 1, "amount", `{"amount":6000,"currency":"EUR"}`)
	give(4, "7")
	holds(t, s, 4, "amount", `{"amount":7000,"currency":"GBP"}`)
}

func TestADateOrAmountThatCannotBeReadIsRefused(t *testing.T) {
	s := attrStore(t)
	for _, day := range []string{"1899-12-31", "2200-01-01", "31/01/2027"} {
		_, err := s.Edit(context.Background(), boss, 1, set("due", api.AttributeChange{Date: &day}))
		refused(t, err, "bad date")
	}
	_, err := s.Edit(context.Background(), boss, 1, set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: "about ten"}}))
	refused(t, err, "amount")
	_, err = s.Edit(context.Background(), boss, 1, set("amount", api.AttributeChange{Text: str("ten")}))
	refused(t, err, "bad change")
}

func TestAChangeFromBeforeAnAttributeWasPutBackCannotBeUndone(t *testing.T) {
	s := attrStore(t)
	do(t, s, 1, set("about", api.AttributeChange{Ref: &api.SetRef{Name: "Car"}}))
	exec(t, s, "UPDATE attributes SET made_at = 9999999999 WHERE key = 'about'")
	_, err := s.Undo(context.Background(), boss, entry(t, s, 1, "about"))
	refused(t, err, "put back")
}

func TestSayingThereIsNoneMarksTheDocument(t *testing.T) {
	s := attrStore(t)
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Two numbers', doubt = 1 WHERE id = 1")
	do(t, s, 1, api.PatchRequest{Confirm: true, Attributes: map[string]api.AttributeChange{"account": {Clear: true}}})
	if _, byHand := value(t, s, 1, "account"); !byHand {
		t.Error("not marked as set by a person, so a later filing would fill it")
	}
}

func TestAnAcceptanceIsKeptOnceAnAddedAttributeWasCorrected(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'The account is a guess' WHERE id = 1")
	exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 1")
	if _, err := s.Confirm(ctx, boss, 1); err != nil {
		t.Fatal(err)
	}
	accepted := one[int64](t, s, "SELECT MAX(id) FROM history WHERE field = 'confirmed'")
	acct := "1234 5678"
	do(t, s, 1, set("account", api.AttributeChange{ID: &acct}))
	_, err := s.Undo(ctx, boss, accepted)
	refused(t, err, "later change")
}

func TestSeveralDocumentsTakeOneNameOrSeveralAsTheKindDoes(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	bulk := func(op, key, name string) (api.BulkResponse, error) {
		return s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1, 2}, Op: op, Attribute: key, Value: &api.SetRef{Name: name}}, 0)
	}
	if _, err := bulk("set_value", "about", "Car"); err != nil {
		t.Fatal(err)
	}
	added, err := bulk("add_value", "a100", "Choir")
	if err != nil || added.Count != 2 {
		t.Fatalf("add_value = %+v, %v", added, err)
	}
	holds(t, s, 2, "about", "Car")
	holds(t, s, 2, "a100", "Choir")
	if _, err := bulk("remove_value", "a100", "choir"); err != nil {
		t.Fatal(err)
	}
	holds(t, s, 2, "a100", "")
	for _, c := range [][2]string{{"add_value", "about"}, {"set_value", "a100"}, {"set_value", "account"}, {"set_value", "due"}, {"set_value", "note"}} {
		_, err := bulk(c[0], c[1], "x")
		refused(t, err, "cannot be used")
	}
}

func TestAFieldOfItsOwnIsNotChangedAsAnAddedAttribute(t *testing.T) {
	s := attrStore(t)
	_, err := s.Edit(context.Background(), boss, 1, set("tag", api.AttributeChange{Clear: true}))
	refused(t, err, "field of its own")
	_, err = s.Edit(context.Background(), boss, 1, set("a999", api.AttributeChange{Clear: true}))
	refused(t, err, "unknown attribute")
	holds(t, s, 1, "tag", "house")
}

// finds reports whether a search for word, or for the start of one, matches the document.
func finds(t *testing.T, s *Store, doc int64, word string) bool {
	t.Helper()
	return one[int](t, s, `SELECT EXISTS (SELECT 1 FROM fts WHERE fts MATCH ?1 AND rowid = ?2 * 100000)
		OR EXISTS (SELECT 1 FROM fts_extra WHERE fts_extra MATCH ?1 AND rowid = ?2 * 100000)`, `"`+word+`"*`, doc) == 1
}

func TestADocumentIsFoundByTheIDItCarriesAndNoOther(t *testing.T) {
	s := attrStore(t)
	// The account is made on a document alex cannot see, under its first ID.
	file(t, s, 6, set("account", api.AttributeChange{IDs: []string{"9988 7766", "AE-20417"}}))
	do(t, s, 1, typedID("ae20417"))
	for word, want := range map[string]bool{"AE-20417": true, "ae20417": true, "99887766": false, "998": false} {
		if got := finds(t, s, 1, word); got != want {
			t.Errorf("searching %q finds the document: %v", word, got)
		}
	}
}

func TestHistoryKeepsAnIDAsReadOnlyForOneThatWasRead(t *testing.T) {
	s := attrStore(t)
	exec(t, s, "INSERT INTO attribute_values (id, attribute_id, name) SELECT 900, id, '1234 5678' FROM attributes WHERE key = 'account'")
	exec(t, s, "INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) SELECT id, '12345678', 900, '1234 5678' FROM attributes WHERE key = 'account'")
	// As filing leaves it: read on the page, and set by nobody.
	exec(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) SELECT 1, id, 900, 1, '1234 5678' FROM attributes WHERE key = 'account'")
	do(t, s, 1, typedID("AE-20417"))
	got := one[string](t, s, "SELECT old FROM history WHERE document_id = 1 AND field = 'account'")
	if !strings.Contains(got, `"printed":"1234 5678"`) {
		t.Errorf("the read ID is recorded as %s", got)
	}
	got = one[string](t, s, "SELECT new FROM history WHERE document_id = 1 AND field = 'account'")
	if strings.Contains(got, "printed") {
		t.Errorf("the typed ID is recorded as %s", got)
	}
}

func TestUndoingAJoinedIDKeepsItWhileAnotherDocumentCarriesIt(t *testing.T) {
	s := attrStore(t)
	do(t, s, 1, set("account", api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}}))
	do(t, s, 2, typedID("AE-20417"))
	undo(t, s, entry(t, s, 1, "account"))
	do(t, s, 3, typedID("AE-20417"))
	if n := one[int](t, s, "SELECT COUNT(DISTINCT value_id) FROM document_values WHERE document_id IN (2, 3)"); n != 1 {
		t.Errorf("the ID now stands for %d accounts", n)
	}
}

func TestAChangeIsNotUndoneToAnAccountThatIsGone(t *testing.T) {
	s := attrStore(t)
	file(t, s, 6, typedID("9988 7766"))
	gone := accountValue(t, s, "9988 7766")
	run(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (3, ?, ?, 1, '')",
		attributeID(t, s, "account"), gone)
	do(t, s, 3, typedID("1234 5678"))
	run(t, s, "DELETE FROM document_values WHERE value_id = ?", gone)
	run(t, s, "DELETE FROM attribute_ids WHERE value_id = ?", gone)
	run(t, s, "DELETE FROM attribute_values WHERE id = ?", gone)

	_, err := s.Undo(context.Background(), boss, entry(t, s, 3, "account"))
	refused(t, err, "account is gone")
	holds(t, s, 3, "account", "1234 5678")
}
