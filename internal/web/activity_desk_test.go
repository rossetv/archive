package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

var deskNoon = time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC).Unix()

// papers adds n ready documents to col, a second apart from at on.
func (e *docsEnv) papers(t *testing.T, owner, col, at int64, name string, n int) {
	t.Helper()
	for i := range n {
		title := fmt.Sprint(name, i)
		id := e.addDoc(t, owner, col, title, "application/pdf", fmt.Sprintf("%064s", title))
		e.exec(t, `UPDATE documents SET created_at = ? WHERE id = ?`, at+int64(i), id)
	}
}

func (e *docsEnv) activityAnswer(t *testing.T, user int64, query string) api.ActivityResponse {
	t.Helper()
	rec := e.call(user, "GET", "/api/activity"+query, nil)
	if rec.Code != 200 {
		t.Fatalf("activity: %d %s", rec.Code, rec.Body)
	}
	return decodeInto[api.ActivityResponse](t, rec)
}

func TestDeskKeepsItsPapersUnderManyChanges(t *testing.T) {
	e := newDocsEnv(t)
	e.papers(t, e.Alex, e.AlexCol, deskNoon-1000, "Bill", 12)
	for i := range int64(40) {
		e.claudeEdit(t, e.AlexDoc, e.Alex, deskNoon-i, fmt.Sprint("n", i))
	}
	got := e.activityAnswer(t, e.Alex, "")
	if len(got.Came) != 10 || got.Came[0].Title != "Bill11" {
		t.Errorf("came: %d %+v", len(got.Came), got.Came)
	}
	// One maker, seconds apart: one line, given whole.
	if len(got.Changed) != 40 {
		t.Errorf("changed: %d", len(got.Changed))
	}
}

func TestDeskKeepsFourLinesOfChangesUnderManyPapers(t *testing.T) {
	e := newDocsEnv(t)
	e.papers(t, e.Alex, e.AlexCol, deskNoon, "Bill", 40)
	// Six lines of two, far enough apart not to join; more than one read holds.
	for line := range int64(6) {
		for i := range int64(2) {
			e.claudeEdit(t, e.AlexDoc, e.Alex, deskNoon-1000-line*3600-i, fmt.Sprint(line, ".", i))
		}
	}
	got := e.activityAnswer(t, e.Alex, "?count=2")
	want := []string{"0.0", "0.1", "1.0", "1.1", "2.0", "2.1", "3.0", "3.1"}
	if names := changeNotes(got.Changed); !slices.Equal(names, want) {
		t.Errorf("changed: %q", names)
	}
}

func changeNotes(changes []api.LatelyChange) []string {
	l := api.Lately{}
	for i := range changes {
		l.Entries = append(l.Entries, api.LatelyEntry{Change: &changes[i]})
	}
	return notes(l)
}

