package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// press posts an undo as user and gives the status and what was said.
func (e *docsEnv) press(user int64, address, body string) (int, string) {
	rec := e.call(user, "POST", address, strings.NewReader(body))
	return rec.Code, rec.Body.String()
}

func (e *attrEnv) rule(t *testing.T, key string) (rule string) {
	t.Helper()
	if err := e.DB.R.QueryRowContext(context.Background(), `SELECT rule FROM attributes WHERE key = ?`, key).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	return rule
}

func (e *attrEnv) reword(t *testing.T, key, rule string) {
	t.Helper()
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, fmt.Sprintf(`{"rule":%q}`, rule))
}

// rules adds attributes long enough ago that what is done to them next makes a
// line of its own.
func (e *attrEnv) rules(t *testing.T, names ...string) (keys []string) {
	t.Helper()
	for _, name := range names {
		keys = append(keys, e.add(t, name, "text"))
	}
	e.exec(t, `UPDATE attribute_changes SET at = at - 7 * 86400`)
	return keys
}

func (e *attrEnv) undone(t *testing.T) (changes, records int) {
	t.Helper()
	return e.count(t, `SELECT COUNT(*) FROM attribute_changes WHERE undone_at IS NOT NULL`),
		e.count(t, `SELECT COUNT(*) FROM attribute_changes WHERE action = 'undo'`)
}

func TestARuleSavedManyTimesIsPutBackAtOnce(t *testing.T) {
	for _, whole := range []bool{true, false} {
		e := newAttrEnv(t)
		key := e.rules(t, "Colour")[0]
		for i := range 28 {
			e.reword(t, key, fmt.Sprintf("Colour, take %d.", i))
		}
		line := e.lines(t, e.Alex)[0]
		address := "/api/changes/" + line.ID + "/" + line.First + "/undo"
		got := e.detail(t, e.Alex, line)
		if got.Undo == nil || got.Undo.At != address || got.Undo.Can != 1 ||
			got.Things[0].Undo != "/api/changes/"+line.ID+"/undo?all" {
			t.Fatalf("offered: %+v %q", got.Undo, got.Things[0].Undo)
		}
		body := `{"can":1}`
		if !whole {
			address, body = got.Things[0].Undo, ""
		}
		code, said := e.press(e.Alex, address, body)
		if code != 200 || said != `{"message":"Put the rule of ‘Colour’ back as it was"}`+"\n" {
			t.Fatalf("whole %t: %d %s", whole, code, said)
		}
		if rule := e.rule(t, key); rule != "The Colour of it." {
			t.Errorf("whole %t: rule %q", whole, rule)
		}
		if changes, records := e.undone(t); changes != 28 || records != 1 {
			t.Errorf("whole %t: %d saves undone by %d records", whole, changes, records)
		}
		if after := e.lines(t, e.Alex)[0]; !after.Undone {
			t.Errorf("whole %t: after: %+v", whole, after)
		}
	}
}

func TestALineIsUndoneAsFarAsItCanBeAndSaysWhatStays(t *testing.T) {
	e := newAttrEnv(t)
	keys := e.rules(t, "One", "Two", "Three", "Four", "Five")
	for _, key := range keys {
		e.reword(t, key, "New.")
	}
	e.exec(t, `UPDATE attribute_changes SET at = at - 2 * 86400 WHERE action = 'edit'`)
	e.reword(t, keys[2], "Newer.")
	line := e.lines(t, e.Alex)[1]
	got := e.detail(t, e.Alex, line)
	if got.Undo == nil || got.Undo.Can != 4 || got.Undo.Of != 5 ||
		got.Undo.Does != "Puts back 4 of the 5. Reworded the rule of ‘Three’ stays: changed again later." {
		t.Fatalf("offered: %+v", got.Undo)
	}
	code, said := e.press(e.Alex, got.Undo.At, `{"can":4}`)
	if code != 200 || said != `{"message":"Took back 4 changes. 1 stays as it is"}`+"\n" {
		t.Fatalf("%d %s", code, said)
	}
	for i, key := range keys {
		want := "The " + []string{"One", "Two", "Three", "Four", "Five"}[i] + " of it."
		if i == 2 {
			want = "Newer."
		}
		if rule := e.rule(t, key); rule != want {
			t.Errorf("%s: %q, want %q", key, rule, want)
		}
	}
}

