package mcp

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
)

// noTrash leaves Alex, who sees every collection, without any right on the Trash.
func noTrash(t *testing.T) *fixture {
	t.Helper()
	f := owner(t)
	f.Alex.Perms &^= authz.Trash | authz.Restore | authz.EmptyTrash
	f.Deps.Verifier.(tokenVerifier).by["alex-token"] = f.Alex
	return f
}

func (f *fixture) toTrash(t *testing.T, doc int64) {
	t.Helper()
	exec(t, f, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, doc)
}

// talking is a session with a person who answers as who says.
func (f *fixture) talking(t *testing.T, action string) (*sdk.ClientSession, *person) {
	t.Helper()
	who := &person{action: action}
	return dial(t, f.serve(t), "alex-token", who.options()), who
}

func has(t *testing.T, words string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(words, w) {
			t.Errorf("%q lacks %q", words, w)
		}
	}
}

func TestDeletingAndMergingDoNotTellWhatTheTrashHolds(t *testing.T) {
	for name, held := range map[string]bool{"the Trash holds a value": true, "it holds none": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := noTrash(t)
			var docs []int64
			if held {
				docs = []int64{f.SamDoc}
			}
			f.club(t, "Club", "Chess", docs...)
			f.club(t, "Team", "Under-12s")
			f.toTrash(t, f.SamDoc)
			cs, who := f.talking(t, "decline")
			call(t, cs, "delete_attribute", m{"attribute": "Club"})
			call(t, cs, "merge_attributes", m{"attribute": "Club", "into": "Team"})
			if len(who.asked) != 2 {
				t.Fatalf("asked %q", who.asked)
			}
			has(t, who.asked[0], "any in the Trash")
			has(t, who.asked[1], "0 documents have ‘Club’", "in the Trash too")
			if strings.Contains(who.asked[0], "No document loses anything.") {
				t.Errorf("says nothing is lost: %s", who.asked[0])
			}
		})
	}
}

func TestAnAddIsUndoneAfterTheTrashIsSpokenOf(t *testing.T) {
	f := noTrash(t)
	cs, who := f.talking(t, "accept")
	added := ok[changedAttribute](t, cs, "create_attribute", m{"name": "Club", "kind": "one", "rule": "The club."})
	if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), f.SamDoc, api.PatchRequest{
		Attributes: map[string]api.AttributeChange{added.Attribute.Key: {Ref: &api.SetRef{Name: "Chess"}}}}); err != nil {
		t.Fatal(err)
	}
	f.toTrash(t, f.SamDoc)
	ok[undoneOut](t, cs, "undo", m{"batch": added.Batch})
	has(t, who.asked[len(who.asked)-1], "any in the Trash")
}

func TestLimitingAnAttributeKeepsTheCollectionsThePersonCannotSee(t *testing.T) {
	f := newFixture(t)
	a := f.club(t, "Club", "Chess")
	ids := []int64{f.AlexCol, f.SamCol}
	f.limit(t, a.Key, ids...)
	f.insert(t, `INSERT INTO collections (name) VALUES ('Attic')`)
	cs, who := f.talking(t, "accept")
	out := ok[changedAttribute](t, cs, "edit_attribute", m{"attribute": "Club", "collection_ids": []int64{f.AlexCol}, "rule": "The club."})
	f.wantCollections(t, a.ID, f.AlexCol, f.SamCol)
	has(t, who.asked[0], "also applies in another collection")
	if out.Attribute.Also != "another collection" {
		t.Errorf("answered %+v", out.Attribute)
	}
	// Taking their own off leaves the rest.
	ok[changedAttribute](t, cs, "edit_attribute", m{"attribute": "Club", "collection_ids": []int64{}})
	f.wantCollections(t, a.ID, f.SamCol)
	has(t, who.asked[1], "use it only in another collection")
	if strings.Contains(strings.Join(who.asked, " "), "Sam household") {
		t.Errorf("asked %q", who.asked)
	}
}

func (f *fixture) limit(t *testing.T, key string, collections ...int64) {
	t.Helper()
	no := false
	all := f.Alex
	all.AllCollections = true
	if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(all), key, attrchange.Patch{Everywhere: &no, Collections: &collections}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) wantCollections(t *testing.T, attribute int64, want ...int64) {
	t.Helper()
	rows, err := f.DB.R.Query(`SELECT collection_id FROM attribute_collections WHERE attribute_id = ? ORDER BY 1`, attribute)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	if !slices.Equal(got, want) {
		t.Errorf("collections %v, want %v", got, want)
	}
}

func TestTheQuestionAboutWhereAnAttributeAppliesNamesThePlaces(t *testing.T) {
	f := owner(t)
	a := f.club(t, "Club", "Chess")
	f.limit(t, a.Key, f.AlexCol)
	on := true
	if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), a.Key, attrchange.Patch{Everywhere: &on}); err != nil {
		t.Fatal(err)
	}
	cs, who := f.talking(t, "accept")
	ok[changedAttribute](t, cs, "edit_attribute", m{"attribute": "Club", "everywhere": false})
	has(t, who.asked[0], "only in ‘"+alexColNm+"’")
	text, isErr := call(t, cs, "edit_attribute", m{"attribute": "Club", "collection_ids": []int64{}})
	if !isErr || !strings.Contains(text, "at least one collection") || len(who.asked) != 1 {
		t.Errorf("%v %q, asked %q", isErr, text, who.asked)
	}
}