func TestDeskShowsEachReaderWhatLatelyDoesAndNoMore(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	e.papers(t, e.Alex, e.AlexCol, deskNoon-100, "Open", 3)
	e.papers(t, e.Sam, e.SamCol, deskNoon-50, "Secret", 3)
	e.claudeEdit(t, e.AlexDoc, e.Alex, deskNoon, "open note")
	e.claudeEdit(t, e.SamDoc, e.Alex, deskNoon-3600, "secret note")
	readers := []struct {
		name string
		p    authz.Principal
		all  bool
	}{
		{"an admin of every collection", authz.Principal{UserID: e.Alex, AllCollections: true, Collections: []int64{e.AlexCol},
			Perms: authz.View | authz.Edit | authz.ManageSettings}, true},
		{"an admin of one", authz.Principal{UserID: e.Alex, Collections: []int64{e.AlexCol}, Perms: authz.View | authz.Edit | authz.ManageSettings}, false},
		{"a member who may edit", authz.Principal{UserID: e.Robin, Collections: []int64{e.AlexCol}, Perms: authz.View | authz.Edit}, false},
		{"a member who may look", authz.Principal{UserID: e.Robin, Collections: []int64{e.AlexCol}, Perms: authz.View}, false},
	}
	for _, r := range readers {
		documents, err := e.D.lately(ctx, r.p, "documents", 1000, 0)
		if err != nil {
			t.Fatal(err)
		}
		changes, err := e.D.lately(ctx, r.p, "changes", 1000, 0)
		if err != nil {
			t.Fatal(err)
		}
		var wantCame []api.DocumentRow
		for _, x := range documents.Entries[:min(len(documents.Entries), 10)] {
			wantCame = append(wantCame, *x.Document)
		}
		wantChanged := []api.LatelyChange{}
		for _, x := range changes.Entries {
			wantChanged = append(wantChanged, *x.Change)
		}
		// Whatever is asked of lately, the desk's lists are the same.
		for _, show := range []string{"", "documents", "changes"} {
			got, err := e.D.newest(ctx, r.p, show, 1, 0)
			if err != nil {
				t.Fatal(err)
			}
			if a, b := asJSON(got.came), asJSON(wantCame); a != b {
				t.Errorf("%s, show %q, came:\n%s\nwant\n%s", r.name, show, a, b)
			}
			if a, b := asJSON(got.changed), asJSON(wantChanged); a != b {
				t.Errorf("%s, show %q, changed:\n%s\nwant\n%s", r.name, show, a, b)
			}
			if s := asJSON(got.came) + asJSON(got.changed); !r.all && (strings.Contains(s, "Secret") || strings.Contains(s, "secret")) {
				t.Errorf("%s, show %q, reads what is not theirs: %s", r.name, show, s)
			}
		}
	}
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestDeskIsNewOnlyWhileTheArchiveHoldsNothingAtAll(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `DELETE FROM documents`)
	if !e.activityAnswer(t, e.Alex, "").New {
		t.Fatal("an empty archive is not new")
	}
	for _, c := range []struct{ name, add, drop string }{
		{"held mail", `INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at) VALUES ('bills@example.com', 1, '` + strings.Repeat("a", 64) + `', 1, 2)`, `DELETE FROM held_mail`},
		{"a change", `INSERT INTO value_changes (batch, at, via_claude, kind, action, old_id, old_name, documents) VALUES ('b1', 1, 0, 'tag', 'delete', 1, 'tax', 0)`, `DELETE FROM value_changes`},
	} {
		e.exec(t, c.add)
		if e.activityAnswer(t, e.Sam, "").New {
			t.Errorf("new with %s", c.name)
		}
		e.exec(t, c.drop)
	}
	e.trashDoc(t, e.addDoc(t, e.Alex, e.AlexCol, "Gone", "application/pdf", strings.Repeat("c", 64)))
	if e.activityAnswer(t, e.Alex, "").New {
		t.Error("new with a paper in the Trash")
	}
	// Robin sees no collection now, and is told no more than that it is not new.
	if err := e.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM group_collections`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got := e.activityAnswer(t, e.Robin, "")
	if got.New || len(got.Came) != 0 || len(got.Lately.Entries) != 0 {
		t.Errorf("someone who sees no collection: %+v", got)
	}
}

func TestDeskSaysWhoseUnreadPagesWereReadAgain(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addDoc(t, e.Alex, e.AlexCol, "Letter", "application/pdf", strings.Repeat("c", 64))
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'retry', missed_pages = '[2]', unread_retried = 1 WHERE id = ?`, id)
	rows := func() []api.DocumentRow {
		list := decodeInto[api.DocumentsResponse](t, e.call(e.Alex, "GET", "/api/documents?status=needs", nil))
		return append(e.activityAnswer(t, e.Alex, "").NeedsLook, list.Documents...)
	}
	for _, retried := range []bool{true, false} {
		e.exec(t, `UPDATE documents SET unread_retried = ? WHERE id = ?`, retried, id)
		got := rows()
		if len(got) != 2 || got[0].Retried != retried || got[1].Retried != retried {
			t.Errorf("retried %t: %+v", retried, got)
		}
	}
}
