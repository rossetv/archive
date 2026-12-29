package web

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/taxonomy"
)

// claudePatch edits a paper as Claude does.
func (e *docsEnv) claudePatch(t *testing.T, doc int64, patch api.PatchRequest) {
	t.Helper()
	if _, _, err := e.D.Store.EditAsOne(context.Background(), claudeFor(e.Alex, e.AlexCol, e.SamCol), doc, patch); err != nil {
		t.Fatal(err)
	}
}

func (e *docsEnv) other(t *testing.T) int64 {
	t.Helper()
	return e.addDoc(t, e.Alex, e.AlexCol, "Other", "application/pdf", strings.Repeat("c", 64))
}

func (e *docsEnv) titled(t *testing.T, doc int64, want string) {
	t.Helper()
	if e.count(t, `SELECT COUNT(*) FROM documents WHERE id = ? AND title = ? AND trashed_at IS NULL`, doc, want) != 1 {
		t.Errorf("paper %d is not %q, out of the Trash", doc, want)
	}
}

// pressAll presses the Undo of Claude's newest line, which is to offer can of the
// things that stand, and gives the message.
func (e *docsEnv) pressAll(t *testing.T, can, of int) string {
	t.Helper()
	got := e.detail(t, e.Alex, e.claudeLine(t))
	if got.Undo == nil || got.Undo.Can != can || got.Undo.Of != of {
		t.Fatalf("offered: %+v %+v", got.Undo, got.Things)
	}
	code, said := e.press(e.Alex, got.Undo.At, fmt.Sprintf(`{"can":%d}`, can))
	if code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	return said
}

func TestAPaperRenamedAndThenTrashedGetsItsNameBackToo(t *testing.T) {
	e := newDocsEnv(t)
	title := "Gas bill"
	e.claudePatch(t, e.AlexDoc, api.PatchRequest{Title: &title})
	if err := e.D.Store.MoveToTrash(context.Background(), claudeFor(e.Alex, e.AlexCol), e.AlexDoc); err != nil {
		t.Fatal(err)
	}
	e.pressAll(t, 1, 1)
	e.titled(t, e.AlexDoc, alexTitle)
}

func TestPapersPutBackByHandAreNotCountedAgain(t *testing.T) {
	e := newDocsEnv(t)
	ids := []int64{e.AlexDoc}
	for i := range 3 {
		ids = append(ids, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1)))
	}
	e.claudeBulk(t, "trash", nil, ids...)
	p := e.principal(t, e.Alex)
	if err := e.D.Store.Restore(context.Background(), p, ids[1]); err != nil {
		t.Fatal(err)
	}
	if got := e.detail(t, e.Alex, e.claudeLine(t)); got.Undo == nil || got.Undo.Does != "Brings all 3 papers back from Trash." {
		t.Errorf("does: %+v", got.Undo)
	}
}

func TestAPaperPutBackInPartIsNotSaidToStayAsItIs(t *testing.T) {
	e := newDocsEnv(t)
	other := e.other(t)
	title, note, mine := "Gas bill", "paid", "owed"
	e.claudePatch(t, e.AlexDoc, api.PatchRequest{Title: &title, Note: &note})
	e.claudePatch(t, other, api.PatchRequest{Title: &title})
	if rec := e.json(e.Alex, "PATCH", docPath(e.AlexDoc, ""), api.PatchRequest{Note: &mine}); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if said := e.pressAll(t, 2, 2); !strings.Contains(said, `"Took back all 2 changes. 1 paper was changed since and comes back only in part"`) {
		t.Error(said)
	}
	e.titled(t, e.AlexDoc, alexTitle)
}

