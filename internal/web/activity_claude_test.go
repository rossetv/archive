package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
)

// claudeFor is the person's own principal as Claude carries it.
func claudeFor(user int64, col ...int64) authz.Principal {
	return authz.Principal{UserID: user, ViaClaude: true, Collections: col,
		Perms: authz.View | authz.Edit | authz.Trash | authz.Restore | authz.ManageSettings}
}

func (e *docsEnv) sender(t *testing.T, doc int64, name string) int64 {
	t.Helper()
	if rec := e.json(e.Alex, "PATCH", docPath(doc, ""), api.PatchRequest{Sender: &api.SetRef{Name: name}}); rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	var id int64
	if err := e.DB.R.QueryRow(`SELECT id FROM senders WHERE name = ?`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

type claudeChanges struct{ Rows []claudeChange }

// claudeRows are the changes by Claude that Activity lists for user.
func (e *docsEnv) claudeRows(t *testing.T, user int64) []claudeChange {
	t.Helper()
	return claudesAmong(e.latelyAnswer(t, user, "?show=changes&count=1000"))
}

// changed is claudeRows for a principal nobody signs in as.
func (e *docsEnv) changed(ctx context.Context, p authz.Principal) (*claudeChanges, error) {
	all, err := e.D.newest(ctx, p, "changes", latelyMost, 0)
	if rows := claudesAmong(all.lately); rows != nil {
		return &claudeChanges{Rows: rows}, err
	}
	return nil, err
}

func claudesAmong(l api.Lately) (rows []claudeChange) {
	for _, x := range l.Entries {
		if c := x.Change; c != nil && c.Claude {
			rows = append(rows, claudeChange{ID: c.ID, At: c.At, What: c.What, Documents: c.Documents, Who: c.Who, Trash: c.Trash,
				Undone: c.Undone, Undo: c.Undo, Replaced: c.Replaced, Run: c.Run, Again: c.Again})
		}
	}
	return rows
}

func whats(rows []claudeChange) string {
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%s [undo=%t undone=%t who=%q]", r.What, r.Undo != "", r.Undone, r.Who))
	}
	return strings.Join(out, "; ")
}

func TestActivityShowsEachReaderOnlyTheChangesOfClaudeTheyMayHearOf(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	id := e.sender(t, e.AlexDoc, "Acme Ltd")
	claude := claudeFor(e.Alex, e.AlexCol)
	if err := e.D.Taxonomy.Delete(ctx, claude, taxonomy.Sender, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "add_tag", Value: &api.SetRef{Name: "tax"}}, 0); err != nil {
		t.Fatal(err)
	}
	// What a person did themselves is no part of the list.
	other := e.addDoc(t, e.Alex, e.AlexCol, "Payslip", "application/pdf", strings.Repeat("c", 64))
	e.trashDoc(t, other)

	got := whats(e.claudeRows(t, e.Alex))
	for _, want := range []string{"Deleted sender ‘Acme Ltd’ [undo=true undone=false who=\"\"]", "Added tag ‘tax’ on ‘" + alexTitle + "’ [undo=true"} {
		if !strings.Contains(got, want) || len(e.claudeRows(t, e.Alex)) != 2 {
			t.Errorf("Alex: %s, want two rows with %s", got, want)
		}
	}
	// Robin edits Alex's collection but may not manage settings.
	if got := whats(e.claudeRows(t, e.Robin)); !strings.HasPrefix(got, "Added tag") || strings.Contains(got, "Acme") {
		t.Errorf("Robin: %s", got)
	}
	if rows := e.claudeRows(t, e.Sam); rows != nil {
		t.Errorf("Sam, who sees none of it: %s", whats(rows))
	}
	viewer := authz.Principal{UserID: e.Robin, Perms: authz.View, Collections: []int64{e.AlexCol}}
	if got, err := e.changed(ctx, viewer); err != nil || got != nil {
		t.Errorf("someone who may only view: %v %v", got, err)
	}
}

