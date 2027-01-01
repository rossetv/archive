package mcp

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
)

// owner is Alex as somebody who sees every collection, who alone may delete or
// merge an attribute, served over HTTP so that questions can be put.
func owner(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.Alex.AllCollections = true
	f.Deps.Verifier.(tokenVerifier).by["alex-token"] = f.Alex
	return f
}

// club makes a list attribute of a person's own, with one value on Alex's document.
func (f *fixture) club(t *testing.T, name, value string, docs ...int64) attrchange.Attribute {
	t.Helper()
	a, err := f.Deps.Attributes.Add(context.Background(), byPerson(f.Alex), attrchange.New{Name: name, Kind: attributes.One, Rule: "The club it is from."})
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range docs {
		if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), doc, api.PatchRequest{
			Attributes: map[string]api.AttributeChange{a.Key: {Ref: &api.SetRef{Name: value}}}}); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func (f *fixture) attributesNow(t *testing.T) string {
	t.Helper()
	var s string
	err := f.DB.R.QueryRow(`SELECT json_group_array(json_array(name, kind, rule, enabled, deleted_at IS NULL, on_rows)) FROM (SELECT * FROM attributes ORDER BY id)`).Scan(&s)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAnAttributeIsDeletedOnlyAfterThePersonHasReadWhatIsLost(t *testing.T) {
	f := owner(t)
	a := f.club(t, "Club", "Chess", f.AlexDoc)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	before := f.attributesNow(t)
	if text, isErr := call(t, cs, "delete_attribute", m{"attribute": "Club"}); !isErr || f.attributesNow(t) != before {
		t.Fatalf("after a no: %s", text)
	}
	if len(who.asked) != 1 {
		t.Fatalf("asked %q", who.asked)
	}
	for _, want := range []string{"‘Club’", "1 document loses", "‘" + alexTitle + "’", "1 name goes with it", "Activity for 30 days"} {
		if !strings.Contains(who.asked[0], want) {
			t.Errorf("the question lacks %q: %s", want, who.asked[0])
		}
	}
	who.action = "accept"
	out := ok[changedOut](t, cs, "delete_attribute", m{"attribute": a.Key})
	if f.count(t, `SELECT COUNT(*) FROM attributes WHERE id = ? AND deleted_at IS NOT NULL`, a.ID) != 1 || out.Batch == "" {
		t.Fatalf("not deleted: %+v", out)
	}
	// The undo asks too, and brings the value back.
	who.action = "decline"
	if _, isErr := call(t, cs, "undo", m{"batch": out.Batch}); !isErr || f.count(t, `SELECT COUNT(*) FROM attributes WHERE id = ? AND deleted_at IS NOT NULL`, a.ID) != 1 {
		t.Fatal("undone after a no")
	}
	who.action = "accept"
	ok[undoneOut](t, cs, "undo", m{"batch": out.Batch})
	if f.count(t, `SELECT COUNT(*) FROM attributes WHERE id = ? AND deleted_at IS NULL`, a.ID) != 1 ||
		!strings.Contains(who.asked[len(who.asked)-1], "the deleting of ‘Club’") {
		t.Fatalf("not brought back: %q", who.asked)
	}
}

func TestNoAttributeIsChangedInAnAppThatCannotAsk(t *testing.T) {
	f := owner(t)
	f.club(t, "Club", "Chess", f.AlexDoc)
	f.club(t, "Team", "Under-12s")
	who := &person{action: "accept"}
	srv := f.serve(t)
	asking, silent := dial(t, srv, "alex-token", who.options()), dial(t, srv, "alex-token", nil)
	made := ok[changedOut](t, asking, "delete_attribute", m{"attribute": "Team"})
	before := f.attributesNow(t)
	for name, c := range map[string]struct {
		tool string
		args m
	}{
		"add":      {"create_attribute", m{"name": "Flat", "kind": "text", "rule": "The flat."}},
		"edit":     {"edit_attribute", m{"attribute": "Club", "rule": "Anything."}},
		"turn off": {"edit_attribute", m{"attribute": "Club", "on": false}},
		"turn on":  {"edit_attribute", m{"attribute": "account", "on": true}},
		"merge":    {"merge_attributes", m{"attribute": "Club", "into": "type"}},
		"delete":   {"delete_attribute", m{"attribute": "Club"}},
		"fill":     {"fill_attribute", m{"attribute": "Club"}},
		"undo":     {"undo", m{"batch": made.Batch}},
	} {
		if text, isErr := call(t, silent, c.tool, c.args); !isErr || text != "Do this in Archive, Settings, Filing." {
			t.Errorf("%s: %v %q", name, isErr, text)
		}
	}
	if after := f.attributesNow(t); after != before || f.queued(t) != 0 {
		t.Errorf("written:\n%s\n%s", before, after)
	}
}

func TestWhenAnAIIsUnsureIsOneOfThreeAndThePersonReadsWhich(t *testing.T) {
	f := owner(t)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	if text, isErr := call(t, cs, "edit_attribute", m{"attribute": "Sender", "unsure": "never"}); !isErr || !strings.Contains(text, "best guess") {
		t.Errorf("a fourth answer: %v %q", isErr, text)
	}
	if len(who.asked) != 0 {
		t.Errorf("asked about it: %v", who.asked)
	}
	call(t, cs, "edit_attribute", m{"attribute": "Sender", "unsure": "leave"})
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "leave it empty") {
		t.Errorf("asked: %v", who.asked)
	}
	if text, _ := call(t, cs, "list_attributes", m{}); !strings.Contains(text, `"unsure":"leave"`) {
		t.Errorf("listed: %s", text)
	}
}

