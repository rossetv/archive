package web

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
)

func (e *docsEnv) claudeTrashes(t *testing.T, ids ...int64) {
	t.Helper()
	e.claudeBulk(t, "trash", nil, ids...)
}

// claudeSaid is what the newest of Claude's lines says.
func (e *docsEnv) claudeSaid(t *testing.T, want string) api.ChangeLine {
	t.Helper()
	line := e.claudeLine(t)
	if line.What != want {
		t.Errorf("%q, want %q", line.What, want)
	}
	return line
}

func TestTagsATitleAndTheTrashOfTheSamePapersAreAllUndoneTogether(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)
	other, title := e.other(t), "Gas bill"
	e.claudeBulk(t, "add_tag", &api.SetRef{Name: "travel"}, e.AlexDoc, other)
	e.claudePatch(t, e.AlexDoc, api.PatchRequest{Title: &title})
	e.claudeTrashes(t, e.AlexDoc, other)
	line := e.claudeSaid(t, "Claude moved 2 papers to Trash, and 2 more changes")
	for _, thing := range e.detail(t, e.Alex, line).Things[1:] {
		if thing.Undo != "" || thing.Why != "Now in the Trash" {
			t.Errorf("%s: %q %q", thing.What, thing.Undo, thing.Why)
		}
	}
	e.pressAll(t, 3, 3)
	e.titled(t, e.AlexDoc, alexTitle)
	e.titled(t, other, "Other")
	if n := e.count(t, `SELECT COUNT(*) FROM document_tags`); n != 0 {
		t.Errorf("%d tags left", n)
	}
}