func TestAChangeWithADetailTurnedOffSinceStaysAndTheRestGoes(t *testing.T) {
	e := newAttrEnv(t)
	colour := e.rules(t, "Colour")[0]
	other := e.other(t)
	title, red, off := "Gas bill", "red", false
	e.claudePatch(t, e.AlexDoc, api.PatchRequest{Title: &title, Attributes: map[string]api.AttributeChange{colour: {Text: &red}}})
	turnOff := func(on bool) {
		t.Helper()
		if _, err := e.D.Attributes.Edit(context.Background(), e.principal(t, e.Alex), colour, attrchange.Patch{On: &on}); err != nil {
			t.Fatal(err)
		}
	}
	turnOff(off)
	alone := e.claudeLine(t)
	if thing := e.detail(t, e.Alex, alone).Things[0]; alone.Undo != "" || thing.Undo != "" || thing.Why != "One of its attributes is off" {
		t.Errorf("alone: %q %+v", alone.Undo, thing)
	}
	turnOff(true)
	e.claudePatch(t, other, api.PatchRequest{Title: &title})
	turnOff(off)
	if got := e.detail(t, e.Alex, e.claudeLine(t)); got.Undo == nil || !strings.HasSuffix(got.Undo.Does, " stays: one of its attributes is off.") {
		t.Errorf("does: %+v", got.Undo)
	}
	e.pressAll(t, 1, 2)
	e.titled(t, other, "Other")
	e.titled(t, e.AlexDoc, title)
}

func TestAPaperWhoseFirstFolderIsGoneStaysAndTheRestGoes(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	other := e.other(t)
	e.exec(t, `INSERT INTO collections (id, name) VALUES (90, 'First'), (91, 'Last')`)
	e.exec(t, `INSERT INTO group_collections (group_id, collection_id) SELECT g.id, c.value FROM groups g, json_each('[90,91]') c WHERE g.name = 'Alex group'`)
	e.exec(t, `UPDATE documents SET collection_id = 90 WHERE id = ?`, e.AlexDoc)
	claude := claudeFor(e.Alex, e.AlexCol, 90, 91)
	for _, to := range []int64{e.AlexCol, 91} {
		if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "set_collection", Value: &api.SetRef{ID: to}}, 0); err != nil {
			t.Fatal(err)
		}
	}
	title := "Gas bill"
	e.claudePatch(t, other, api.PatchRequest{Title: &title})
	e.exec(t, `DELETE FROM collections WHERE id = 90`)
	e.pressAll(t, 1, 2)
	e.titled(t, other, "Other")
	if e.count(t, `SELECT collection_id FROM documents WHERE id = ?`, e.AlexDoc) != 91 {
		t.Error("the paper was moved half way")
	}
}

func TestAnAttributeOfALineThatComesBackOffIsSaidToBeOff(t *testing.T) {
	e := newAttrEnv(t)
	keys := e.rules(t, "Colour", "Size")
	for _, key := range keys {
		if err := e.D.Attributes.Delete(context.Background(), e.claudeAdmin(), key, true); err != nil {
			t.Fatal(err)
		}
	}
	for i := 'A'; e.json(e.Alex, "POST", "/api/attributes", api.NewAttributeRequest{Name: "Filler " + string(i), Kind: "text", Rule: "Any."}).Code == 200; i++ {
	}
	said := e.pressAll(t, 2, 2)
	for _, name := range []string{"Colour", "Size"} {
		if !strings.Contains(said, "‘"+name+"’ is turned off: 12 attributes are on already") {
			t.Errorf("%s: %s", name, said)
		}
	}
}

func TestAPaperThatSeveralChangesLeaveIsCountedOnce(t *testing.T) {
	e := newAttrEnv(t)
	ctx := context.Background()
	set := func(name string) {
		t.Helper()
		e.ok(t, 200, "PATCH", docPath(e.AlexDoc, ""), fmt.Sprintf(`{"sender":{"name":%q},"type":{"name":%q}}`, name, name))
	}
	set("Acme")
	for kind, table := range map[string]string{taxonomy.Sender: "senders", taxonomy.Type: "types"} {
		if err := e.D.Taxonomy.Delete(ctx, e.claudeAdmin(), kind, int64(e.count(t, `SELECT id FROM `+table+` WHERE name = 'Acme'`))); err != nil {
			t.Fatal(err)
		}
	}
	set("Zenith")
	if said := e.pressAll(t, 2, 2); !strings.Contains(said, ". 1 paper was changed since and stays as it is") {
		t.Error(said)
	}
}

