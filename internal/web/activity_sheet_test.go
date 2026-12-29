package web

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
)

func (e *docsEnv) claudeBulk(t *testing.T, op string, value *api.SetRef, ids ...int64) {
	t.Helper()
	if _, err := e.D.Store.Bulk(context.Background(), claudeFor(e.Alex, e.AlexCol), api.BulkRequest{IDs: ids, Op: op, Value: value}, 0); err != nil {
		t.Fatal(err)
	}
}

func TestAPaperTakenBackOutOfTheTrashIsSaidToBeOut(t *testing.T) {
	e := newDocsEnv(t)
	e.claudeBulk(t, "trash", nil, e.AlexDoc)
	if err := e.D.Store.Restore(context.Background(), claudeFor(e.Alex, e.AlexCol), e.AlexDoc); err != nil {
		t.Fatal(err)
	}
	line := e.lines(t, e.Alex)[0]
	thing := e.detail(t, e.Alex, line).Things[0]
	if line.What != "Claude took ‘Alex private energy bill’ out of the Trash" || line.Trash || thing.Why == "Not yours to change" {
		t.Errorf("%q, trash %t, why %q", line.What, line.Trash, thing.Why)
	}
}

func TestPapersComingBackFromTheTrashAreAllCounted(t *testing.T) {
	e := newDocsEnv(t)
	var ids []int64
	for i := range thingPapers + 2 {
		ids = append(ids, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1)))
	}
	e.claudeBulk(t, "trash", nil, ids...)
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	if got.Undo == nil || got.Undo.Does != "Brings all 52 papers back from Trash." {
		t.Errorf("does: %+v", got.Undo)
	}
}

func TestAPaperRetitledTrashIsNotBroughtBackFromIt(t *testing.T) {
	e := newDocsEnv(t)
	to := "Trash"
	if _, _, err := e.D.Store.EditAsOne(context.Background(), claudeFor(e.Alex, e.AlexCol), e.AlexDoc, api.PatchRequest{Title: &to}); err != nil {
		t.Fatal(err)
	}
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	if got.Undo == nil || strings.Contains(got.Undo.Does, "from Trash") {
		t.Errorf("does: %+v", got.Undo)
	}
}

func TestNotesAreClearedOnlyWhereAllOfThemAre(t *testing.T) {
	f := &lineFacts{papers: map[string][]paperEntry{}}
	var changes []claudeEntry
	for i, now := range []string{`""`, `"Paid"`, `"Due"`} {
		row := fmt.Sprint(i)
		f.papers[row] = []paperEntry{{id: int64(i), doc: int64(i), field: "note", old: sql.NullString{String: `"Old"`, Valid: true}, new: sql.NullString{String: now, Valid: true}}}
		changes = append(changes, claudeEntry{batch: row})
	}
	if got := f.sentence(changes); got != "Rewrote the notes of 3 papers" {
		t.Errorf("%q", got)
	}
}

func TestAnAttributeSwitchedOffSinceHidesNoPapers(t *testing.T) {
	e := newDocsEnv(t)
	other := e.addDoc(t, e.Alex, e.AlexCol, "Other", "application/pdf", strings.Repeat("c", 64))
	e.claudeBulk(t, "add_tag", &api.SetRef{Name: "trip"}, e.AlexDoc, other)
	e.exec(t, `UPDATE history SET field = ? WHERE document_id = ?`, attributes.HistoryField("expires"), other)
	thing := e.detail(t, e.Alex, e.lines(t, e.Alex)[0]).Things[0]
	if len(thing.Documents) != 1 || thing.Unseen {
		t.Errorf("%d papers, unseen %t", len(thing.Documents), thing.Unseen)
	}
}

func TestSavesWithoutTwoSidesToShowAreToldInWords(t *testing.T) {
	e := newAttrEnv(t)
	key := e.rules(t, "Colour")[0]
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"on":false}`)
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"on":true}`)
	var said []string
	for _, step := range e.detail(t, e.Alex, e.lines(t, e.Alex)[0]).Things[0].Steps {
		said = append(said, step.Now)
	}
	slices.Sort(said)
	if want := []string{"Turned off ‘Colour’", "Turned on ‘Colour’"}; !slices.Equal(said, want) {
		t.Errorf("%q", said)
	}
}