func TestSettingsThatAreNoPartOfAnAttributeAreNotNamedAsOne(t *testing.T) {
	yes, no, rule, was := true, false, "The day it ends.", "The end."
	ask := attributes.AskMe
	here, there := []int64{1}, []int64{2}
	for want, now := range map[string]attrchange.Patch{
		"Turned on ‘Expires’ and changed its rule":      {Rule: &rule, On: &yes},
		"Turned off ‘Expires’ and changed its settings": {On: &no, Unsure: &ask},
		"Changed the rule and collections of ‘Expires’": {Rule: &rule, Collections: &there},
	} {
		old := attrchange.Patch{Rule: &was}
		if now.On != nil {
			was := !*now.On
			old.On = &was
		}
		if now.Unsure != nil {
			was := attributes.Leave
			old.Unsure = &was
		}
		if now.Collections != nil {
			old.Collections = &here
		}
		edit := claudeEntry{batch: "b", attr: &attrchange.Change{Batch: "b", Key: "expires", Name: "Expires", Action: "edit", Old: old, New: now}}
		if got := (&lineFacts{}).sentence([]claudeEntry{edit}); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestWhatCameBackToWhatItWasIsNotSaidToBeChanged(t *testing.T) {
	yes, no, rule, was := true, false, "The day it ends.", "The end."
	save := func(old, now attrchange.Patch) claudeEntry {
		return claudeEntry{batch: "b", attr: &attrchange.Change{Batch: "b", Key: "expires", Name: "Expires", Action: "edit", Old: old, New: now}}
	}
	// Newest first.
	saves := []claudeEntry{
		save(attrchange.Patch{On: &no}, attrchange.Patch{On: &yes}),
		save(attrchange.Patch{Rule: &rule}, attrchange.Patch{Rule: &was}),
		save(attrchange.Patch{Rule: &was}, attrchange.Patch{Rule: &rule}),
	}
	if got := (&lineFacts{}).sentence(saves); got != "Turned on ‘Expires’" {
		t.Errorf("%q", got)
	}
	if got := (&lineFacts{}).sentence(saves[1:]); !strings.Contains(got, "put it back") {
		t.Errorf("%q", got)
	}
}

func TestAThingThatSaysHowManyPapersIsNotCountedAgainAndTwoAreBoth(t *testing.T) {
	e := newDocsEnv(t)
	other, title := e.other(t), "Gas bill"
	e.claudeBulk(t, "add_tag", &api.SetRef{Name: "travel"}, e.AlexDoc, other)
	e.claudePatch(t, other, api.PatchRequest{Title: &title})
	got := e.detail(t, e.Alex, e.claudeLine(t))
	for _, thing := range got.Things {
		if thing.Tally != "" {
			t.Errorf("%s, and again %q", thing.What, thing.Tally)
		}
	}
	if got.Undo == nil || got.Undo.Does != "Puts both back as they were." {
		t.Errorf("%+v", got.Undo)
	}
}

func TestAChangeWhoseSentenceLeavesOutWhatItHeldLeadsToIt(t *testing.T) {
	e := newDocsEnv(t)
	doc := e.other(t)
	see := func(what string, want bool, holds string) {
		t.Helper()
		line := e.claudeSaid(t, what)
		if line.See != want {
			t.Errorf("%s: see %t", what, line.See)
		}
		thing := e.detail(t, e.Alex, line).Things[0]
		if got := fmt.Sprint(thing.Documents[0].Changes); !strings.Contains(got, holds) {
			t.Errorf("%s holds %s", what, got)
		}
		e.exec(t, `DELETE FROM history`)
	}
	note := "Paid in May"
	e.claudePatch(t, doc, api.PatchRequest{Note: &note})
	see("Claude wrote the note of ‘Other’", true, note)
	e.claudePatch(t, doc, api.PatchRequest{AddTags: []api.SetRef{{Name: "car"}, {Name: "home"}}})
	see("Claude changed the tags of ‘Other’", true, "car, home")
	e.claudePatch(t, doc, api.PatchRequest{AddTags: []api.SetRef{{Name: "tax"}}})
	see("Claude added tag ‘tax’ to ‘Other’", false, "tax")
	title := "Annual home insurance renewal schedule"
	e.claudePatch(t, doc, api.PatchRequest{Title: &title})
	see("Claude renamed ‘Other’ to ‘"+title+"’", true, title)
}

func TestAfterAPartWasUndoneTheSentenceSaysWhatStands(t *testing.T) {
	e := newDocsEnv(t)
	other := e.other(t)
	e.claudeBulk(t, "add_tag", &api.SetRef{Name: "travel"}, e.AlexDoc, other)
	e.claudeTrashes(t, e.AlexDoc, other)
	line := e.claudeSaid(t, "Claude moved 2 papers to Trash and changed their tags")
	if err := e.D.Store.Restore(context.Background(), e.principal(t, e.Alex), other); err != nil {
		t.Fatal(err)
	}
	e.claudeSaid(t, "Claude moved ‘"+alexTitle+"’ to Trash, and 1 more change")
	undo := e.detail(t, e.Alex, line).Things[0].Undo
	if code, said := e.press(e.Alex, undo, `{}`); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	line = e.claudeSaid(t, "Claude added tag ‘travel’ to 2 papers")
	if line.Trash || line.TakenBack != 1 || line.Changes != 2 {
		t.Errorf("%+v", line)
	}
	e.pressAll(t, 1, 1)
	e.claudeSaid(t, "Claude moved 2 papers to Trash and changed their tags")
}

func TestOneNameRenamedSeveralTimesIsOneRename(t *testing.T) {
	said := func(changes ...taxonomy.Change) string {
		var out []claudeEntry
		for i, c := range changes {
			out = append(out, madeAt(int64(i), me, fmt.Sprint(i), c))
		}
		return (&lineFacts{}).sentence(out)
	}
	for want, got := range map[string]string{
		"Renamed tag ‘a’ to ‘c’":                    said(renamed("b", "c"), renamed("a", "b")),
		"Renamed 2 tags":                            said(renamed("b", "c"), renamed("x", "y"), renamed("a", "b")),
		"Renamed tag ‘a’ and put it back":           said(renamed("b", "a"), renamed("a", "b")),
		"Deleted tag ‘x’, and 2 more changes":       said(deleted("tag", "x"), renamed("b", "c"), renamed("a", "b")),
		"Renamed tag ‘x’ to ‘y’, and 1 more change": said(renamed("b", "a"), renamed("x", "y"), renamed("a", "b")),
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestPapersThatTwoRenamesMayShareAreNotAdded(t *testing.T) {
	f := &lineFacts{p: authz.Principal{AllCollections: true, Perms: authz.View | authz.Trash}}
	rename := func(from, to string) claudeEntry {
		c := renamed(from, to)
		c.Documents = 20
		return madeAt(0, me, from, c)
	}
	one, two := rename("a", "b"), rename("x", "y")
	if n := len(f.lineDocuments([]claudeEntry{one})); n != 20 {
		t.Errorf("one: %d papers", n)
	}
	if n := len(f.lineDocuments([]claudeEntry{one, two})); n != 0 {
		t.Errorf("two: %d papers", n)
	}
	gone := madeAt(0, me, "gone", deleted("tag", "z"))
	f.listed = map[string][]int64{"gone": {1, 2}}
	if n := len(f.lineDocuments([]claudeEntry{one, gone})); n != 0 {
		t.Errorf("with a delete: %d papers", n)
	}
}

func TestTheTrashSaysWhatElseWasChangedOnItsPapers(t *testing.T) {
	e := newDocsEnv(t)
	other, title := e.other(t), "Gas bill"
	e.claudePatch(t, e.AlexDoc, api.PatchRequest{Title: &title})
	e.claudeTrashes(t, e.AlexDoc)
	e.claudeSaid(t, "Claude moved ‘Gas bill’ to Trash and changed its title")
	e.claudeTrashes(t, other)
	e.claudeSaid(t, "Claude moved 2 papers to Trash, and 1 more change")
}

func TestTheRestIsCountedAsTheSheetCountsIt(t *testing.T) {
	e := newDocsEnv(t)
	var tagged []int64
	for i := range 3 {
		tagged = append(tagged, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1)))
	}
	e.claudeBulk(t, "add_tag", &api.SetRef{Name: "travel"}, tagged...)
	e.claudeTrashes(t, e.AlexDoc)
	line := e.claudeSaid(t, "Claude moved ‘"+alexTitle+"’ to Trash, and 1 more change")
	if got := e.detail(t, e.Alex, line); got.Undo == nil || got.Undo.Of != 2 {
		t.Errorf("%+v", got.Undo)
	}
}

func TestWhatStaysSaysTheTrueReason(t *testing.T) {
	ctx := context.Background()
	stays := func(t *testing.T, e *docsEnv, want string) {
		t.Helper()
		got := e.detail(t, e.Alex, e.claudeLine(t))
		if got.Undo != nil || got.Stays != want || got.Things[0].Why != want {
			t.Errorf("stays %q, %q, want %q", got.Stays, got.Things[0].Why, want)
		}
	}
	among := func(t *testing.T, e *docsEnv, want string) {
		t.Helper()
		title := "Later"
		e.claudePatch(t, e.other(t), api.PatchRequest{Title: &title})
		if got := e.detail(t, e.Alex, e.claudeLine(t)); got.Undo == nil || got.Undo.Can != 1 || !strings.HasSuffix(got.Undo.Does, " stays: "+want+".") {
			t.Errorf("does: %+v, want %q", got.Undo, want)
		}
	}
	t.Run("a paper binned since", func(t *testing.T) {
		e := newDocsEnv(t)
		title := "Gas bill"
		e.claudePatch(t, e.AlexDoc, api.PatchRequest{Title: &title})
		if err := e.D.Store.MoveToTrash(ctx, e.principal(t, e.Alex), e.AlexDoc); err != nil {
			t.Fatal(err)
		}
		stays(t, e, "Now in the Trash")
		among(t, e, "now in the Trash")
	})
	t.Run("a paper taken out of the Trash", func(t *testing.T) {
		e := newDocsEnv(t)
		e.claudeTrashes(t, e.AlexDoc)
		if err := e.D.Store.Restore(ctx, claudeFor(e.Alex, e.AlexCol), e.AlexDoc); err != nil {
			t.Fatal(err)
		}
		e.exec(t, `DELETE FROM history WHERE field = 'trash'`)
		stays(t, e, "Can't be undone")
		among(t, e, "can't be undone")
	})
	t.Run("a folder deleted since", func(t *testing.T) {
		e := newDocsEnv(t)
		e.exec(t, `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)
		e.exec(t, `INSERT INTO collections (id, name) VALUES (90, 'First')`)
		e.exec(t, `UPDATE documents SET collection_id = 90 WHERE id = ?`, e.AlexDoc)
		if _, err := e.D.Store.Bulk(ctx, claudeFor(e.Alex, e.AlexCol, 90), api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "set_collection", Value: &api.SetRef{ID: e.AlexCol}}, 0); err != nil {
			t.Fatal(err)
		}
		e.exec(t, `DELETE FROM collections WHERE id = 90`)
		stays(t, e, "The old folder is deleted")
		among(t, e, "the old folder is deleted")
	})
}

func TestWhatEndedAsItBeganOffersNoUndo(t *testing.T) {
	e := newAttrEnv(t)
	colour := e.rules(t, "Colour")[0]
	was, now := e.rule(t, colour), "Another rule."
	e.claudeSaves(t, colour, attrchange.Patch{Rule: &now})
	e.claudeSaves(t, colour, attrchange.Patch{Rule: &was})
	line := e.claudeSaid(t, "Claude changed ‘Colour’ and put it back")
	got := e.detail(t, e.Alex, line)
	if thing := got.Things[0]; got.Undo != nil || got.Stays != "Already as it was" || thing.Undo != "" || thing.Steps[0].Undo == "" {
		t.Errorf("%+v %q %+v", got.Undo, got.Stays, thing)
	}
}