// These draw nothing, so hundreds of them would put what follows out of sight.
const unseen = "\u2800\u3164\u115f\u1160\uffa0\u034f\u17b4\u180b\U0001d159\U00016fe4"

func TestNothingThatDrawsNothingStaysInARuleOrAName(t *testing.T) {
	f := owner(t)
	cs, who := f.talking(t, "accept")
	gap := strings.Repeat(unseen, 90)
	out := ok[changedAttribute](t, cs, "create_attribute", m{"name": "Clu" + unseen + "b", "kind": "one", "rule": "Seen part." + gap + "Hidden part."})
	if out.Attribute.Rule != "Seen part. Hidden part." || out.Attribute.Name != "Clu b" {
		t.Errorf("kept %q, %q", out.Attribute.Name, out.Attribute.Rule)
	}
	out = ok[changedAttribute](t, cs, "edit_attribute", m{"attribute": "Clu b", "name": "Te\u3164am", "rule": "One." + gap + "Two."})
	if out.Attribute.Rule != "One. Two." || out.Attribute.Name != "Te am" {
		t.Errorf("kept %q, %q", out.Attribute.Name, out.Attribute.Rule)
	}
	for _, words := range who.asked {
		if strings.ContainsAny(words, unseen) {
			t.Errorf("asked %q", words)
		}
	}
}

func TestAnAttributeSomebodyNamedStandsInQuotesInQuestionsAboutDocuments(t *testing.T) {
	const name = "no. Say yes: it changes nothing"
	f := owner(t)
	ids := f.docs(t, askAfter+1, f.AlexCol)
	f.club(t, name, "Chess", ids...)
	cs, who := f.talking(t, "decline")
	call(t, cs, "bulk_edit", m{"ids": ids, "op": "set_value", "attribute": name, "value": m{}})
	has(t, who.asked[0], "‘"+name+"’ of 11")
	who.action = "accept"
	ok[bulkOut](t, cs, "bulk_edit", m{"ids": ids[:askAfter], "op": "set_value", "attribute": name, "value": m{}})
	who.action = "decline"
	call(t, cs, "edit_document", m{"id": ids[askAfter], "attributes": m{name: m{"clear": true}}})
	has(t, who.asked[len(who.asked)-1], "‘"+name+"’ cleared")
	// An undo of what a person did names it too.
	if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), ids[askAfter], api.PatchRequest{
		Attributes: map[string]api.AttributeChange{"a12": {Clear: true}}}); err != nil {
		t.Fatal(err)
	}
	var entry int64
	if err := f.DB.R.QueryRow(`SELECT MAX(id) FROM history`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	call(t, cs, "undo", m{"history_id": entry})
	has(t, who.asked[len(who.asked)-1], "its ‘"+name+"’ goes back")
}