func TestAnOlderRecordWithoutTheFoldersShowsNoBefore(t *testing.T) {
	e := newAttrEnv(t)
	key := e.rules(t, "Colour")[0]
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, fmt.Sprintf(`{"everywhere":false,"collections":[%d]}`, e.AlexCol))
	e.exec(t, `UPDATE attribute_changes SET at = at - 3 * 86400`)
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"everywhere":true}`)
	e.exec(t, `UPDATE attribute_changes SET old = json_remove(old, '$.collections'), new = json_remove(new, '$.collections')
		WHERE id = (SELECT MAX(id) FROM attribute_changes)`)
	thing := e.detail(t, e.Alex, e.lines(t, e.Alex)[0]).Things[0]
	if thing.Was != "" || thing.Now != "" {
		t.Errorf("was %q, now %q", thing.Was, thing.Now)
	}
}

func TestWhoSeesSomeFoldersIsOfferedNoUndoOfAnAddedAttribute(t *testing.T) {
	e := newAttrEnv(t)
	e.add(t, "Colour", "text")
	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
	line := e.lines(t, e.Alex)[0]
	got := e.detail(t, e.Alex, line)
	if line.Undo != "" || got.Undo != nil || got.Things[0].Why != "Not yours to change" || got.Things[0].Deletes {
		t.Errorf("%q %+v %+v", line.Undo, got.Undo, got.Things)
	}
}

func TestALineTooOldInPartOfItsSavesOffersNoUndo(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.reword(t, key, "Its main colour.")
	e.reword(t, key, "Its colour.")
	// One save an hour too old to be undone, the other an hour short of that.
	e.exec(t, `UPDATE attribute_changes SET at = at - 40 * 86400 WHERE action = 'add'`)
	e.exec(t, `UPDATE attribute_changes SET at = at - 30 * 86400 + 3600 WHERE action = 'edit'`)
	e.exec(t, `UPDATE attribute_changes SET at = at - 7200 WHERE id = (SELECT MIN(id) FROM attribute_changes WHERE action = 'edit')`)
	line := e.lines(t, e.Alex)[0]
	got := e.detail(t, e.Alex, line)
	if line.Changes != 2 || got.Undo != nil || got.Stays != "Older than 30 days" {
		t.Errorf("line of %d, sheet %+v, stays %q", line.Changes, got.Undo, got.Stays)
	}
}

func TestTheSheetSpeaksOfAQuestionOnlyWhereOneWillCome(t *testing.T) {
	// No paper holds a value.
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.reword(t, key, "Its main colour.")
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	if got.Undo == nil || !strings.HasSuffix(got.Undo.Does, " The attribute ‘Colour’ goes.") {
		t.Fatalf("does: %+v", got.Undo)
	}
	if code, said := e.press(e.Alex, got.Undo.At, `{"can":2}`); code != 200 {
		t.Errorf("%d %s", code, said)
	}

	// The only value is one the line itself put there, and takes back first.
	e = newAttrEnv(t)
	claude := claudeFor(e.Alex, e.AlexCol)
	claude.AllCollections = true
	ctx := context.Background()
	added, err := e.D.Attributes.Add(ctx, claude, attrchange.New{Name: "Colour", Kind: attributes.Text, Rule: "Its colour."})
	if err != nil {
		t.Fatal(err)
	}
	red := "red"
	if _, _, err := e.D.Store.EditAsOne(ctx, claude, e.AlexDoc, api.PatchRequest{Attributes: map[string]api.AttributeChange{added.Key: {Text: &red}}}); err != nil {
		t.Fatal(err)
	}
	got = e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	if got.Undo == nil || got.Undo.Can != 2 || !strings.HasSuffix(got.Undo.Does, " The attribute ‘Colour’ goes.") {
		t.Fatalf("does: %+v", got.Undo)
	}
	if code, said := e.press(e.Alex, got.Undo.At, `{"can":2}`); code != 200 {
		t.Errorf("%d %s", code, said)
	}
}
