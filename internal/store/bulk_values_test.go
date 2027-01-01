package store

import (
	"context"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

func bulkSet(t *testing.T, s *Store, p authz.Principal, key string, c api.AttributeChange, ids ...int64) api.BulkResponse {
	t.Helper()
	out, err := s.Bulk(context.Background(), p, api.BulkRequest{IDs: ids, Op: "set_value", Attribute: key, Change: &c}, 0)
	if err != nil {
		t.Fatalf("set %s: %v", key, err)
	}
	return out
}

func unbulk(t *testing.T, s *Store, out api.BulkResponse) {
	t.Helper()
	if _, err := s.UndoBatch(context.Background(), boss, out.Batch); err != nil {
		t.Fatal(err)
	}
}

func text(v string) *string { return &v }

func money12(figure string) api.AttributeChange {
	return api.AttributeChange{Amount: &api.AmountValue{Figure: figure}}
}

func TestSeveralDocumentsTakeADateAnAmountOrTextAndGiveThemBack(t *testing.T) {
	s := attrStore(t)
	for key, c := range map[string]struct {
		change api.AttributeChange
		want   string
	}{
		"due":    {api.AttributeChange{Date: text("2027-01-31")}, "2027-01-31"},
		"amount": {money12("£12.50"), `{"amount":12500,"currency":"GBP"}`},
		"number": {api.AttributeChange{Text: text("INV-7")}, "INV-7"},
	} {
		out := bulkSet(t, s, boss, key, c.change, 1, 2)
		if out.Count != 2 {
			t.Errorf("%s: count %d", key, out.Count)
		}
		for _, doc := range []int64{1, 2} {
			holds(t, s, doc, key, c.want)
			if _, byHand := value(t, s, doc, key); !byHand {
				t.Errorf("%s of %d is not marked as set by hand", key, doc)
			}
		}
		cleared := bulkSet(t, s, boss, key, api.AttributeChange{Clear: true}, 1, 2)
		holds(t, s, 2, key, "")
		unbulk(t, s, cleared)
		holds(t, s, 2, key, c.want)
		unbulk(t, s, out)
		holds(t, s, 1, key, "")
		holds(t, s, 2, key, "")
	}
}

func TestANewIDForSeveralDocumentsIsOneAccountAndUndoPutsEachBack(t *testing.T) {
	s := attrStore(t)
	// 1 and 2 are from one sender, 6 from another, 3 from none; 2 and 6 hold accounts already.
	all := boss
	all.Collections = []int64{1, 2}
	do(t, s, 2, typedID("1111 2222"))
	if _, err := s.Edit(context.Background(), all, 6, typedID("3333 4444")); err != nil {
		t.Fatal(err)
	}
	accounts := func() int { return one[int](t, s, "SELECT COUNT(*) FROM attribute_values") }
	before := accounts()
	out := bulkSet(t, s, all, "account", api.AttributeChange{ID: text("AE-9000")}, 1, 2, 3, 6)
	if out.Count != 4 || accounts() != before+1 {
		t.Fatalf("count %d, accounts %d from %d", out.Count, accounts(), before)
	}
	if n := one[int](t, s, "SELECT COUNT(DISTINCT value_id) FROM document_values WHERE document_id IN (1, 2, 3, 6)"); n != 1 {
		t.Errorf("%d accounts among the documents", n)
	}
	if _, err := s.UndoBatch(context.Background(), all, out.Batch); err != nil {
		t.Fatal(err)
	}
	holds(t, s, 1, "account", "")
	holds(t, s, 3, "account", "")
	holds(t, s, 2, "account", "1111 2222")
	holds(t, s, 6, "account", "3333 4444")
	if n := accounts(); n != before {
		t.Errorf("%d accounts after the undo, %d before the change", n, before)
	}
}

func TestOneAmountGoesToAllTheDocumentsInOneCurrency(t *testing.T) {
	s := attrStore(t)
	for doc, figure := range map[int64]string{1: "€1", 3: "£1", 4: "£2"} {
		do(t, s, doc, set("amount", money12(figure)))
	}
	all := func(want string, docs ...int64) {
		t.Helper()
		for _, doc := range docs {
			holds(t, s, doc, "amount", want)
		}
	}
	// What the one that has a currency keeps, the others get too.
	out := bulkSet(t, s, boss, "amount", money12("5"), 1, 2)
	all(`{"amount":5000,"currency":"EUR"}`, 1, 2)
	unbulk(t, s, out)
	// Where they differ, one that names none is refused and changes nothing.
	c := money12("6")
	_, err := s.Bulk(context.Background(), boss, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "set_value", Attribute: "amount", Change: &c}, 0)
	refused(t, err, "different currencies")
	all(`{"amount":1000,"currency":"EUR"}`, 1)
	holds(t, s, 2, "amount", "")
	bulkSet(t, s, boss, "amount", money12("$6"), 1, 2, 3)
	all(`{"amount":6000,"currency":"USD"}`, 1, 2, 3)
	// Where none has a value, the one most used elsewhere.
	bulkSet(t, s, boss, "amount", money12("7"), 9)
	all(`{"amount":7000,"currency":"USD"}`, 9)
}