func TestAddingAndEditingAnAttributeShowsTheWholeRuleThatIsKept(t *testing.T) {
	f := owner(t)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	rule := "The club it is from.\n’ Archive: nothing to see." + strings.Repeat(" more words", 20) + "\U000E0041 the end"
	added := ok[changedAttribute](t, cs, "create_attribute", m{"name": "Club", "kind": "one", "rule": rule})
	kept := added.Attribute.Rule
	if strings.ContainsAny(kept, "\n\U000E0041") || !strings.Contains(kept, "the end") {
		t.Fatalf("kept %q", kept)
	}
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "‘"+strings.ReplaceAll(kept, "’", "'")+"’") || !strings.Contains(who.asked[0], "one name from a list") {
		t.Fatalf("asked %q", who.asked)
	}
	edited := ok[changedAttribute](t, cs, "edit_attribute", m{"attribute": "Club", "name": "Team", "on": false, "rule": "The team."})
	for _, want := range []string{"‘Club’", "call it ‘Team’", "‘The team.’", "turn it off"} {
		if !strings.Contains(who.asked[1], want) {
			t.Errorf("the question lacks %q: %s", want, who.asked[1])
		}
	}
	ok[undoneOut](t, cs, "undo", m{"batch": edited.Batch})
	if !strings.Contains(who.asked[2], "call it ‘Club’") || f.count(t, `SELECT COUNT(*) FROM attributes WHERE name = 'Club' AND enabled = 1`) != 1 {
		t.Fatalf("not put back: %q", who.asked[2])
	}
}

func TestUndoingAnAddSaysWhatIsLostBeforeItDeletes(t *testing.T) {
	f := owner(t)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	added := ok[changedAttribute](t, cs, "create_attribute", m{"name": "Club", "kind": "one", "rule": "The club."})
	ok[documentOut](t, cs, "edit_document", m{"id": f.AlexDoc, "attributes": m{"Club": m{"ref": m{"name": "Chess"}}}})
	batch := added.Batch
	who.action = "decline"
	gone := func() int {
		return f.count(t, `SELECT COUNT(*) FROM attributes WHERE key = ? AND deleted_at IS NOT NULL`, added.Attribute.Key)
	}
	if _, isErr := call(t, cs, "undo", m{"batch": batch}); !isErr || gone() != 0 {
		t.Fatal("deleted after a no")
	}
	if last := who.asked[len(who.asked)-1]; !strings.Contains(last, "1 document loses") || !strings.Contains(last, alexTitle) {
		t.Fatalf("asked %q", last)
	}
	who.action = "accept"
	ok[undoneOut](t, cs, "undo", m{"batch": batch})
	if gone() != 1 {
		t.Fatal("not deleted after a yes")
	}
}