func TestARefusalOnTheWayWritesNothing(t *testing.T) {
	e := newAttrEnv(t)
	keys := e.rules(t, "One", "Two", "Three")
	for _, key := range keys {
		e.reword(t, key, "New.")
	}
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	// The newest is written before this stops the one in the middle.
	e.exec(t, `CREATE TRIGGER stop BEFORE UPDATE OF rule ON attributes WHEN old.name = 'Two' BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if code, said := e.press(e.Alex, got.Undo.At, `{"can":3}`); code != 500 {
		t.Fatalf("%d %s", code, said)
	}
	for _, key := range keys {
		if rule := e.rule(t, key); rule != "New." {
			t.Errorf("%s: %q", key, rule)
		}
	}
	if changes, records := e.undone(t); changes != 0 || records != 0 {
		t.Errorf("%d undone, %d records", changes, records)
	}
}

func TestAnotherNumberThanTheReaderWasShownWritesNothing(t *testing.T) {
	e := newAttrEnv(t)
	keys := e.rules(t, "One", "Two")
	for _, key := range keys {
		e.reword(t, key, "New.")
	}
	e.exec(t, `UPDATE attribute_changes SET at = at - 2 * 86400 WHERE action = 'edit'`)
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	e.reword(t, keys[0], "Newer.")
	want := `{"error":"` + movedWords + `"}` + "\n"
	for _, body := range []string{`{"can":2}`, ""} {
		if code, said := e.press(e.Alex, got.Undo.At, body); code != 409 || said != want {
			t.Errorf("%q: %d %s", body, code, said)
		}
	}
	if changes, records := e.undone(t); changes != 0 || records != 0 || e.rule(t, keys[1]) != "New." {
		t.Errorf("%d undone, %d records", changes, records)
	}
}

func TestTwoPressesAtOnceUndoOnce(t *testing.T) {
	e := newAttrEnv(t)
	keys := e.rules(t, "One", "Two")
	for _, key := range keys {
		e.reword(t, key, "New.")
	}
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	var codes [2]int
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i], _ = e.press(e.Alex, got.Undo.At, `{"can":2}`) })
	}
	wg.Wait()
	if codes[0]+codes[1] != http.StatusOK+http.StatusConflict {
		t.Errorf("answers %v", codes)
	}
	if changes, records := e.undone(t); changes != 2 || records != 2 {
		t.Errorf("%d undone, %d records", changes, records)
	}
}

func TestEachThingOfALineNeedsTheRightItsOwnUndoNeeds(t *testing.T) {
	e := newAttrEnv(t)
	colour := e.add(t, "Colour", "text")
	e.reword(t, colour, "Its main colour.")
	// Deleting an attribute, as undoing its adding would, takes sight of every folder.
	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	if got.Undo == nil || got.Undo.Can != 1 || got.Undo.Of != 2 || !strings.HasSuffix(got.Undo.Does, "stays: not yours to change.") || got.Things[0].Undo != "" {
		t.Fatalf("offered: %+v %+v", got.Undo, got.Things)
	}
	code, said := e.press(e.Alex, got.Undo.At, `{"can":1}`)
	if code != 200 || said != `{"message":"Took back 1 change. 1 stays as it is"}`+"\n" {
		t.Fatalf("%d %s", code, said)
	}
	if rule := e.rule(t, colour); rule != "The Colour of it." {
		t.Errorf("rule %q", rule)
	}
	if e.count(t, `SELECT COUNT(*) FROM attributes WHERE key = ? AND deleted_at IS NULL`, colour) != 1 {
		t.Error("the attribute is gone")
	}
}

func TestAllTheSavesOfOnePaperAreUndoneNewestFirst(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	other := e.addDoc(t, e.Alex, e.AlexCol, "Other", "application/pdf", strings.Repeat("c", 64))
	claude := claudeFor(e.Alex, e.AlexCol)
	title := func(id int64, to string) {
		t.Helper()
		if _, _, err := e.D.Store.EditAsOne(ctx, claude, id, api.PatchRequest{Title: &to}); err != nil {
			t.Fatal(err)
		}
	}
	title(e.AlexDoc, "May")
	title(other, "Else")
	title(e.AlexDoc, "June")
	line := e.lines(t, e.Alex)[0]
	got := e.detail(t, e.Alex, line)
	var thing changedThing
	for _, c := range got.Things {
		if len(c.Steps) == 2 {
			thing = c
		}
	}
	if got.Undo == nil || got.Undo.Can != 2 || got.Undo.Of != 2 || !strings.HasSuffix(thing.Undo, "/undo?all") {
		t.Fatalf("offered: %+v %+v", got.Undo, got.Things)
	}
	if code, said := e.press(e.Alex, thing.Undo, ""); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	titled := func(id int64, want string) {
		t.Helper()
		if e.count(t, `SELECT COUNT(*) FROM documents WHERE id = ? AND title = ?`, id, want) != 1 {
			t.Errorf("paper %d is not %q", id, want)
		}
	}
	titled(e.AlexDoc, "Alex private energy bill")
	titled(other, "Else")
}

func TestUndoingALineThatAddedAttributesAsksWithAllTheyWouldTake(t *testing.T) {
	e := newAttrEnv(t)
	colour, size := e.add(t, "Colour", "text"), e.add(t, "Size", "text")
	e.ok(t, 200, "PATCH", docPath(e.AlexDoc, ""), fmt.Sprintf(`{"attributes":{%q:{"text":"red"},%q:{"text":"big"}}}`, colour, size))
	e.reword(t, colour, "Its main colour.")
	line := e.lines(t, e.Alex)[0]
	got := e.detail(t, e.Alex, line)
	if got.Undo == nil || got.Undo.Can != 3 {
		t.Fatalf("offered: %+v %+v", got.Undo, got.Things)
	}
	// Also of the one that was edited since, which the line takes back first.
	for _, name := range []string{"Colour", "Size"} {
		if !strings.Contains(got.Undo.Does, "The attribute ‘"+name+"’ goes, which is asked about first.") {
			t.Errorf("does: %q", got.Undo.Does)
		}
	}
	// Both additions say so, for the question to name them.
	if n := len(slices.DeleteFunc(slices.Clone(got.Things), func(c changedThing) bool { return !c.Deletes })); n != 2 {
		t.Errorf("%d things delete: %+v", n, got.Things)
	}
	code, said := e.press(e.Alex, got.Undo.At, `{"can":3}`)
	if code != 409 || !strings.Contains(said, `"impact":{"documents":2,`) || !strings.Contains(said, "Size and Colour") {
		t.Fatalf("%d %s", code, said)
	}
	if changes, records := e.undone(t); changes != 0 || records != 0 || e.rule(t, colour) != "Its main colour." {
		t.Fatalf("written before it was confirmed: %d undone, %d records", changes, records)
	}
	if code, said = e.press(e.Alex, got.Undo.At, `{"can":3,"confirm":true}`); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM attributes WHERE key IN (?, ?) AND deleted_at IS NULL`, colour, size); n != 0 {
		t.Errorf("%d attributes left", n)
	}
}

func TestDeletedNamesComeBackTogether(t *testing.T) {
	e := newDocsEnv(t)
	for _, name := range []string{"school", "home"} {
		e.json(e.Alex, "PATCH", docPath(e.AlexDoc, ""), api.PatchRequest{AddTags: []api.SetRef{{Name: name}}})
	}
	admin := authz.Principal{UserID: e.Alex, AllCollections: true, Perms: authz.View | authz.ManageSettings | authz.Edit}
	e.exec(t, `UPDATE groups SET all_collections = 1, perms = ? WHERE name = 'Alex group'`, int64(admin.Perms))
	var ids []int64
	rows, err := e.DB.R.QueryContext(context.Background(), `SELECT id FROM tags WHERE name IN ('school', 'home')`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := e.D.Taxonomy.Delete(context.Background(), admin, "tag", id); err != nil {
			t.Fatal(err)
		}
	}
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	if got.Undo == nil || got.Undo.Can != 2 || got.Undo.Does != "Brings the 2 tags back on the papers that had them." {
		t.Fatalf("offered: %+v %+v", got.Undo, got.Things)
	}
	code, said := e.press(e.Alex, got.Undo.At, `{"can":2}`)
	if code != 200 || said != `{"message":"Brought back 2 tags"}`+"\n" {
		t.Fatalf("%d %s", code, said)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM document_tags WHERE document_id = ?`, e.AlexDoc); n != 2 {
		t.Errorf("%d tags on the paper", n)
	}
}