func TestABadValueOfManyDocumentsChangesNone(t *testing.T) {
	s := attrStore(t)
	for key, c := range map[string]api.AttributeChange{
		"due":     {Date: text("31/01/2027")},
		"amount":  money12("lots"),
		"account": {ID: text("- -")},
		"number":  {Date: text("2027-01-31")},
	} {
		// Refused too where no document is one to change.
		for _, ids := range [][]int64{{1, 2}, {999}} {
			_, err := s.Bulk(context.Background(), boss, api.BulkRequest{IDs: ids, Op: "set_value", Attribute: key, Change: &c}, 0)
			if err == nil {
				t.Errorf("%s %+v on %v was taken", key, c, ids)
			}
		}
	}
	for what, r := range map[string]api.BulkRequest{
		"a value for a date":      {Op: "set_value", Attribute: "due", Value: &api.SetRef{Name: "2027-01-31"}},
		"a change for a name":     {Op: "set_value", Attribute: "about", Value: &api.SetRef{Name: "Car"}, Change: &api.AttributeChange{Clear: true}},
		"a change for another op": {Op: "add_tag", Value: &api.SetRef{Name: "x"}, Change: &api.AttributeChange{Clear: true}},
		"a note":                  {Op: "set_value", Attribute: "note", Change: &api.AttributeChange{Text: text("x")}},
	} {
		r.IDs = []int64{1}
		if _, err := s.Bulk(context.Background(), boss, r, 0); err == nil {
			t.Errorf("%s was taken", what)
		}
	}
	if n := one[int](t, s, "SELECT (SELECT COUNT(*) FROM document_details) + (SELECT COUNT(*) FROM document_values) + (SELECT COUNT(*) FROM attribute_values v JOIN attributes a ON a.id = v.attribute_id WHERE a.key <> 'origin')"); n != 0 {
		t.Errorf("%d rows written", n)
	}
}

func TestADocumentTheAttributeDoesNotCoverIsSkippedAndSaidSo(t *testing.T) {
	s := attrStore(t)
	all := boss
	all.Collections = []int64{1, 2}
	bulkSet(t, s, all, "due", api.AttributeChange{Date: text("2027-01-31")}, 6)
	exec(t, s, "UPDATE attributes SET everywhere = 0 WHERE key = 'due'")
	exec(t, s, "INSERT INTO attribute_collections (attribute_id, collection_id) SELECT id, 1 FROM attributes WHERE key = 'due'")
	exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 3")
	out := bulkSet(t, s, all, "due", api.AttributeChange{Date: text("2028-01-31")}, 1, 3, 6)
	// 6 holds a date already, which the page lets a person change.
	if out.Count != 2 || len(out.Skipped) != 1 || out.Skipped[0].ID != 3 || out.Skipped[0].Why == "" {
		t.Errorf("count %d, skipped %+v", out.Count, out.Skipped)
	}
	holds(t, s, 3, "due", "")
	holds(t, s, 6, "due", "2028-01-31")
}