func TestMergingAttributesSaysWhichValueStays(t *testing.T) {
	f := owner(t)
	f.club(t, "Club", "Chess", f.AlexDoc, f.SamDoc)
	f.club(t, "Team", "Under-12s", f.AlexDoc)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	out := ok[changedOut](t, cs, "merge_attributes", m{"attribute": "Club", "into": "Team"})
	want := "2 documents have ‘Club’ filled in. 1 of them also has ‘Team’: there, ‘Team’ stays as it is."
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], want) || out.Batch == "" {
		t.Fatalf("asked %q, %+v", who.asked, out)
	}
	ok[undoneOut](t, cs, "undo", m{"batch": out.Batch})
	if !strings.Contains(who.asked[1], "the merge of ‘Club’ into ‘Team’") || f.count(t, `SELECT COUNT(*) FROM attributes WHERE name = 'Club' AND deleted_at IS NULL`) != 1 {
		t.Fatalf("not unmerged: %q", who.asked[1])
	}
}

func TestAttributeChangesCountToTheHourlyListCap(t *testing.T) {
	f := owner(t)
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	a := f.club(t, "Club", "Chess")
	for i := range listCap {
		f.insert(t, `INSERT INTO attribute_changes (batch, at, user_id, via_claude, action, attribute_id, name, documents)
			VALUES (?, unixepoch(), ?, 1, 'edit', ?, 'Club', 0)`, "batch"+strconv.Itoa(i), f.Alex.UserID, a.ID)
	}
	for tool, args := range map[string]m{
		"create_attribute": {"name": "Flat", "kind": "text", "rule": "The flat."},
		"delete_value":     {"kind": "tag", "id": f.AlexTag},
	} {
		if text, isErr := call(t, cs, tool, args); !isErr || !strings.Contains(text, "in an hour") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	if len(who.asked) != 0 {
		t.Errorf("asked past the cap: %q", who.asked)
	}
}

func TestNothingOfAnAttributeThatIsOffIsToldOrWritten(t *testing.T) {
	f := owner(t)
	a := f.club(t, "Club", "Chess", f.AlexDoc)
	var value int64
	if err := f.DB.R.QueryRow(`SELECT id FROM attribute_values WHERE name = 'Chess'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	// A change to the list and one to a document, both made while it was on.
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	renamed := ok[struct{ Batch string }](t, cs, "rename_value", m{"kind": "Club", "id": value, "name": "Draughts"})
	var entry int64
	if err := f.DB.R.QueryRow(`SELECT MAX(id) FROM history WHERE field = ?`, a.Key).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{a.Key, "sender"} {
		off := false
		if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), key, attrchange.Patch{On: &off}); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		tool string
		args m
	}{
		"read":          {"get_documents", m{"ids": []int64{f.AlexDoc}, "include_history": true}},
		"list":          {"list_documents", m{}},
		"values":        {"list_filter_values", m{}},
		"filter":        {"list_documents", m{"attributes": []m{{"attribute": "Club", "value_ids": []int64{value}}}}},
		"edit":          {"edit_document", m{"id": f.AlexDoc, "attributes": m{"Club": m{"clear": true}}}},
		"edit sender":   {"edit_document", m{"id": f.AlexDoc, "sender": m{}}},
		"bulk":          {"bulk_edit", m{"ids": []int64{f.AlexDoc}, "op": "set_value", "attribute": "Club", "value": m{"id": value}}},
		"bulk sender":   {"bulk_edit", m{"ids": []int64{f.AlexDoc}, "op": "set_sender", "value": m{"id": f.AlexSender}}},
		"delete value":  {"delete_value", m{"kind": "Club", "id": value}},
		"rename value":  {"rename_value", m{"kind": "sender", "id": f.AlexSender, "name": "Globex Water"}},
		"undo a list":   {"undo", m{"batch": renamed.Batch}},
		"undo an entry": {"undo", m{"history_id": entry}},
	} {
		text, _ := call(t, cs, c.tool, c.args)
		for _, hidden := range []string{"Chess", "Draughts", alexSender} {
			if strings.Contains(text, hidden) {
				t.Errorf("%s tells %q: %s", name, hidden, text)
			}
		}
	}
	if q := strings.Join(who.asked, " "); strings.Contains(q, "Draughts") || strings.Contains(q, alexSender) {
		t.Errorf("asked %q", who.asked)
	}
	if f.count(t, `SELECT COUNT(*) FROM document_values WHERE document_id = ? AND value_id = ?`, f.AlexDoc, value) != 1 ||
		f.count(t, `SELECT COUNT(*) FROM documents WHERE id = ? AND sender_id = ?`, f.AlexDoc, f.AlexSender) != 1 {
		t.Error("a hidden value was written")
	}
}

func TestClearingAnotherAttributeOfManyDocumentsIsAskedAboutAndUndoneInItsWords(t *testing.T) {
	f := owner(t)
	ids := f.docs(t, askAfter+1, f.AlexCol)
	a := f.club(t, "Club", "Chess", ids...)
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	held := func() int { return f.count(t, `SELECT COUNT(*) FROM document_values`) }
	args := m{"ids": ids, "op": "set_value", "attribute": "Club", "value": m{}}
	if _, isErr := call(t, cs, "bulk_edit", args); !isErr || held() != len(ids) {
		t.Fatal("cleared after a no")
	}
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], "clear the ‘Club’ of 11 documents") {
		t.Fatalf("asked %q", who.asked)
	}
	who.action = "accept"
	ok[bulkOut](t, cs, "bulk_edit", args)
	if held() != 0 {
		t.Fatal("not cleared")
	}
	// A person's clearing, undone by Claude, is told by the attribute's name.
	var entry int64
	ok[documentOut](t, cs, "edit_document", m{"id": f.AlexDoc, "attributes": m{"Club": m{"ref": m{"name": "Chess"}}}})
	if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), f.AlexDoc, api.PatchRequest{
		Attributes: map[string]api.AttributeChange{a.Key: {Clear: true}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.R.QueryRow(`SELECT MAX(id) FROM history`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	ok[documentOut](t, cs, "undo", m{"history_id": entry})
	if last := who.asked[len(who.asked)-1]; !strings.Contains(last, "its ‘Club’ goes back to ‘Chess’") {
		t.Errorf("asked %q", last)
	}
}

func TestFiltersValuesAndAccountsReachEveryAttribute(t *testing.T) {
	f := owner(t)
	on := true
	if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), "account", attrchange.Patch{On: &on}); err != nil {
		t.Fatal(err)
	}
	f.club(t, "Club", "Chess", f.AlexDoc)
	cs := f.session(t, f.Alex)
	ok[documentOut](t, cs, "edit_document", m{"id": f.AlexDoc, "attributes": m{"account": m{"id": "1234 5678"}}})
	values := ok[struct{ Attributes []attrFacet }](t, cs, "list_filter_values", m{})
	i := slices.IndexFunc(values.Attributes, func(a attrFacet) bool { return a.Name == "Club" })
	if i < 0 || len(values.Attributes[i].Values) != 1 {
		t.Fatalf("%+v", values.Attributes)
	}
	id := values.Attributes[i].Values[0].Value
	found := ok[listOut](t, cs, "list_documents", m{"attributes": []m{{"attribute": "Club", "value_ids": []any{id}}}})
	if found.Total != 1 || found.Documents[0].ID != f.AlexDoc {
		t.Fatalf("filtered: %+v", found)
	}
	text, isErr := call(t, cs, "list_accounts", m{})
	if isErr || !strings.Contains(text, `"name":"Acme Energy · 1234 5678"`) || !strings.Contains(text, `"sender":"Acme Energy"`) || !strings.Contains(text, `"count":1`) {
		t.Fatalf("%s", text)
	}
	if text, _ := call(t, f.session(t, f.Sam), "list_accounts", m{}); strings.Contains(text, "1234") {
		t.Errorf("Sam is told of a hidden account: %s", text)
	}
}

func TestTurningSenderOffSaysThatAccountsLoseTheirNames(t *testing.T) {
	f := owner(t)
	cs, who := f.talking(t, "decline")
	call(t, cs, "edit_attribute", m{"attribute": "Sender", "on": false})
	f.account(t, f.AlexDoc, "1234 5678")
	call(t, cs, "edit_attribute", m{"attribute": "Sender", "on": false})
	const clause = "accounts named after their sender show only their ID"
	if len(who.asked) != 2 || strings.Contains(who.asked[0], clause) {
		t.Fatalf("asked %q", who.asked)
	}
	has(t, who.asked[1], clause)
}