func TestActivityOffersNoUndoOfATrashingWithoutTheRightToRestore(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	if err := e.D.Store.MoveToTrash(ctx, claudeFor(e.Alex, e.AlexCol), e.AlexDoc); err != nil {
		t.Fatal(err)
	}
	p := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Trash, Collections: []int64{e.AlexCol}}
	got, err := e.changed(ctx, p)
	if err != nil || got == nil || got.Rows[0].Undo != "" || got.Rows[0].What != "Moved ‘"+alexTitle+"’ to Trash" {
		t.Fatalf("without restore: %+v %v", got, err)
	}
	rows := e.claudeRows(t, e.Alex)
	if len(rows) != 1 || !strings.HasPrefix(rows[0].Undo, "/api/history/") {
		t.Fatalf("Alex: %s", whats(rows))
	}
	if rec := e.call(e.Alex, "POST", rows[0].Undo, nil); rec.Code != http.StatusOK {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body)
	}
	if got := whats(e.claudeRows(t, e.Alex)); !strings.Contains(got, "[undo=false undone=true") {
		t.Errorf("after: %s", got)
	}
}

func TestActivityNamesNoCollectionTheReaderDoesNotSee(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "set_collection", Value: &api.SetRef{ID: e.SamCol}}, 0); err != nil {
		t.Fatal(err)
	}
	sees := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit, Collections: []int64{e.SamCol}}
	got, err := e.changed(ctx, sees)
	if err != nil || got == nil || got.Rows[0].What != "Moved ‘"+alexTitle+"’ to ‘Sam household’" {
		t.Fatalf("member: %+v %v", got, err)
	}
	// The document has since gone on to a collection this reader sees; where it went first stays unsaid.
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "set_collection", Value: &api.SetRef{ID: e.AlexCol}}, 0); err != nil {
		t.Fatal(err)
	}
	blind := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit, Collections: []int64{e.AlexCol}}
	got, err = e.changed(ctx, blind)
	if err != nil || got == nil || strings.Contains(whats(got.Rows), "Sam household") {
		t.Fatalf("outsider: %+v %v", got, err)
	}
}

func TestActivityNamesPeopleOnlyWhereSeveralUseClaude(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	for _, user := range []int64{e.Alex, e.Robin} {
		doc := e.addDoc(t, user, e.AlexCol, "Bill of "+fmt.Sprint(user), "application/pdf", strings.Repeat(fmt.Sprint(user), 64)[:64])
		if err := e.D.Store.MoveToTrash(ctx, claudeFor(user, e.AlexCol), doc); err != nil {
			t.Fatal(err)
		}
	}
	got := whats(e.claudeRows(t, e.Alex))
	if !strings.Contains(got, `who="Alex"`) || !strings.Contains(got, `who="Robin"`) {
		t.Errorf("two people: %s", got)
	}
}

func TestActivityNamesARunByClaudeAsItDoesClaudesOtherChanges(t *testing.T) {
	// other made an ordinary change by Claude, beside Alex's run by Claude.
	for _, other := range []string{"Alex", "Robin"} {
		e := newReprocessEnv(t)
		run := e.press(t, "Money: amounts in words")
		e.wrote(t, run.ID, e.AlexDoc)
		e.ok(t, 200, "POST", fmt.Sprintf("/api/reprocess/%d/stop", run.ID), "")
		user := map[string]int64{"Alex": e.Alex, "Robin": e.Robin}[other]
		doc := e.addDoc(t, user, e.AlexCol, "Bill", "application/pdf", strings.Repeat("b", 64))
		if err := e.D.Store.MoveToTrash(context.Background(), claudeFor(user, e.AlexCol), doc); err != nil {
			t.Fatal(err)
		}
		names := func() (ran, changed string) {
			for _, r := range e.claudeRows(t, e.Alex) {
				if r.Run != 0 {
					ran = r.Who
				} else {
					changed = r.Who
				}
			}
			return ran, changed
		}
		// A run a person started keeps its name.
		if got := e.activity(t); len(got) != 1 || got[0].Who != "Alex" {
			t.Fatalf("a person's run: %+v", got)
		}
		e.exec(t, `UPDATE reprocess_runs SET via_claude = 1`)
		want := [2]string{}
		if other == "Robin" {
			want = [2]string{"Alex", "Robin"}
		}
		if ran, changed := names(); ran != want[0] || changed != want[1] {
			t.Errorf("Claude used by Alex and %s: run %q, change %q, want %q", other, ran, changed, want)
		}
	}
}