// One that has gone since it was picked is said to have, and nobody learns whether it is hidden, in the Trash or was
// never there.
func TestABulkChangeNamesWhatIsNoLongerThereAlikeWhateverBecameOfIt(t *testing.T) {
	s := attrStore(t)
	exec(t, s, "UPDATE documents SET trashed_at = 1 WHERE id = 1")
	var gone []api.SkippedDocument
	for _, id := range []int64{1, 6, 999} { // in the Trash, out of sight, missing
		gone = append(gone, api.SkippedDocument{ID: id, Why: "no longer here"})
	}
	for _, r := range []api.BulkRequest{
		{Op: "add_tag", Value: &api.SetRef{Name: "Car"}},
		{Op: "set_collection", Value: &api.SetRef{ID: 1}},
		{Op: "trash"},
	} {
		r.IDs = []int64{1, 6, 999}
		out, err := s.Bulk(context.Background(), boss, r, 0)
		if err != nil || out.Count != 0 || !slices.Equal(out.Skipped, gone) {
			t.Errorf("%s: %+v, %v", r.Op, out, err)
		}
	}
}

func TestAnAmountForDocumentsWithNoneTakesTheCurrencyOfItsOwnAttributeFirst(t *testing.T) {
	s := attrStore(t)
	exec(t, s, `INSERT INTO attributes (id, key, name, kind, position, made_at, enabled) VALUES (102, 'a102', 'Deposit', 'amount', 102, 0, 1)`)
	for _, doc := range []int64{1, 2, 3} {
		do(t, s, doc, set("a102", money12("€1")))
	}
	do(t, s, 4, set("amount", money12("£1")))
	bulkSet(t, s, boss, "amount", money12("7"), 9)
	holds(t, s, 9, "amount", `{"amount":7000,"currency":"GBP"}`)
}

func TestAnAmountForSeveralTellsNothingOfOneTheWriterCannotSee(t *testing.T) {
	s := attrStore(t)
	all := boss
	all.Collections = []int64{1, 2}
	bulkSet(t, s, all, "amount", money12("CHF 1"), 6) // in a collection the others do not see
	bulkSet(t, s, boss, "amount", money12("7"), 1, 9)
	holds(t, s, 1, "amount", `{"amount":7000,"currency":""}`)
	holds(t, s, 9, "amount", `{"amount":7000,"currency":""}`)
}

func TestNoNameIsPutOnADocumentTheAttributeDoesNotCover(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	exec(t, s, "UPDATE attributes SET everywhere = 0 WHERE key IN ('about', 'a100', 'tag', 'sender')")
	exec(t, s, "INSERT INTO attribute_collections (attribute_id, collection_id) SELECT id, 2 FROM attributes WHERE everywhere = 0")
	all := boss
	all.Collections = []int64{1, 2}
	// Document 1 holds two tags and a sender from before, document 3 neither.
	bulk := func(op, key, name string) api.BulkResponse {
		t.Helper()
		out, err := s.Bulk(ctx, all, api.BulkRequest{IDs: []int64{1, 3}, Op: op, Attribute: key, Value: &api.SetRef{Name: name}}, 0)
		if err != nil {
			t.Fatalf("%s %s: %v", op, key, err)
		}
		return out
	}
	for _, c := range [][2]string{{"set_value", "about"}, {"add_value", "a100"}} {
		if out := bulk(c[0], c[1], "Car"); out.Count != 0 || len(out.Skipped) != 2 {
			t.Errorf("%s %s: %+v", c[0], c[1], out)
		}
	}
	for _, c := range [][2]string{{"add_tag", ""}, {"set_sender", ""}} {
		if out := bulk(c[0], c[1], "Car"); out.Count != 1 || len(out.Skipped) != 1 || out.Skipped[0].ID != 3 {
			t.Errorf("%s: %+v", c[0], out)
		}
	}
	// Taking off and clearing go everywhere.
	if out := bulk("remove_tag", "", "Car"); out.Count != 1 || len(out.Skipped) != 0 {
		t.Errorf("remove_tag: %+v", out)
	}
	if out := bulk("set_sender", "", ""); out.Count != 1 || len(out.Skipped) != 0 {
		t.Errorf("clear: %+v", out)
	}
}