func TestTheSavesOfAThingSavedAgainSinceAreToBeLookedAtAgain(t *testing.T) {
	e := newAttrEnv(t)
	key := e.rules(t, "Colour")[0]
	e.reword(t, key, "One.")
	e.reword(t, key, "Two.")
	undo := e.detail(t, e.Alex, e.lines(t, e.Alex)[0]).Things[0].Undo
	e.reword(t, key, "Three.")
	if code, said := e.press(e.Alex, undo, ""); code != 409 || !strings.Contains(said, movedWords) {
		t.Errorf("%d %s", code, said)
	}
	if rule := e.rule(t, key); rule != "Three." {
		t.Errorf("rule %q", rule)
	}
}

// Whoever deletes a name may bring it back, though its only paper is gone since.
func TestANameWhoseOnlyPaperIsGoneComesBackForWhoDeletedIt(t *testing.T) {
	e := newAttrEnv(t)
	ctx := context.Background()
	other := e.other(t)
	for doc, tag := range map[int64]string{e.AlexDoc: "school", other: "home"} {
		e.ok(t, 200, "PATCH", docPath(doc, ""), fmt.Sprintf(`{"add_tags":[{"name":%q}]}`, tag))
	}
	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
	claude := claudeFor(e.Alex, e.AlexCol)
	for _, tag := range []string{"school", "home"} {
		if err := e.D.Taxonomy.Delete(ctx, claude, taxonomy.Tag, int64(e.count(t, `SELECT id FROM tags WHERE name = ?`, tag))); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(t, `DELETE FROM documents WHERE id = ?`, other)
	e.pressAll(t, 2, 2)
	if n := e.count(t, `SELECT COUNT(*) FROM tags WHERE name IN ('school', 'home')`); n != 2 {
		t.Errorf("%d tags came back", n)
	}
}

func TestTheLineOfAReprocessingHasNoUndoOfItsOwn(t *testing.T) {
	e := newReprocessEnv(t)
	run := e.press(t, "Money: amounts in words")
	e.wrote(t, run.ID, e.AlexDoc)
	at := fmt.Sprintf("/api/changes/r%d/r%d", run.ID, run.ID)
	e.ok(t, 200, "GET", at, "")
	e.ok(t, 404, "POST", at+"/undo", `{"can":1}`)
	e.ok(t, 404, "POST", fmt.Sprintf("/api/changes/r%d/undo?all", run.ID), "")
}

func TestAChangeAloneThatCannotBeUndoneLeadsToTheReason(t *testing.T) {
	e := newAttrEnv(t)
	key := e.rules(t, "Colour")[0]
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"on":false}`)
	line := e.lines(t, e.Alex)[0]
	if line.See || line.Undo == "" {
		t.Fatalf("while it can: %+v", line)
	}
	e.exec(t, `UPDATE attribute_changes SET at = at - 40 * 86400`)
	line = e.lines(t, e.Alex)[0]
	if why := e.detail(t, e.Alex, line).Stays; !line.See || line.Undo != "" || why != "Older than 30 days" {
		t.Errorf("see %t, undo %q, why %q", line.See, line.Undo, why)
	}
}

func TestPapersThatStayAreNotPromised(t *testing.T) {
	e := newDocsEnv(t)
	var ids []int64
	for i := range 4 {
		ids = append(ids, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprint("Bill ", i), "application/pdf", fmt.Sprintf("%064d", i+1)))
	}
	e.claudeBulk(t, "trash", nil, ids[:3]...)
	// Trashed again since.
	e.exec(t, `UPDATE documents SET trashed_at = trashed_at + 60 WHERE id = ?`, ids[0])
	promised := func(want string) {
		t.Helper()
		if got := e.detail(t, e.Alex, e.claudeLine(t)); got.Undo == nil || got.Undo.Does != want {
			t.Errorf("%+v, want %q", got.Undo, want)
		}
	}
	promised("Brings both papers back from Trash. 1 paper was changed since and stays as it is.")
	e.claudeBulk(t, "trash", nil, ids[3])
	promised("Brings all 3 papers back from Trash. 1 paper was changed since and stays as it is.")
	if said := e.pressAll(t, 2, 2); !strings.Contains(said, `"Brought back 3 papers from Trash. 1 paper was changed since and stays as it is"`) {
		t.Error(said)
	}
}

func TestAMergeGoesWithTheLaterDeletingOfAValueOfWhatItWentInto(t *testing.T) {
	e := newAttrEnv(t)
	ctx, claude := context.Background(), e.claudeAdmin()
	key := map[string]string{}
	for _, name := range []string{"Alpha", "Beta"} {
		e.ok(t, 200, "POST", "/api/attributes", fmt.Sprintf(`{"name":%q,"kind":"one","rule":"Any."}`, name))
		var k string
		if err := e.DB.R.QueryRowContext(ctx, `SELECT key FROM attributes WHERE name = ?`, name).Scan(&k); err != nil {
			t.Fatal(err)
		}
		key[name] = k
	}
	value := e.valueOf(t, key["Beta"], "Chess")
	if _, err := e.D.Attributes.Merge(ctx, claude, key["Alpha"], key["Beta"]); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Taxonomy.Delete(ctx, claude, key["Beta"], value); err != nil {
		t.Fatal(err)
	}
	e.pressAll(t, 2, 2)
	e.named(t, key["Alpha"], "Alpha")
}

func TestWhatOnlyWaitsForAnAttributeOrANameSaysSo(t *testing.T) {
	e := newAttrEnv(t)
	ctx, claude := context.Background(), e.claudeAdmin()
	e.ok(t, 200, "POST", "/api/attributes", `{"name":"Club","kind":"one","rule":"The club."}`)
	var club string
	if err := e.DB.R.QueryRowContext(ctx, `SELECT key FROM attributes WHERE name = 'Club'`).Scan(&club); err != nil {
		t.Fatal(err)
	}
	chess := e.valueOf(t, club, "Chess")
	rename := func(id int64, to string) {
		t.Helper()
		if _, _, err := e.D.Taxonomy.Rename(ctx, claude, club, id, to); err != nil {
			t.Fatal(err)
		}
	}
	stays := func(want string) {
		t.Helper()
		if got := e.detail(t, e.Alex, e.claudeLine(t)); got.Undo != nil || got.Stays != want || got.Things[0].Why != want {
			t.Errorf("stays %q, %q, want %q", got.Stays, got.Things[0].Why, want)
		}
	}
	rename(chess, "Chess club")
	e.exec(t, `DELETE FROM attribute_aliases WHERE name = 'Chess'`)
	other := e.valueOf(t, club, "Chess")
	stays("The old name is taken")
	// Who may not see the value that has the name is not told of it.
	e.exec(t, `UPDATE documents SET collection_id = ? WHERE id = ?`, e.SamCol, e.AlexDoc)
	e.exec(t, `DELETE FROM document_values WHERE value_id = ?`, other)
	mine := e.other(t)
	e.exec(t, `INSERT INTO document_values (document_id, attribute_id, value_id, one) SELECT ?, id, ?, 1 FROM attributes WHERE key = ?`, mine, chess, club)
	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
	stays("Can't be undone")
	e.exec(t, `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)
	e.ok(t, 204, "DELETE", "/api/attributes/"+club+"?confirm=1", "")
	stays("Its attribute is deleted")
}

func TestTheUndoOfAnAddIsKeptOutOfTheNextDeletes(t *testing.T) {
	e := newAttrEnv(t)
	size := e.rules(t, "Size")[0]
	e.add(t, "Colour", "text")
	e.ok(t, 200, "POST", e.lines(t, e.Alex)[0].Undo, "")
	e.ok(t, 204, "DELETE", "/api/attributes/"+size+"?confirm=1", "")
	if line := e.lines(t, e.Alex)[0]; line.What != "Deleted the attribute ‘Size’" || line.Changes != 1 {
		t.Errorf("%d changes: %s", line.Changes, line.What)
	}
}