func TestUndoOfAListChangeFromActivity(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	id := e.sender(t, e.AlexDoc, "Acme Ltd")
	claude := claudeFor(e.Alex, e.AlexCol)
	claude.AllCollections = true
	newID, _, err := e.D.Taxonomy.Rename(ctx, claude, taxonomy.Sender, id, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.D.Taxonomy.Rename(ctx, claude, taxonomy.Sender, newID, "Acme Group"); err != nil {
		t.Fatal(err)
	}
	rows := e.claudeRows(t, e.Alex)
	first, second := rows[1].Undo, rows[0].Undo
	if !strings.HasPrefix(rows[0].What, "Renamed sender ‘Acme’") {
		first, second = second, first
	}
	for _, user := range []int64{e.Robin, e.Sam} {
		if rec := e.call(user, "POST", second, nil); rec.Code != http.StatusForbidden {
			t.Errorf("user %d, who may not manage settings: %d %s", user, rec.Code, rec.Body)
		}
	}
	rec := e.call(e.Alex, "POST", first, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Undo ‘Acme’ renamed to ‘Acme Group’ first") {
		t.Errorf("with a later change in the way: %d %s", rec.Code, rec.Body)
	}
	rec = e.call(e.Alex, "POST", second, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Brought back ‘Acme’ on 1 document") {
		t.Errorf("undo: %d %s", rec.Code, rec.Body)
	}
	var name string
	if err := e.DB.R.QueryRow(`SELECT s.name FROM documents d JOIN senders s ON s.id = d.sender_id WHERE d.id = ?`, e.AlexDoc).Scan(&name); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if name != "Acme" {
		t.Errorf("sender: %q", name)
	}
}

func TestActivitySaysWhenALaterChangeStandsOverAnEdit(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	for _, name := range []string{"Acme", "Acme Ltd"} {
		if _, err := e.D.Store.Bulk(ctx, claudeFor(e.Alex, e.AlexCol), api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "set_sender", Value: &api.SetRef{Name: name}}, 0); err != nil {
			t.Fatal(err)
		}
	}
	rows := e.claudeRows(t, e.Alex)
	var offered, replaced int
	for _, r := range rows {
		if r.Undo != "" && !r.Replaced {
			offered++
		}
		if r.Undo == "" && r.Replaced && !r.Undone {
			replaced++
		}
	}
	if len(rows) != 2 || offered != 1 || replaced != 1 {
		t.Errorf("rows: %+v", rows)
	}
}

func TestActivityCountsEveryDocumentOfAHalfUndoneBulkEdit(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol)
	second := e.addDoc(t, e.Alex, e.AlexCol, "Bill", "application/pdf", strings.Repeat("c", 64))
	third := e.addDoc(t, e.Alex, e.AlexCol, "Payslip", "application/pdf", strings.Repeat("d", 64))
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{e.AlexDoc, second}, Op: "add_tag", Value: &api.SetRef{Name: "tax"}}, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Store.MoveToTrash(ctx, claude, third); err != nil {
		t.Fatal(err)
	}
	var entry int64
	if err := e.DB.R.QueryRow(`SELECT max(id) FROM history WHERE document_id = ? AND field = 'tags'`, second).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	if rec := e.call(e.Alex, "POST", fmt.Sprintf("/api/history/%d/undo", entry), nil); rec.Code != http.StatusOK {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body)
	}
	rows := e.claudeRows(t, e.Alex)
	if len(rows) != 2 || !rows[0].Trash || rows[1].Documents != 2 || rows[1].Undo == "" || rows[1].Undone {
		t.Errorf("rows: %s %+v", whats(rows), rows)
	}
}