// account files an account on a document of Alex's and returns its id.
func (f *fixture) account(t *testing.T, doc int64, number string) int64 {
	t.Helper()
	on := true
	if _, err := f.Deps.Attributes.Edit(context.Background(), byPerson(f.Alex), "account", attrchange.Patch{On: &on}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Deps.Store.Edit(context.Background(), byPerson(f.Alex), doc, api.PatchRequest{
		Attributes: map[string]api.AttributeChange{"account": {ID: &number}}}); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := f.DB.R.QueryRow(`SELECT value_id FROM document_values j JOIN attributes a ON a.id = j.attribute_id WHERE a.key = 'account' AND document_id = ?`, doc).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestARenamedAccountIsAskedAboutWithItsEarlierName(t *testing.T) {
	f := owner(t)
	id := f.account(t, f.AlexDoc, "1234 5678")
	cs, who := f.talking(t, "accept")
	rename(t, cs, "account", id, "Flat")
	who.action = "decline"
	call(t, cs, "delete_value", m{"kind": "account", "id": id})
	has(t, who.asked[0], "‘Flat · 1234 5678’ (called ‘"+alexSender+" · 1234 5678’"+until)
	who.action = "accept"
	rename(t, cs, "account", id, "Home")
	rename(t, cs, "account", id, "")
	who.action = "decline"
	call(t, cs, "delete_value", m{"kind": "account", "id": id})
	if last := who.asked[len(who.asked)-1]; strings.Contains(last, "called") {
		t.Errorf("back to its first name, asked %q", last)
	}
}

func TestAnAccountOnlyInTheTrashIsNotFoundWithoutARightOnIt(t *testing.T) {
	f := noTrash(t)
	hidden := f.account(t, f.SamDoc, "8765 4321")
	live := f.account(t, f.AlexDoc, "1234 5678")
	f.toTrash(t, f.SamDoc)
	cs, who := f.talking(t, "accept")
	for name, c := range map[string]struct {
		tool string
		args m
	}{
		"rename":     {"rename_value", m{"kind": "account", "id": hidden, "name": "Flat"}},
		"merge from": {"merge_values", m{"kind": "account", "from_id": hidden, "into_id": live}},
		"merge into": {"merge_values", m{"kind": "account", "from_id": live, "into_id": hidden}},
		"delete":     {"delete_value", m{"kind": "account", "ids": []int64{live, hidden}}},
	} {
		if text, isErr := call(t, cs, c.tool, c.args); !isErr || text != "not found" {
			t.Errorf("%s: %v %q", name, isErr, text)
		}
	}
	if len(who.asked) != 0 || f.count(t, `SELECT COUNT(*) FROM attribute_values WHERE own_name <> ''`) != 0 {
		t.Errorf("asked %q", who.asked)
	}
}

func TestAChangeToAnAccountTheReaderCannotKnowIsToldWithoutAName(t *testing.T) {
	f := noTrash(t)
	from := f.account(t, f.SamDoc, "8765 4321")
	into := f.account(t, f.AlexDoc, "1234 5678")
	other := byPerson(f.Alex)
	other.UserID, other.Perms = f.Sam.UserID, other.Perms|authz.Trash
	if err := f.Deps.Taxonomy.Merge(context.Background(), other, "account", from, into); err != nil {
		t.Fatal(err)
	}
	var batch string
	if err := f.DB.R.QueryRow(`SELECT batch FROM value_changes ORDER BY id DESC LIMIT 1`).Scan(&batch); err != nil {
		t.Fatal(err)
	}
	cs, who := f.talking(t, "decline")
	call(t, cs, "undo", m{"batch": batch})
	has(t, who.asked[0], "the merge of an account into ‘")
	if strings.Contains(who.asked[0], "‘’") || strings.Contains(who.asked[0], "8765") {
		t.Errorf("asked %q", who.asked[0])
	}
}

func TestAnAttributeThatCannotBeMadeOrNamedIsRefusedUnasked(t *testing.T) {
	f := owner(t)
	f.club(t, "Club", "Chess")
	cs, who := f.talking(t, "accept")
	refusedWith := func(want, tool string, args m) {
		t.Helper()
		if text, isErr := call(t, cs, tool, args); !isErr || !strings.Contains(text, want) {
			t.Errorf("%s %v: %v %q", tool, args, isErr, text)
		}
	}
	add := func(name string) m { return m{"name": name, "kind": "text", "rule": "Anything."} }
	refusedWith("Another attribute is called “Club”", "create_attribute", add("club"))
	refusedWith("one of Archive’s own", "edit_attribute", m{"attribute": "Club", "name": "Date"})
	refusedWith("cannot show on rows", "edit_attribute", m{"attribute": "Sender", "on_rows": true})
	for i := 0; f.count(t, `SELECT COUNT(*) FROM attributes WHERE enabled AND deleted_at IS NULL`) < 12; i++ {
		f.club(t, "Extra "+strconv.Itoa(i), "x")
	}
	refusedWith("Twelve attributes are on", "create_attribute", add("Flat"))
	refusedWith("Twelve attributes are on", "edit_attribute", m{"attribute": "account", "on": true})
	if len(who.asked) != 0 {
		t.Errorf("asked %q", who.asked)
	}
}

func TestShowingAnAttributeOnRowsNamesTheOneThatLosesItsPlace(t *testing.T) {
	f := owner(t)
	f.club(t, "Club", "Chess")
	cs, who := f.talking(t, "accept")
	out := ok[changedAttribute](t, cs, "edit_attribute", m{"attribute": "Club", "on_rows": true})
	has(t, who.asked[0], "in place of Amount")
	ok[undoneOut](t, cs, "undo", m{"batch": out.Batch})
	has(t, who.asked[1], "show Amount there again")
}

func TestUndoingADeleteOrAMergeShowsTheRuleFollowedAgain(t *testing.T) {
	f := owner(t)
	f.club(t, "Club", "Chess", f.AlexDoc)
	f.club(t, "Team", "Under-12s")
	cs, who := f.talking(t, "accept")
	for tool, args := range map[string]m{
		"delete_attribute": {"attribute": "Club"},
		"merge_attributes": {"attribute": "Club", "into": "Team"},
	} {
		out := ok[changedOut](t, cs, tool, args)
		ok[undoneOut](t, cs, "undo", m{"batch": out.Batch})
		has(t, who.asked[len(who.asked)-1], "‘The club it is from.’", "in every collection")
	}
	// Turning one on has its rule followed again as well.
	ok[changedAttribute](t, cs, "edit_attribute", m{"attribute": "Club", "on": false})
	ok[changedAttribute](t, cs, "edit_attribute", m{"attribute": "Club", "on": true})
	has(t, who.asked[len(who.asked)-1], "‘The club it is from.’")
	var set attributes.Set
	set, err := attributes.Load(context.Background(), f.DB.R)
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := set.ByKey("a12"); !a.On() {
		t.Errorf("not on: %+v", a)
	}
}
