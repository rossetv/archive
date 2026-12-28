package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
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

func TestADocumentInTheTrashIsUndoneAndStaysThere(t *testing.T) {
	s := newStore(t)
	aRun(t, s, "r", "ended")
	wrote(t, s, "r", 1, title("by the run"))
	wrote(t, s, "r", 2, title("by the run"))
	do(t, s, 2, title("typed since"))
	exec(t, s, "UPDATE documents SET trashed_at = 5 WHERE id IN (1, 2)")
	count, left := undoRun(t, s, "r")
	if count != 1 || !slices.Equal(left, []Skipped{{2, "a later change replaced this one"}}) {
		t.Errorf("restored %d, left %v", count, left)
	}
	if titleOf(t, s, 1) == "by the run" || titleOf(t, s, 2) != "typed since" {
		t.Errorf("called %q and %q", titleOf(t, s, 1), titleOf(t, s, 2))
	}
	if n := one[int](t, s, "SELECT count(*) FROM documents WHERE id IN (1, 2) AND trashed_at = 5"); n != 2 {
		t.Errorf("%d still in the Trash", n)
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

func TestUndoingARunTakesAnAddedIDOffAnAccountItsDocumentHasSinceLeft(t *testing.T) {
	s := attrStore(t)
	aRun(t, s, "r", "ended")
	ids := func(v ...string) api.PatchRequest { return set("account", api.AttributeChange{IDs: v}) }
	wrote(t, s, "r", 1, ids("AA-1000", "AA-2000"))
	wrote(t, s, "r", 2, ids("BB-1000", "BB-2000"))
	do(t, s, 2, ids("CC-1000"))
	undoRun(t, s, "r")
	if got := one[string](t, s, "SELECT group_concat(shown, ',' ORDER BY norm) FROM attribute_ids WHERE shown LIKE 'BB%'"); got != "BB-1000" {
		t.Errorf("the account left behind has the IDs %q", got)
	}
}

func TestUndoingARunDoesNotGoThroughEveryAccountForEachDocument(t *testing.T) {
	const docs = 40
	queries := func(accounts int) int64 {
		s := attrStore(t)
		aRun(t, s, "r", "ended")
		exec(t, s, `WITH RECURSIVE n(i) AS (SELECT 1001 UNION ALL SELECT i + 1 FROM n WHERE i < 1040)
			INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, status, created_at, updated_at)
			SELECT i, 1, 1, 'x', printf('%064d', i), 'upload', 'ready', 1, 1 FROM n`)
		for i := range docs {
			n := i % accounts
			wrote(t, s, "r", int64(1001+i), set("account", api.AttributeChange{IDs: []string{fmt.Sprintf("AA-%04d", n), fmt.Sprintf("BB-%04d", n)}}))
		}
		n := countQueries(t, s)
		if count, left := undoRun(t, s, "r"); count != docs || len(left) != 0 {
			t.Fatalf("restored %d, left %v", count, left)
		}
		if got := one[int](t, s, "SELECT count(*) FROM attribute_ids"); got != 0 {
			t.Errorf("%d IDs are left", got)
		}
		return n.Load()
	}
	// Ten times the accounts must cost nowhere near ten times the queries.
	if few, many := queries(2), queries(20); many > few*3/2 {
		t.Errorf("%d queries over 2 accounts, %d over 20", few, many)
	}
}

// countQueries counts the statements the store's writer prepares from here on.
func countQueries(t *testing.T, s *Store) *atomic.Int64 {
	t.Helper()
	var file string
	if err := s.db.W.QueryRow("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&file); err != nil {
		t.Fatal(err)
	}
	c := &counting{driver: s.db.W.Driver(), dsn: "file:" + file + "?_txlock=immediate&_pragma=foreign_keys(1)"}
	_ = s.db.W.Close()
	s.db.W = sql.OpenDB(c)
	return &c.n
}

type counting struct {
	driver driver.Driver
	dsn    string
	n      atomic.Int64
}

func (c *counting) Driver() driver.Driver { return c.driver }

func (c *counting) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.dsn)
	// Only the plain methods, so that every statement goes through Prepare.
	return countedConn{conn, &c.n}, err
}

type countedConn struct {
	driver.Conn
	n *atomic.Int64
}

func (c countedConn) Prepare(q string) (driver.Stmt, error) {
	c.n.Add(1)
	return c.Conn.Prepare(q)
}

func TestARunIsNotUndoneBySomebodyWhoDoesNotSeeEveryCollection(t *testing.T) {
	s := newStore(t)
	aRun(t, s, "r", "stopped")
	wrote(t, s, "r", 1, title("by the run"))
	if _, _, err := s.UndoRun(context.Background(), alex, "r"); !errors.Is(err, ErrForbidden) {
		t.Errorf("error = %v", err)
	}
	if titleOf(t, s, 1) != "by the run" || one[int](t, s, "SELECT count(*) FROM reprocess_runs WHERE state = 'stopped' AND undone_at IS NULL") != 1 {
		t.Error("the refused undo changed something")
	}
}

func TestWhatARunChangedIsCountedAsNoneAndListedToNobodyWithoutView(t *testing.T) {
	s := attrStore(t)
	ctx := context.Background()
	aRun(t, s, "r", "ended")
	wrote(t, s, "r", 1, title("by the run"))
	blind := alex
	blind.Perms = authz.ManageSettings

	if n, err := s.RunCounts(ctx, blind, "r"); n != 0 || err != nil {
		t.Errorf("counts %d, %v", n, err)
	}
	got, err := s.RunChanges(ctx, blind, "r", 0, 0)
	if !errors.Is(err, ErrNotFound) || got.Changed != 0 || len(got.Documents) != 0 {
		t.Errorf("listed %+v, %v", got, err)
	}
}
