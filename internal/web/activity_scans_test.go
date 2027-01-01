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
)

// archive stands for the system principal, which this package may not mint.
var archive = authz.Principal{AllCollections: true, Perms: authz.View | authz.Edit | authz.Trash}

// chooseScan makes Archive keep the new of two scans, the older filed as title,
// and gives the two papers and the entry of the choice on the kept one.
func (e *docsEnv) chooseScan(t *testing.T, pair, at int64, title string) (old, neu, entry int64) {
	t.Helper()
	add := func(what string) int64 {
		return e.addDoc(t, e.Alex, e.AlexCol, title, "application/pdf", fmt.Sprintf("%064s", fmt.Sprint(what, pair)))
	}
	old, neu = add("old"), add("new")
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'copy', held = 1 WHERE id = ?`, neu)
	e.exec(t, `INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, look, created_at) VALUES (?1, ?2, ?3, ?3, 'open', '{}', 1)`, pair, old, neu)
	if _, err := e.D.Store.KeepScan(context.Background(), archive, pair, "new"); err != nil {
		t.Fatal(err)
	}
	if err := e.DB.R.QueryRow(`SELECT id FROM history WHERE field = 'copy' AND document_id = ?`, neu).Scan(&entry); err != nil {
		t.Fatalf("no choice was made: %v", err)
	}
	e.exec(t, `UPDATE history SET at = ? WHERE field = 'copy' AND document_id IN (?, ?)`, at, old, neu)
	return old, neu, entry
}

const choiceWords = "Kept one of two scans of ‘Acme Energy contract’"

func TestAChoiceOfScanIsALineWhoseUndoBringsTheOtherBack(t *testing.T) {
	for _, route := range []string{"history", "changes"} {
		t.Run(route, func(t *testing.T) {
			e := newDocsEnv(t)
			old, neu, entry := e.chooseScan(t, 7, deskNoon, "Acme Energy contract")
			lines := e.lines(t, e.Alex)
			if len(lines) != 1 {
				t.Fatalf("lines %+v", lines)
			}
			l, undo := lines[0], fmt.Sprintf("/api/history/%d/undo", entry)
			if l.What != choiceWords || l.Who != "Archive" || l.Maker != 0 || l.Claude || l.Undo != undo || l.Documents != 1 || l.Scan != neu {
				t.Errorf("line %+v", l)
			}
			if got := e.activityAnswer(t, e.Alex, "").Changed; len(got) != 1 || got[0].ID != l.ID {
				t.Errorf("desk %+v", got)
			}
			sheet := e.detail(t, e.Alex, l)
			if sheet.Undo == nil || sheet.Undo.Can != 1 || len(sheet.Things) != 1 || len(sheet.Things[0].Documents) != 1 ||
				sheet.Things[0].Documents[0].ID != neu || sheet.Things[0].Documents[0].Changes == nil {
				t.Errorf("sheet %+v", sheet)
			}
			if rec := e.call(e.Alex, "GET", "/api/changes/"+l.ID+"/papers", nil); rec.Code != http.StatusOK {
				t.Errorf("papers: %d %s", rec.Code, rec.Body)
			}
			at := undo
			body := ""
			if route == "changes" {
				at, body = "/api/changes/"+l.ID+"/"+l.First+"/undo", `{"can":1}`
			}
			if code, out := e.send(e.Alex, "POST", at, body); code != http.StatusOK {
				t.Fatalf("undo: %d %s", code, out)
			}
			if n := e.count(t, `SELECT COUNT(*) FROM documents WHERE id IN (?, ?) AND trashed_at IS NULL`, old, neu); n != 2 {
				t.Errorf("%d of the two are out of the Trash", n)
			}
			if got := e.lines(t, e.Alex); len(got) != 1 || !got[0].Undone || got[0].Undo != "" || got[0].What != choiceWords {
				t.Errorf("after undo %+v", got)
			}
		})
	}
}

func TestAChoiceOfScanThatCannotBeUndoneOffersNoUndo(t *testing.T) {
	e := newDocsEnv(t)
	_, neu, entry := e.chooseScan(t, 7, deskNoon, "Acme Energy contract")
	viewerOfTrash := e.Robin
	e.exec(t, `UPDATE groups SET perms = perms & ~? WHERE name = 'Robin group'`, int64(authz.Edit))
	line := func(user int64, why string) {
		t.Helper()
		lines := e.lines(t, user)
		if len(lines) != 1 || lines[0].Undo != "" {
			t.Fatalf("lines %+v", lines)
		}
		if sheet := e.detail(t, user, lines[0]); sheet.Undo != nil || sheet.Stays != why {
			t.Errorf("sheet %+v %q, want %q", sheet.Undo, sheet.Stays, why)
		}
	}
	line(viewerOfTrash, whyOther)
	if code, out := e.send(viewerOfTrash, "POST", fmt.Sprintf("/api/history/%d/undo", entry), ""); code != http.StatusForbidden {
		t.Errorf("undo without the right to answer: %d %s", code, out)
	}
	e.trashDoc(t, neu)
	line(e.Alex, whyTrash)
}

func TestAChoiceOfScanIsNotShownToWhoMayNotSeeBothScans(t *testing.T) {
	e := newDocsEnv(t)
	old, neu, entry := e.chooseScan(t, 7, deskNoon, "Acme Energy contract")
	l := e.lines(t, e.Alex)[0]
	hidden := func(name string, user int64) {
		t.Helper()
		got := e.activityAnswer(t, user, "?show=changes")
		if len(got.Lately.Entries) != 0 || len(got.Changed) != 0 {
			t.Errorf("%s: %+v %+v", name, got.Lately.Entries, got.Changed)
		}
		for _, path := range []string{"/" + l.First, "/papers"} {
			if code := e.call(user, "GET", "/api/changes/"+l.ID+path, nil).Code; code != http.StatusNotFound {
				t.Errorf("%s: %s answers %d", name, path, code)
			}
		}
		if code, out := e.send(user, "POST", "/api/changes/"+l.ID+"/"+l.First+"/undo", `{"can":1}`); code != http.StatusNotFound {
			t.Errorf("%s: line undo %d %s", name, code, out)
		}
		if code, out := e.send(user, "POST", fmt.Sprintf("/api/history/%d/undo", entry), ""); code != http.StatusNotFound && code != http.StatusForbidden {
			t.Errorf("%s: undo %d %s", name, code, out)
		}
	}
	hidden("no right to see the Trash", e.viewer(t))
	for name, doc := range map[string]int64{"the dropped scan is elsewhere": old, "the kept scan is elsewhere": neu} {
		e.exec(t, `UPDATE documents SET collection_id = ? WHERE id = ?`, e.SamCol, doc)
		hidden(name, e.Robin)
		e.exec(t, `UPDATE documents SET collection_id = ? WHERE id = ?`, e.AlexCol, doc)
	}
	if got := e.lines(t, e.Robin); len(got) != 1 {
		t.Errorf("who sees both: %+v", got)
	}
}

func TestChoicesOfScansAreLinesOfTheirOwnInTheirPlaceInTime(t *testing.T) {
	e := newDocsEnv(t)
	e.claudeEdit(t, e.AlexDoc, e.Alex, deskNoon, "later")
	e.chooseScan(t, 7, deskNoon-1, "Acme Energy contract")
	e.chooseScan(t, 8, deskNoon-2, "Borealis Grid bill")
	e.claudeEdit(t, e.AlexDoc, e.Alex, deskNoon-3, "earlier")
	whats := func(l api.Lately) (out []string) {
		for _, x := range l.Entries {
			_, title, _ := strings.Cut(x.Line.What, "‘")
			out = append(out, strings.TrimSuffix(title, "’"))
		}
		return out
	}
	all := e.latelyAnswer(t, e.Alex, "?show=changes")
	if len(all.Entries) != 4 || all.More || !all.Changes {
		t.Fatalf("%+v", all)
	}
	if got := whats(all)[1:3]; !slices.Equal(got, []string{"Acme Energy contract", "Borealis Grid bill"}) {
		t.Errorf("order %q", whats(all))
	}
	two := e.latelyAnswer(t, e.Alex, "?show=changes&count=2")
	if !two.More || !slices.Equal(whats(two), whats(all)[:2]) {
		t.Errorf("more=%t %q", two.More, whats(two))
	}
}

func TestWhoMayOnlySeeIsToldThatThereAreChangesOnceAChoiceShows(t *testing.T) {
	e := newDocsEnv(t)
	_, _, entry := e.chooseScan(t, 7, deskNoon, "Acme Energy contract")
	viewer := e.viewer(t)
	if e.latelyAnswer(t, viewer, "").Changes {
		t.Error("changes, with none to show")
	}
	// Undone, both scans are out of the Trash.
	if code, out := e.send(e.Alex, "POST", fmt.Sprintf("/api/history/%d/undo", entry), ""); code != http.StatusOK {
		t.Fatalf("undo: %d %s", code, out)
	}
	if got := e.latelyAnswer(t, viewer, ""); !got.Changes {
		t.Errorf("%+v", got)
	}
}

func TestTheAnswerOfARemovedPersonIsNoChoiceOfArchives(t *testing.T) {
	e := newDocsEnv(t)
	e.secondScan(t)
	if code, out := e.answerPair(e.Alex, 7, "new"); code != http.StatusOK {
		t.Fatalf("answer: %d %s", code, out)
	}
	e.exec(t, `UPDATE history SET user_id = NULL, user_gone = 1 WHERE field = 'copy'`)
	if got := e.lines(t, e.Alex); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

func TestAScanArchiveDroppedLeadsWhoeverAddedItToTheKeptOneOnlyWhereTheySeeIt(t *testing.T) {
	e := newDocsEnv(t)
	old, neu, _ := e.chooseScan(t, 7, deskNoon, "Acme Energy contract")
	// Without the right to see the Trash the paper itself is not shown.
	e.exec(t, `UPDATE groups SET perms = perms & ~? WHERE name = 'Robin group'`, int64(authz.Trash|authz.Restore|authz.EmptyTrash))
	// chooseScan dates its entries, and a choice is Archive’s where its entry is of the time of the move.
	e.exec(t, `UPDATE documents SET owner_id = ?, trashed_at = ? WHERE id = ?`, e.Robin, deskNoon, old)
	ask := func(id int64) api.KeptScan {
		rec := e.call(e.Robin, "GET", docPath(id, "/kept"), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("kept: %d %s", rec.Code, rec.Body)
		}
		return decodeInto[api.KeptScan](t, rec)
	}
	if got := ask(old); got != (api.KeptScan{Kept: neu}) {
		t.Fatalf("own dropped scan: %+v", got)
	}
	if got := ask(neu); got != (api.KeptScan{}) {
		t.Errorf("a paper that was not dropped: %+v", got)
	}
	e.exec(t, `UPDATE documents SET owner_id = ?, collection_id = ? WHERE id = ?`, e.Sam, e.SamCol, neu)
	if got := ask(old); got != (api.KeptScan{}) {
		t.Errorf("kept scan out of sight: %+v", got)
	}
	e.exec(t, `UPDATE documents SET owner_id = ?, collection_id = ? WHERE id = ?`, e.Alex, e.AlexCol, neu)
	if got := ask(old); got.Kept != neu {
		t.Fatalf("kept scan back in sight: %+v", got)
	}
	e.trashDoc(t, neu)
	if got := ask(old); got != (api.KeptScan{}) {
		t.Errorf("kept scan in the Trash: %+v", got)
	}
	e.exec(t, `UPDATE documents SET trashed_at = NULL WHERE id = ?`, neu)
	e.exec(t, `UPDATE documents SET owner_id = ? WHERE id = ?`, e.Alex, old)
	if got := ask(old); got != (api.KeptScan{}) {
		t.Errorf("somebody else's dropped scan: %+v", got)
	}
}