func TestActivityShowsNothingOfTheTrashToAReaderWithoutTrashRights(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol)
	bill := e.addDoc(t, e.Alex, e.AlexCol, "Bill", "application/pdf", strings.Repeat("c", 64))
	if err := e.D.Store.MoveToTrash(ctx, claude, bill); err != nil {
		t.Fatal(err)
	}
	// The move to the Trash of a document since restored, and an edit of one now in it.
	if rec := e.call(e.Alex, "POST", docPath(bill, "/restore"), nil); rec.Code >= 300 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "add_tag", Value: &api.SetRef{Name: "tax"}}, 0); err != nil {
		t.Fatal(err)
	}
	e.trashDoc(t, e.AlexDoc)
	editor := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit, Collections: []int64{e.AlexCol}}
	got, err := e.changed(ctx, editor)
	if err != nil || got != nil {
		t.Errorf("someone who may only edit: %+v %v", got, err)
	}
}

func TestActivityOffersUndoOnlyWhereTheDocumentsHistoryWould(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	bulk := func(doc int64, op string, value api.SetRef) {
		t.Helper()
		if _, err := e.D.Store.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{doc}, Op: op, Value: &value}, 0); err != nil {
			t.Fatal(err)
		}
	}
	offered := func(p authz.Principal) bool {
		t.Helper()
		got, err := e.changed(ctx, p)
		if err != nil || got == nil || len(got.Rows) != 1 || got.Rows[0].Replaced {
			t.Fatalf("rows: %+v %v", got, err)
		}
		return got.Rows[0].Undo != ""
	}
	bulk(e.AlexDoc, "set_collection", api.SetRef{ID: e.SamCol})
	editor := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit, Collections: []int64{e.SamCol}}
	both := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit, Collections: []int64{e.AlexCol, e.SamCol}}
	if offered(editor) || !offered(both) {
		t.Error("a move back is offered only to those who see the collection it goes back to")
	}
	e.exec(t, `DELETE FROM history`)
	bulk(e.AlexDoc, "add_tag", api.SetRef{Name: "tax"})
	if !offered(both) {
		t.Error("no undo of a bulk edit")
	}
	if err := e.D.Store.MoveToTrash(ctx, authz.Principal{UserID: e.Alex, Perms: claude.Perms, Collections: claude.Collections}, e.AlexDoc); err != nil {
		t.Fatal(err)
	}
	all := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	if offered(all) {
		t.Error("undo offered for an edit of a document in the Trash")
	}
}

func TestActivityNamesEveryFieldOfAnEditCollectionFirst(t *testing.T) {
	e := newDocsEnv(t)
	claude := claudeFor(e.Alex, e.AlexCol, e.SamCol)
	title, note := "Gas bill", "paid"
	_, _, err := e.D.Store.EditAsOne(context.Background(), claude, e.AlexDoc, api.PatchRequest{
		Title: &title, Note: &note, Sender: &api.SetRef{Name: "Acme Ltd"}, Collection: &e.SamCol, AddTags: []api.SetRef{{Name: "tax"}}})
	if err != nil {
		t.Fatal(err)
	}
	p := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit, Collections: []int64{e.SamCol}}
	got, err := e.changed(context.Background(), p)
	want := "Moved ‘" + alexTitle + "’, now ‘Gas bill’, to ‘Sam household’, and changed its title, sender, tags and note"
	if err != nil || got == nil || len(got.Rows) != 1 || got.Rows[0].What != want {
		t.Fatalf("%+v %v, want %q", got, err, want)
	}
}