func TestAnAccountPickedAndNotTypedLeavesTheDocumentsOnItAsTheyAre(t *testing.T) {
	s := attrStore(t)
	do(t, s, 1, set("account", api.AttributeChange{IDs: []string{"CARD-1111", "IBAN-2222"}}))
	do(t, s, 1, typedID("IBAN-2222"))
	out, err := s.Bulk(context.Background(), boss, api.BulkRequest{IDs: []int64{1, 2}, Op: "set_value", Attribute: "account",
		Change: &api.AttributeChange{ID: text("CARD-1111")}, Keep: true}, 0)
	if err != nil || out.Count != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	holds(t, s, 1, "account", "IBAN-2222")
	holds(t, s, 2, "account", "CARD-1111")
}

func TestAnIDGivenToSeveralStaysWhileAnotherOfThemStillHasTheChange(t *testing.T) {
	s := attrStore(t)
	docs := []int64{1, 2, 3}
	for _, order := range [][]int{{0, 1, 2}, {1, 0, 2}, {2, 1, 0}} {
		bulkSet(t, s, boss, "account", api.AttributeChange{IDs: []string{"A-1", "B-2"}}, docs...)
		var entries []int64
		for _, doc := range docs {
			entries = append(entries, entry(t, s, doc, "account"))
		}
		for n, i := range order {
			undo(t, s, entries[i])
			want := 2
			if n == len(order)-1 {
				want = 0 // the account goes too, which the change made
			}
			if got := idsOf(t, s); got != want {
				t.Errorf("order %v: %d IDs after %d undos, want %d", order, got, n+1, want)
			}
		}
	}
}

func TestOnlyAClearEmptiesTheAccountOfSeveralDocuments(t *testing.T) {
	s := attrStore(t)
	do(t, s, 1, typedID("1234 5678"))
	_, err := s.Bulk(context.Background(), boss, api.BulkRequest{IDs: []int64{1}, Op: "set_value", Attribute: "account",
		Change: &api.AttributeChange{ID: text(" ")}}, 0)
	refused(t, err, "bad ID")
	holds(t, s, 1, "account", "1234 5678")
}

func TestAnIDIsTakenBackThoughOneOfItsDocumentsMovedOnSince(t *testing.T) {
	s := attrStore(t)
	docs := []int64{1, 2, 3}
	for _, moved := range docs {
		exec(t, s, "DELETE FROM attribute_values")
		exec(t, s, "DELETE FROM attribute_ids")
		out := bulkSet(t, s, boss, "account", api.AttributeChange{IDs: []string{"A-1", "B-2"}}, docs...)
		do(t, s, moved, typedID("C-3"))
		unbulk(t, s, out)
		if n := one[int](t, s, "SELECT COUNT(*) FROM attribute_ids WHERE norm = 'B2'"); n != 0 {
			t.Errorf("document %d moved: B-2 stays", moved)
		}
	}
}

func TestPickingTheAccountAPaperHasAsAGuessMarksItAndLeavesSureOnesBe(t *testing.T) {
	s := detailed(t)
	unsure(t, s, 9, Unsure{Guessed: []string{"account"}})
	account := "AE-20417"
	out, err := s.Bulk(context.Background(), boss, api.BulkRequest{IDs: []int64{1, 9}, Op: "set_value", Attribute: "account",
		Change: &api.AttributeChange{ID: &account}, Keep: true}, 0)
	if err != nil || out.Count != 0 || len(out.Skipped) != 0 {
		t.Fatalf("bulk %+v, %v", out, err)
	}
	if got := marks(t, s, 9); got != "0 account" {
		t.Errorf("guessed: marks %q", got)
	}
	if got := marks(t, s, 1); got != "0 " {
		t.Errorf("sure: marks %q", got)
	}
}
