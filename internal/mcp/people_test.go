package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// namedOn is the people a document names, whoever may see it.
func (f *fixture) namedOn(t *testing.T, doc int64) string {
	t.Helper()
	var names string
	if err := f.DB.R.QueryRow(`SELECT COALESCE(group_concat(name, ', ' ORDER BY name), '') FROM people
		JOIN document_people ON person_id = id WHERE document_id = ?`, doc).Scan(&names); err != nil {
		t.Fatal(err)
	}
	return names
}

// named puts people on a document and returns their ids.
func (f *fixture) named(t *testing.T, doc int64, names ...string) []int64 {
	t.Helper()
	var ids []int64
	for _, n := range names {
		id := f.insert(t, `INSERT INTO people (name) VALUES (?)`, n)
		f.insert(t, `INSERT INTO document_people (document_id, person_id) VALUES (?, ?)`, doc, id)
		ids = append(ids, id)
	}
	return ids
}

func TestAddingAndRemovingPeopleKeepsTheOthersAndIsUndone(t *testing.T) {
	f := newFixture(t)
	ids := f.named(t, f.SamDoc, "Alex Example", "Sam Example")
	cs := f.session(t, f.Sam)

	text, isErr := call(t, cs, "edit_document", m{"id": f.SamDoc, "add_people": []m{{"name": "Robin Example"}}})
	if isErr || f.namedOn(t, f.SamDoc) != "Alex Example, Robin Example, Sam Example" {
		t.Fatalf("added: %q, %s", f.namedOn(t, f.SamDoc), text)
	}
	var answer struct{ Document map[string]json.RawMessage }
	if err := json.Unmarshal([]byte(text), &answer); err != nil {
		t.Fatal(err)
	}
	if _, old := answer.Document["person"]; old || !strings.Contains(string(answer.Document["people"]), "Robin Example") {
		t.Errorf("the answer: %s", text)
	}

	out := ok[documentOut](t, cs, "edit_document", m{"id": f.SamDoc, "remove_people": []int64{ids[0]}})
	if got := f.namedOn(t, f.SamDoc); got != "Robin Example, Sam Example" {
		t.Fatalf("removed: %q", got)
	}
	ok[m](t, cs, "undo", m{"batch": out.Batch})
	if got := f.namedOn(t, f.SamDoc); got != "Alex Example, Robin Example, Sam Example" {
		t.Errorf("undone: %q", got)
	}

	ok[m](t, cs, "bulk_edit", m{"ids": []int64{f.SamDoc}, "op": "remove_people", "value": m{"name": "sam example"}})
	ok[m](t, cs, "bulk_edit", m{"ids": []int64{f.SamDoc}, "op": "add_people", "value": m{"name": "Kim Example"}})
	if got := f.namedOn(t, f.SamDoc); got != "Alex Example, Kim Example, Robin Example" {
		t.Errorf("in bulk: %q", got)
	}
}

func TestSettingTheOnePersonIsRefusedAndSaysWhatToUse(t *testing.T) {
	f := newFixture(t)
	f.named(t, f.SamDoc, "Alex Example", "Sam Example")
	for tool, args := range map[string]m{
		"edit_document":             {"id": f.SamDoc, "title": "New", "person": m{"name": "Robin Example"}},
		"bulk_edit":                 {"ids": []int64{f.SamDoc}, "op": "set_person", "value": m{"name": "Robin Example"}},
		"edit_document to clear it": {"id": f.SamDoc, "person": m{}},
	} {
		tool, _, _ := strings.Cut(tool, " ")
		if text := refused(t, f, f.Sam, tool, args); !strings.Contains(text, "add_people") || !strings.Contains(text, "remove_people") {
			t.Errorf("%s: %q", tool, text)
		}
	}
	if got := f.namedOn(t, f.SamDoc); got != "Alex Example, Sam Example" {
		t.Errorf("it names %q", got)
	}
}

func TestPeopleOnADocumentOutOfSightStayHiddenAndUnchanged(t *testing.T) {
	f := newFixture(t)
	ids := f.named(t, f.AlexDoc, "Kim Example")
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "sam-token", who.options())
	var said []string
	for _, c := range []struct {
		tool string
		args m
	}{
		{"edit_document", m{"id": f.AlexDoc, "remove_people": ids}},
		{"edit_document", m{"id": f.AlexDoc, "add_people": []m{{"id": ids[0]}}}},
		{"bulk_edit", m{"ids": []int64{f.AlexDoc}, "op": "remove_people", "value": m{"id": ids[0]}}},
		{"bulk_edit", m{"ids": []int64{f.AlexDoc}, "op": "add_people", "value": m{"name": "Robin Example"}}},
	} {
		text, _ := call(t, cs, c.tool, c.args)
		said = append(said, text)
	}
	if all := strings.Join(said, "\n"); strings.Contains(all, "Kim") || len(who.asked) != 0 || f.namedOn(t, f.AlexDoc) != "Kim Example" {
		t.Errorf("said %s, asked %q, names %q", all, who.asked, f.namedOn(t, f.AlexDoc))
	}
	// A person only on hidden documents reads as one that does not exist.
	remove := func(value m) string {
		return refused(t, f, f.Sam, "bulk_edit", m{"ids": []int64{f.SamDoc}, "op": "remove_people", "value": value})
	}
	if hidden, none := remove(m{"id": ids[0]}), remove(m{"id": 987654}); hidden != none {
		t.Errorf("hidden %q, missing %q", hidden, none)
	}
}

func TestTheQuestionNamesEveryPersonTakenOff(t *testing.T) {
	f := newFixture(t)
	ids := f.docs(t, 11, f.AlexCol)
	people := f.named(t, ids[0], "Alex Example", "Sam Example", "Kim Example")
	for _, doc := range ids[1:] {
		f.insert(t, `INSERT INTO document_people (document_id, person_id) VALUES (?, ?)`, doc, people[0])
	}
	who := &person{action: "decline"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	for _, id := range ids[1:] {
		ok[m](t, cs, "edit_document", m{"id": id, "remove_people": people[:1]})
	}
	call(t, cs, "edit_document", m{"id": ids[0], "remove_people": people[:2], "add_people": []api.SetRef{{Name: "Robin Example"}}})
	want := "person ‘Robin Example’ added, people ‘Alex Example’ and ‘Sam Example’ taken off"
	if len(who.asked) != 1 || !strings.Contains(who.asked[0], want) {
		t.Errorf("asked %q", who.asked)
	}
}