func TestActivityNamesEveryFieldOfAnEditThatMovesNothing(t *testing.T) {
	e := newDocsEnv(t)
	title, note := "Gas bill", "paid"
	if _, _, err := e.D.Store.EditAsOne(context.Background(), claudeFor(e.Alex, e.AlexCol), e.AlexDoc, api.PatchRequest{Title: &title, Note: &note}); err != nil {
		t.Fatal(err)
	}
	if rows := e.claudeRows(t, e.Alex); len(rows) != 1 || rows[0].What != "Changed the title and note of ‘"+alexTitle+"’, now ‘Gas bill’" {
		t.Errorf("%s", whats(rows))
	}
}

func TestActivityDoesNotCallASwapOfTagsAnAddition(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol)
	d, _, err := e.D.Store.EditAsOne(ctx, claude, e.AlexDoc, api.PatchRequest{AddTags: []api.SetRef{{Name: "old"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.D.Store.EditAsOne(ctx, claude, e.AlexDoc, api.PatchRequest{AddTags: []api.SetRef{{Name: "new"}}, RemoveTags: []int64{d.Tags[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if got := whats(e.claudeRows(t, e.Alex)); !strings.HasPrefix(got, "Changed tags on ‘") {
		t.Errorf("%s", got)
	}
}

func TestUndoOfAnEditCountsDocumentsNotFields(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	claude := claudeFor(e.Alex, e.AlexCol)
	title, note := "Gas bill", "paid"
	edit := api.PatchRequest{Title: &title, Note: &note, Sender: &api.SetRef{Name: "Acme Ltd"}}
	_, batch, err := e.D.Store.EditAsOne(ctx, claude, e.AlexDoc, edit)
	if err != nil {
		t.Fatal(err)
	}
	// Two of the three fields have been changed again since.
	later, newer := "Water bill", "unpaid"
	if _, _, err := e.D.Store.EditAsOne(ctx, claude, e.AlexDoc, api.PatchRequest{Title: &later, Note: &newer}); err != nil {
		t.Fatal(err)
	}
	rec := e.call(e.Alex, "POST", "/api/bulk/"+batch+"/undo", nil)
	var out api.BulkResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("undo: %d %v %s", rec.Code, err, rec.Body)
	}
	if out.Count != 1 || len(out.Skipped) != 1 {
		t.Errorf("count %d, skipped %+v, want one document of each", out.Count, out.Skipped)
	}
}

func TestAnInstructionNameThatWasCutSaysSo(t *testing.T) {
	for rule, want := range map[string]string{
		"Write titles, types, tags and notes in British English": "“Write titles, types, tags and notes in B…”",
		"Keep every title short":                                 "“Keep every title short”",
		"Money: When a title names an amount, keep the currency": "“Money”",
	} {
		if got := instructionName(rule); got != want {
			t.Errorf("instructionName(%q) = %s, want %s", rule, got, want)
		}
	}
}

func TestActivityNamesNobodyToANonAdminWhereOneUsesClaude(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	reader := authz.Principal{UserID: e.Robin, Perms: authz.View | authz.Edit | authz.Trash, Collections: []int64{e.AlexCol}}
	// by trashes a document of its own as Claude does for user, and tells whom the reader is then told of.
	by := func(user int64, hash string) string {
		doc := e.addDoc(t, user, e.AlexCol, "Bill "+hash, "application/pdf", strings.Repeat(hash, 64))
		if err := e.D.Store.MoveToTrash(ctx, claudeFor(user, e.AlexCol), doc); err != nil {
			t.Fatal(err)
		}
		got, err := e.changed(ctx, reader)
		if err != nil || got == nil {
			t.Fatalf("changes: %+v %v", got, err)
		}
		var who []string
		for _, r := range got.Rows {
			who = append(who, r.Who)
		}
		slices.Sort(who)
		return strings.Join(who, ",")
	}
	by(e.Alex, "a")
	if got := by(e.Alex, "b"); got != "," {
		t.Errorf("two changes of one person: %q", got)
	}
	if got := by(e.Robin, "c"); got != "Alex,Alex,Robin" {
		t.Errorf("two people: %q", got)
	}
}
