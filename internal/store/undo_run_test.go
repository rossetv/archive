package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// whole sees every document, as the app's own principal does.
var whole = authz.Principal{AllCollections: true, Perms: ^authz.Perm(0)}

func aRun(t *testing.T, s *Store, batch, state string) {
	t.Helper()
	exec(t, s, `INSERT INTO reprocess_runs (batch, way, name, scope, rate, state, started_at)
		VALUES ('`+batch+`', 'redo', 'Instructions', '[]', 'half', '`+state+`', 1)`)
}

// wrote changes a document as a reprocessing does: under its batch, by no one,
// and leaving no mark of a person.
func wrote(t *testing.T, s *Store, batch string, doc int64, r api.PatchRequest) {
	t.Helper()
	bits := one[int64](t, s, "SELECT set_by_person FROM documents WHERE id = ?", doc)
	tx, err := s.db.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := s.newEditor(context.Background(), tx, whole, batch).edit(doc, r); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		q    string
		args []any
	}{
		{"UPDATE documents SET set_by_person = ? WHERE id = ?", []any{bits, doc}},
		{"DELETE FROM document_by_hand WHERE document_id = ?", []any{doc}},
	} {
		if _, err := tx.Exec(q.q, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func title(v string) api.PatchRequest { return api.PatchRequest{Title: &v} }

func titleOf(t *testing.T, s *Store, doc int64) string {
	t.Helper()
	return one[string](t, s, "SELECT title FROM documents WHERE id = ?", doc)
}

func undoRun(t *testing.T, s *Store, batch string) (int, []Skipped) {
	t.Helper()
	count, left, err := s.UndoRun(context.Background(), whole, batch)
	if err != nil {
		t.Fatal(err)
	}
	return count, left
}

func TestUndoingARunLeavesEveryValueChangedOrConfirmedSince(t *testing.T) {
	s := attrStore(t)
	aRun(t, s, "r", "ended")
	aRun(t, s, "later", "ended")
	number := func(v string) api.PatchRequest { return set("number", api.AttributeChange{Text: &v}) }
	wrote(t, s, "r", 1, api.PatchRequest{AddTags: names("car"), Attributes: number("N-1").Attributes})
	wrote(t, s, "r", 2, title("by the run"))
	wrote(t, s, "r", 3, number("N-3"))
	wrote(t, s, "r", 4, title("by the run"))
	wrote(t, s, "r", 6, title("by the run"))

	do(t, s, 2, title("typed since"))
	// Answering with the value already there marks it and writes no entry.
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', doubt = 1 WHERE id = 3")
	confirmed := number("N-3")
	confirmed.Confirm = true
	do(t, s, 3, confirmed)
	wrote(t, s, "later", 4, title("by a later run"))
	exec(t, s, `UPDATE documents SET title = 'filed again' WHERE id = 6`)
	exec(t, s, `INSERT INTO history (document_id, at, field, old, new) VALUES (6, 2000, 'title', '"by the run"', '"filed again"')`)

	count, left := undoRun(t, s, "r")
	why := "a later change replaced this one"
	if want := []Skipped{{2, why}, {3, why}, {4, why}, {6, why}}; count != 1 || !slices.Equal(left, want) {
		t.Errorf("restored %d, left %v", count, left)
	}
	for doc, want := range map[int64]string{2: "typed since", 4: "by a later run", 6: "filed again"} {
		if got := titleOf(t, s, doc); got != want {
			t.Errorf("document %d is called %q, want %q", doc, got, want)
		}
	}
	holds(t, s, 3, "number", "N-3")
	holds(t, s, 1, "number", "")
	if got := one[string](t, s, "SELECT group_concat(tag_id) FROM document_tags WHERE document_id = 1"); got != "20,21" {
		t.Errorf("document 1 has the tags %s", got)
	}
	if _, byHand := value(t, s, 1, "number"); byHand {
		t.Error("the undo marked the number as set by a person")
	}
}

func TestUndoingARunEndsEveryRunOfItsBatchAndTakesBothOff(t *testing.T) {
	s := newStore(t)
	aRun(t, s, "r", "stopped")
	aRun(t, s, "r", "ended")
	wrote(t, s, "r", 1, title("first"))
	wrote(t, s, "r", 1, title("second"))
	if count, left := undoRun(t, s, "r"); count != 1 || len(left) != 0 || titleOf(t, s, 1) != "beta" {
		t.Errorf("restored %d, left %v, title %q", count, left, titleOf(t, s, 1))
	}
	if n := one[int](t, s, "SELECT count(*) FROM reprocess_runs WHERE state = 'ended' AND why = 'undone' AND undone_at IS NOT NULL"); n != 2 {
		t.Errorf("%d runs ended as undone", n)
	}
}

func TestARunIsNotUndoneWhileItOrItsBatchCannotBe(t *testing.T) {
	s := attrStore(t)
	ctx := context.Background()
	aRun(t, s, "r", "ended")
	aRun(t, s, "busy", "stopped")
	aRun(t, s, "busy", "running")
	wrote(t, s, "r", 1, set("number", api.AttributeChange{Text: str("N-1")}))
	wrote(t, s, "r", 2, title("by the run"))
	wrote(t, s, "busy", 3, title("by the run"))

	if _, _, err := s.UndoRun(ctx, whole, "nothing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a batch of no run: %v", err)
	}
	_, _, err := s.UndoRun(ctx, whole, "busy")
	refused(t, err, "still running")
	_, err = s.UndoBatch(ctx, whole, "r")
	refused(t, err, "undone as a whole")
	exec(t, s, "UPDATE attributes SET enabled = 0 WHERE key = 'number'")
	_, _, err = s.UndoRun(ctx, whole, "r")
	refused(t, err, "is off")
	if titleOf(t, s, 2) != "by the run" || titleOf(t, s, 3) != "by the run" ||
		one[int](t, s, "SELECT count(*) FROM reprocess_runs WHERE why = 'undone'") != 0 {
		t.Error("a refused undo changed something")
	}

	exec(t, s, "UPDATE attributes SET enabled = 1 WHERE key = 'number'")
	if count, _ := undoRun(t, s, "r"); count != 2 {
		t.Errorf("restored %d once it was on again", count)
	}
}

func TestADocumentInTheTrashIsLeftByTheUndoAndListed(t *testing.T) {
	s := newStore(t)
	aRun(t, s, "r", "ended")
	wrote(t, s, "r", 1, title("by the run"))
	exec(t, s, "UPDATE documents SET trashed_at = 5 WHERE id = 1")
	count, left := undoRun(t, s, "r")
	if count != 0 || !slices.Equal(left, []Skipped{{1, "in the Trash"}}) || titleOf(t, s, 1) != "by the run" {
		t.Errorf("restored %d, left %v", count, left)
	}
}

func TestAnUndoCutOffHalfWayIsFinishedByAskingAgain(t *testing.T) {
	s := newStore(t)
	aRun(t, s, "r", "stopped")
	exec(t, s, `WITH RECURSIVE n(i) AS (SELECT 1001 UNION ALL SELECT i + 1 FROM n WHERE i < 1450)
		INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, status, created_at, updated_at)
		SELECT i, 1, 1, 'by the run', printf('%064d', i), 'upload', 'ready', 1, 1 FROM n`)
	exec(t, s, `INSERT INTO history (document_id, at, field, old, new, batch, was_set)
		SELECT id, 1, 'title', '"before"', '"by the run"', 'r', 0 FROM documents WHERE id > 1000`)
	exec(t, s, `CREATE TRIGGER cut BEFORE UPDATE ON documents WHEN OLD.id = 1250 BEGIN SELECT RAISE(ABORT, 'cut off'); END`)

	count, _, err := s.UndoRun(context.Background(), whole, "r")
	if err == nil || count != 200 {
		t.Fatalf("restored %d, %v", count, err)
	}
	if n := one[int](t, s, "SELECT count(*) FROM reprocess_runs WHERE state = 'ended' AND undone_at IS NULL"); n != 1 {
		t.Error("the run can be carried on, or counts as undone")
	}
	exec(t, s, "DROP TRIGGER cut")
	if count, left := undoRun(t, s, "r"); count != 250 || len(left) != 0 {
		t.Errorf("then restored %d, left %v", count, left)
	}
	if n := one[int](t, s, "SELECT count(*) FROM documents WHERE id > 1000 AND title = 'before'"); n != 450 {
		t.Errorf("%d of 450 back", n)
	}
}

func TestWhatARunChangedIsListedInWordsForWhatTheReaderSees(t *testing.T) {
	s := attrStore(t)
	ctx := context.Background()
	aRun(t, s, "r", "ended")
	amount := set("amount", api.AttributeChange{Amount: &api.AmountValue{Figure: "1234.5", Currency: "EUR"}})
	wrote(t, s, "r", 1, api.PatchRequest{Title: str("first"), AddTags: names("car"), Attributes: amount.Attributes})
	wrote(t, s, "r", 1, title("second"))
	wrote(t, s, "r", 2, title("by the run"))
	wrote(t, s, "r", 6, title("out of sight"))
	admin := alex
	admin.Perms |= authz.ManageSettings

	got, err := s.RunChanges(ctx, admin, "r", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Changed != 2 || !got.Unseen || got.Next != "1" || len(got.Documents) != 1 || got.Documents[0].Title != "second" {
		t.Fatalf("%+v", got)
	}
	want := []api.ReprocessedChange{
		{Detail: "Title", Before: "beta", After: "second"},
		{Detail: "Tags", Before: "bills, house", After: "bills, car, house"},
		{Detail: "Amount", Before: "", After: "€1,234.50"},
	}
	// The entries of one edit come in no order anybody relies on.
	for _, c := range want {
		if !slices.Contains(got.Documents[0].Changes, c) {
			t.Errorf("no %+v in %+v", c, got.Documents[0].Changes)
		}
	}
	if len(got.Documents[0].Changes) != len(want) {
		t.Errorf("changes %+v", got.Documents[0].Changes)
	}
	undoRun(t, s, "r")
	rest, err := s.RunChanges(ctx, admin, "r", 1, 50)
	if err != nil || rest.Next != "" || len(rest.Documents) != 1 || rest.Documents[0].ID != 2 {
		t.Errorf("after the undo, the second page: %+v, %v", rest, err)
	}
	if n, err := s.RunCounts(ctx, admin, "r"); n != 2 || err != nil {
		t.Errorf("counts %d, %v", n, err)
	}
	if _, err := s.RunChanges(ctx, admin, "nothing", 0, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("a batch of no run: %v", err)
	}
}
