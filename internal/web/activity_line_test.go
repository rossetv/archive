package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
)

const me, other = int64(1), int64(2)

// madeAt is a change by user that sentences and grouping read, minutes before noon.
func madeAt(minutes, user int64, batch string, change taxonomy.Change) claudeEntry {
	return claudeEntry{at: deskNoon - minutes*60, user: user, batch: batch, list: &change}
}

func renamed(from, to string) taxonomy.Change {
	return taxonomy.Change{Kind: "tag", Action: taxonomy.ActionRename, OldName: from, NewName: to}
}

func deleted(kind, name string) taxonomy.Change {
	return taxonomy.Change{Kind: kind, Action: taxonomy.ActionDelete, OldName: name}
}

func grouped(changes ...claudeEntry) (out []string) {
	for _, l := range groupLines(changes, me, true) {
		var ids []string
		for _, c := range l.changes {
			ids = append(ids, c.batch)
		}
		out = append(out, strings.Join(ids, "+"))
	}
	return out
}

func TestTheReadersQuietChangesMakeOneLinePastWhatOthersDid(t *testing.T) {
	claude := madeAt(100, me, "claude", renamed("x", "y"))
	claude.claude = true
	for name, c := range map[string]struct {
		changes []claudeEntry
		want    []string
	}{
		"others in between": {[]claudeEntry{
			madeAt(0, me, "a", renamed("b", "c")), madeAt(50, other, "them", renamed("m", "n")), claude,
			madeAt(300, me, "d", renamed("e", "f")),
		}, []string{"a+d", "them", "claude"}},
		"another changed the same name": {[]claudeEntry{
			madeAt(0, me, "a", renamed("rent", "lease")), madeAt(50, other, "them", renamed("let", "rent")),
			madeAt(100, me, "d", renamed("hire", "let")), madeAt(120, me, "e", renamed("let", "rent")),
		}, []string{"a+d", "them", "e"}},
		"a removal is not quiet": {[]claudeEntry{
			madeAt(0, me, "a", renamed("b", "c")), madeAt(1, me, "gone", deleted("tag", "z")), madeAt(2, me, "d", renamed("e", "f")),
		}, []string{"a+d", "gone"}},
		"more than six hours apart": {[]claudeEntry{
			madeAt(0, me, "a", renamed("b", "c")), madeAt(6*60+1, me, "d", renamed("e", "f")),
		}, []string{"a", "d"}},
		"a day at most": {[]claudeEntry{
			madeAt(0, me, "a", renamed("a", "b")), madeAt(6*60, me, "b", renamed("c", "d")), madeAt(12*60, me, "c", renamed("e", "f")),
			madeAt(18*60, me, "d", renamed("g", "h")), madeAt(24*60+1, me, "e", renamed("i", "j")),
		}, []string{"a+b+c+d", "e"}},
		"another maker ends another's line": {[]claudeEntry{
			madeAt(0, other, "a", renamed("a", "b")), madeAt(1, 3, "b", renamed("c", "d")), madeAt(2, other, "c", renamed("e", "f")),
		}, []string{"a", "b", "c"}},
	} {
		if got := grouped(c.changes...); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestTheDeskShowsWhatMattersThenTheReadersOwn(t *testing.T) {
	run := claudeEntry{at: deskNoon - 4*3600, user: me, batch: "run", run: &claudeChange{Again: []api.RunAgain{{}}}}
	old := madeAt(4*24*60, other, "old", renamed("a", "b"))
	lines := groupLines([]claudeEntry{
		madeAt(0, me, "own", renamed("a", "b")),
		madeAt(30, me, "gone", deleted("tag", "z")),
		madeAt(60, other, "theirs", renamed("c", "d")),
		madeAt(120, other, "theirs2", renamed("e", "f")),
		run, old,
	}, me, true)
	var got []string
	for _, l := range pickDesk(lines, deskNoon, me) {
		got = append(got, l.newest().batch)
	}
	// The run first, then the newest that matter, then the reader's own, though it is newer.
	if want := []string{"run", "gone", "theirs", "own"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestASentenceSaysTheHeaviestAndCountsTheRest(t *testing.T) {
	f := &lineFacts{}
	line := func(changes ...taxonomy.Change) string {
		var out []claudeEntry
		for i, c := range changes {
			out = append(out, madeAt(int64(i), me, fmt.Sprint(i), c))
		}
		return f.sentence(out)
	}
	merged := taxonomy.Change{Kind: "type", Action: taxonomy.ActionMerge, OldName: "Policy", NewName: "Insurance"}
	for want, got := range map[string]string{
		"Deleted 5 tags: school, home and 3 more":                   line(deleted("tag", "school"), deleted("tag", "home"), deleted("tag", "a"), deleted("tag", "b"), deleted("tag", "c")),
		"Deleted 2 tags, and 1 more change":                         line(renamed("x", "y"), deleted("tag", "school"), deleted("tag", "home")),
		"Merged type ‘Policy’ into ‘Insurance’, and 2 more changes": line(renamed("a", "b"), merged, renamed("c", "d")),
		"Deleted 2 names from 2 lists":                              line(deleted("tag", "a"), deleted("type", "b")),
		// A name that is hidden is never one of those listed.
		"Deleted 5 accounts: Spare and 4 more": line(deleted("account", ""), deleted("account", "Spare"), deleted("account", ""), deleted("account", ""), deleted("account", "")),
		"Deleted 2 accounts":                   line(deleted("account", ""), deleted("account", "")),
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// detail is what See changes shows user of the newest line.
func (e *docsEnv) detail(t *testing.T, user int64, line api.ChangeLine) changeDetail {
	t.Helper()
	rec := e.call(user, "GET", "/api/changes/"+line.ID+"/"+line.First, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("line: %d %s", rec.Code, rec.Body)
	}
	return decodeInto[changeDetail](t, rec)
}

func (e *docsEnv) lines(t *testing.T, user int64) (out []api.ChangeLine) {
	t.Helper()
	for _, x := range e.latelyAnswer(t, user, "?show=changes&count=1000").Entries {
		out = append(out, *x.Line)
	}
	return out
}

func TestManySavesOfARuleAreOneLineFromTheFirstToTheLast(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	// The add is not quiet work of the same sitting once it is a week old.
	e.exec(t, `UPDATE attribute_changes SET at = at - 7 * 86400`)
	for _, rule := range []string{"Its main colour.", "Its colour.", "The colour it mostly is."} {
		e.ok(t, 200, "PATCH", "/api/attributes/"+key, fmt.Sprintf(`{"rule":%q}`, rule))
	}
	line := e.lines(t, e.Alex)[0]
	if line.What != "Reworded the rule of ‘Colour’" || line.Tally != "3 saves" || line.Changes != 3 || !line.See || line.Undo != "/api/changes/"+line.ID+"/"+line.First+"/undo" {
		t.Fatalf("line: %+v", line)
	}
	got := e.detail(t, e.Alex, line)
	if len(got.Things) != 1 {
		t.Fatalf("things: %+v", got.Things)
	}
	thing := got.Things[0]
	if !thing.Rule || thing.Was != "The Colour of it." || thing.Now != "The colour it mostly is." || thing.Tally != "3 saves" || thing.Undo != "/api/changes/"+line.ID+"/undo?all" {
		t.Errorf("thing: %+v", thing)
	}
	steps := thing.Steps
	if len(steps) != 3 || steps[0].ID != line.ID || steps[2].ID != line.First || steps[0].Undo != "/api/changes/"+line.ID+"/undo" || steps[1].Undo != "" {
		t.Errorf("steps: %+v", steps)
	}
	want := lineUndo{At: line.Undo, Can: 1, Of: 1, Does: "Puts the rule back as it was.", DoesBefore: line.From}
	if got.Undo == nil || *got.Undo != want {
		t.Errorf("undo: %+v, want %+v", got.Undo, want)
	}

	// Taking back the newest save leaves the line and the net of what stands.
	e.ok(t, 200, "POST", steps[0].Undo, "")
	after := e.lines(t, e.Alex)[0]
	if after.ID != line.ID || after.TakenBack != 1 || after.Undone {
		t.Errorf("after: %+v", after)
	}
	if thing = e.detail(t, e.Alex, after).Things[0]; thing.Now != "Its colour." || thing.Steps[1].Undo == "" {
		t.Errorf("after: %+v", thing)
	}
}

func TestALineSaysWhatCannotBeTakenBackAndWhatUndoingDeletes(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	if got.Undo == nil || got.Undo.At == "" || !got.Things[0].Deletes || !strings.Contains(got.Undo.Does, "goes, which is asked about first.") {
		t.Errorf("an add: %+v %+v", got.Undo, got.Things)
	}
	// Somebody else's later change of the same setting is what the older save waits for.
	e.exec(t, `UPDATE attribute_changes SET at = at - 3 * 86400`)
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"rule":"Its main colour."}`)
	e.exec(t, `UPDATE attribute_changes SET at = at - 86400 WHERE action = 'edit'`)
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"rule":"Its colour."}`)
	older := e.lines(t, e.Alex)[1]
	got = e.detail(t, e.Alex, older)
	if older.Undo != "" || got.Undo != nil || got.Stays != "Changed again later" || got.Things[0].Why != "Changed again later" || got.Things[0].Undo != "" {
		t.Errorf("a save with a later one: %+v %+v %+v", older, got.Undo, got)
	}
}

func TestOnlyWhoManagesSettingsIsGivenTheWordsOfARule(t *testing.T) {
	e := newAttrEnv(t)
	e.ok(t, 200, "PATCH", "/api/attributes/"+e.add(t, "Colour", "text"), `{"rule":"A secret of the house."}`)
	line := e.lines(t, e.Alex)[0]
	path := "/api/changes/" + line.ID + "/" + line.First
	for _, user := range []int64{e.Robin, e.Sam} {
		rec := e.call(user, "GET", path, nil)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("user %d: %d %s", user, rec.Code, rec.Body)
		}
		if b := asJSON(e.activityAnswer(t, user, "")); strings.Contains(b, "secret") || strings.Contains(b, "Colour") {
			t.Errorf("user %d reads it on Activity: %s", user, b)
		}
	}
	// An admin of one collection is shown only their own.
	admin := authz.Principal{UserID: e.Sam, Collections: []int64{e.SamCol}, Perms: authz.View | authz.ManageSettings}
	all, err := e.D.newest(context.Background(), admin, "", 0, 0)
	if err != nil || len(all.changed) != 0 || len(all.lately.Entries) != len(all.came) {
		t.Errorf("another admin: %+v %v", all, err)
	}
}

func TestAReaderIsToldNothingOfAFolderOrPaperOutOfTheirReach(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	open := e.addDoc(t, e.Alex, e.SamCol, "Open bill", "application/pdf", strings.Repeat("c", 64))
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{open}, Op: "set_collection", Value: &api.SetRef{ID: e.AlexCol}}, 0); err != nil {
		t.Fatal(err)
	}
	// One tag on a paper Robin sees and one they do not.
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{open, e.SamDoc}, Op: "add_tag", Value: &api.SetRef{Name: "trip"}}, 0); err != nil {
		t.Fatal(err)
	}
	line := e.lines(t, e.Robin)[0]
	got := e.detail(t, e.Robin, line)
	whole := asJSON(got) + asJSON(line)
	for _, hidden := range []string{"Sam household", fmt.Sprintf(`"id":%d,`, e.SamDoc)} {
		if strings.Contains(whole, hidden) {
			t.Errorf("Robin reads %q: %s", hidden, whole)
		}
	}
	if !strings.Contains(whole, "another folder") || line.Documents != 1 {
		t.Errorf("documents %d: %s", line.Documents, whole)
	}
	tagged := got.Things[slices.IndexFunc(got.Things, func(c changedThing) bool { return c.Unseen })]
	if !tagged.Unseen || len(tagged.Documents) != 1 || tagged.Documents[0].ID != open {
		t.Errorf("tagged: %+v", tagged)
	}
	page := decodeInto[paperPage](t, e.call(e.Robin, "GET", "/api/changes/"+tagged.ID+"/papers", nil))
	if len(page.Documents) != 1 || !page.Unseen {
		t.Errorf("papers: %+v", page)
	}
	// Who sees none of it is not told that there is a line.
	e.exec(t, `DELETE FROM group_collections`)
	for _, path := range []string{"/api/changes/" + line.ID + "/" + line.First, "/api/changes/" + tagged.ID + "/papers"} {
		if rec := e.call(e.Robin, "GET", path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestPapersInTheTrashAreCountedOnlyForWhoSeesTheTrash(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	gone := e.addDoc(t, e.Alex, e.AlexCol, "Gone", "application/pdf", strings.Repeat("c", 64))
	e.sender(t, e.AlexDoc, "Acme")
	id := e.sender(t, gone, "Acme")
	admin := authz.Principal{UserID: e.Alex, AllCollections: true, Perms: authz.View | authz.ManageSettings | trashPerms}
	e.trashDoc(t, gone)
	if err := e.D.Taxonomy.Delete(ctx, admin, taxonomy.Sender, id); err != nil {
		t.Fatal(err)
	}
	documents := func(perms authz.Perm) int {
		t.Helper()
		p := admin
		p.Perms = perms
		all, err := e.D.newest(ctx, p, "changes", 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return all.lately.Entries[0].Line.Documents
	}
	if with, without := documents(admin.Perms), documents(authz.View|authz.ManageSettings); with != 2 || without != 1 {
		t.Errorf("with the Trash %d, without %d", with, without)
	}
}

func TestPapersOfAThingComeAPageAtATime(t *testing.T) {
	e := newDocsEnv(t)
	var ids []int64
	for i := range thingPapers + 2 {
		ids = append(ids, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1)))
	}
	if _, err := e.D.Store.Bulk(context.Background(), claudeFor(e.Alex, e.AlexCol), api.BulkRequest{IDs: ids, Op: "add_tag", Value: &api.SetRef{Name: "trip"}}, 0); err != nil {
		t.Fatal(err)
	}
	thing := e.detail(t, e.Alex, e.lines(t, e.Alex)[0]).Things[0]
	if len(thing.Documents) != thingPapers || thing.Next == "" {
		t.Fatalf("first page: %d, next %q", len(thing.Documents), thing.Next)
	}
	page := decodeInto[paperPage](t, e.call(e.Alex, "GET", "/api/changes/"+thing.ID+"/papers?after="+thing.Next, nil))
	if len(page.Documents) != 2 || page.Documents[1].ID != ids[len(ids)-1] || page.Next != "" || page.Unseen {
		t.Errorf("second page: %+v", page)
	}
}
