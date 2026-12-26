package mcp

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/attrchange"
)

func TestClaudeSetsADateOfManyDocumentsAndIsAskedOnlyWhereOneIsReplaced(t *testing.T) {
	f := owner(t)
	on := true
	for _, key := range []string{"due", "account", "amount"} {
		if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), key, attrchange.Patch{On: &on}); err != nil {
			t.Fatal(err)
		}
	}
	ids := f.docs(t, askAfter+2, f.AlexCol)
	cs, who := f.talking(t, "decline")
	set := func(key string, change m, docs []int64) m {
		return m{"ids": docs, "op": "set_value", "attribute": key, "change": change}
	}
	held := func(date string) int {
		return f.count(t, `SELECT COUNT(*) FROM document_details WHERE text = ?`, date)
	}

	// Filling in what was empty loses nothing.
	ok[bulkOut](t, cs, "bulk_edit", set("due", m{"date": "2027-01-31"}, ids[:askAfter+1]))
	if len(who.asked) != 0 || held("2027-01-31") != askAfter+1 {
		t.Fatalf("asked %q, %d set", who.asked, held("2027-01-31"))
	}
	// The one that is empty still is not among those that lose a date.
	if _, isErr := call(t, cs, "bulk_edit", set("due", m{"date": "2028-02-29"}, ids)); !isErr || held("2028-02-29") != 0 {
		t.Fatal("changed after a no")
	}
	if len(who.asked) != 1 {
		t.Fatalf("asked %q", who.asked)
	}
	has(t, who.asked[0], "change the ", " of 11 documents", "2028-02-29")
	call(t, cs, "bulk_edit", set("due", m{"clear": true}, ids))
	has(t, who.asked[1], "clear the ", " of 11 documents")
	who.action = "accept"
	ok[bulkOut](t, cs, "bulk_edit", set("due", m{"date": "2028-02-29"}, ids))
	if held("2028-02-29") != askAfter+2 {
		t.Fatalf("%d set after a yes", held("2028-02-29"))
	}

	// A value that cannot be read is refused before anything is asked.
	asked := len(who.asked)
	for _, bad := range []m{set("amount", m{"amount": m{"figure": "lots"}}, ids), set("due", m{"date": "soon"}, ids),
		{"ids": ids, "op": "set_value", "attribute": "due", "value": m{"name": "2027-01-31"}},
		{"ids": ids, "op": "set_sender", "value": m{}, "change": m{"clear": true}}} {
		if _, isErr := call(t, cs, "bulk_edit", bad); !isErr {
			t.Errorf("%v was taken", bad)
		}
	}
	if len(who.asked) != asked {
		t.Errorf("asked %q", who.asked[asked:])
	}

	// Another ID of the account they are on takes nothing from them.
	ok[bulkOut](t, cs, "bulk_edit", set("account", m{"id": "1234 5678"}, ids))
	ok[bulkOut](t, cs, "bulk_edit", set("account", m{"ids": []string{"1234 5678", "AE-20417"}}, ids))
	if len(who.asked) != asked {
		t.Errorf("asked %q", who.asked[asked:])
	}
	if f.count(t, `SELECT COUNT(DISTINCT value_id) FROM document_values`) != 1 {
		t.Error("not one account")
	}
}

func TestClaudeIsToldWhichDocumentsTheAttributeDoesNotCover(t *testing.T) {
	f := owner(t)
	f.docs(t, 1, f.AlexCol)
	on, everywhere := true, false
	other := []int64{f.insert(t, `INSERT INTO collections (name) VALUES ('Elsewhere')`)}
	if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), "due",
		attrchange.Patch{On: &on, Everywhere: &everywhere, Collections: &other}); err != nil {
		t.Fatal(err)
	}
	cs, _ := f.talking(t, "accept")
	out := ok[bulkOut](t, cs, "bulk_edit", m{"ids": []int64{f.AlexDoc}, "op": "set_value", "attribute": "due", "change": m{"date": "2027-01-31"}})
	if out.Count != 0 || len(out.Skipped) != 1 {
		t.Fatalf("%+v", out)
	}
	has(t, out.Skipped[0].Why, "does not cover")
}

func TestClaudeIsToldToNameTheCurrencyWhereTheDocumentsUseDifferentOnes(t *testing.T) {
	f := owner(t)
	on := true
	if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), "amount", attrchange.Patch{On: &on}); err != nil {
		t.Fatal(err)
	}
	ids := f.docs(t, 2, f.AlexCol)
	cs, who := f.talking(t, "accept")
	set := func(figure, currency string, docs ...int64) m {
		return m{"ids": docs, "op": "set_value", "attribute": "amount", "change": m{"amount": m{"figure": figure, "currency": currency}}}
	}
	ok[bulkOut](t, cs, "bulk_edit", set("1", "EUR", ids[0]))
	ok[bulkOut](t, cs, "bulk_edit", set("1", "GBP", ids[1]))
	words, isErr := call(t, cs, "bulk_edit", set("5", "", ids...))
	if !isErr || len(who.asked) != 0 || f.count(t, `SELECT COUNT(*) FROM document_details WHERE amount = 1000`) != 2 {
		t.Fatalf("%v %q, asked %q", isErr, words, who.asked)
	}
	has(t, words, "different currencies", "amount.currency")
}
