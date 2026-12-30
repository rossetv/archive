package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

var (
	answerer = authz.Principal{UserID: 1, AllCollections: true, Perms: authz.View | authz.Edit | authz.Trash | authz.Restore | authz.EmptyTrash}
	viewer   = authz.Principal{UserID: 3, Collections: []int64{1}, Perms: authz.View}
	noTrash  = authz.Principal{UserID: 4, AllCollections: true, Perms: authz.View | authz.Edit}
	// oneSided sees the collection of the new scan and not of the old one.
	oneSided = authz.Principal{UserID: 5, Collections: []int64{1}, Perms: authz.View | authz.Edit | authz.Trash}
)

const (
	oldScan = 1
	newScan = 30
)

// copyStore is a store with a filed paper, 1, a second scan of it, 30, that
// waits, and the open question 7 about the two.
func copyStore(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	s.Now = func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }
	exec(t, s, "UPDATE attributes SET enabled = 1")
	exec(t, s, "INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (100, 'a100', 'Clubs', 'several', 100, 0)")
	exec(t, s, `INSERT INTO users (id, email, name, created_at) VALUES (3, 'kim@example.com', 'Kim', 1), (4, 'lee@example.com', 'Lee', 1), (5, 'max@example.com', 'Max', 1)`)
	run(t, s, `INSERT INTO groups (id, name, perms) VALUES (101, 'Editors', ?)`, int64(authz.View|authz.Edit|authz.Trash))
	exec(t, s, "INSERT INTO group_members (group_id, user_id) VALUES (101, 1)")
	exec(t, s, "INSERT INTO group_collections (group_id, collection_id) VALUES (101, 1), (101, 2)")
	exec(t, s, "UPDATE documents SET status = 'ready', step = '' WHERE id = 9")
	paper(t, s, newScan, 1, "scan.pdf", "needs_look", "copy", 1)
	pair(t, s, 7, oldScan, newScan, newScan, "open")
	return s
}

func paper(t *testing.T, s *Store, id, collection int, title, status, step string, held int) {
	t.Helper()
	run(t, s, `INSERT INTO documents (id, collection_id, owner_id, title, status, step, held, filename, mime, sha256, size, source, created_at, updated_at)
		VALUES (?, ?, 1, ?, ?, ?, ?, 'scan.pdf', 'application/pdf', ?, 10, 'upload', ?, ?)`,
		id, collection, title, status, step, held, strings.Repeat("b", 64), 500+id, 500+id)
}

func pair(t *testing.T, s *Store, id, old, neu, asks int, state string) {
	t.Helper()
	run(t, s, `INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, look, created_at) VALUES (?, ?, ?, ?, ?, '{"suggest":"new","judged":true}', ?)`,
		id, old, neu, asks, state, id)
}

func answerCopy(t *testing.T, s *Store, pair int64, what string) api.CopyAnswerResponse {
	t.Helper()
	out, err := s.AnswerCopy(context.Background(), answerer, pair, what)
	if err != nil {
		t.Fatalf("answer %s: %v", what, err)
	}
	return out
}

func get(t *testing.T, s *Store, p authz.Principal, id int64) api.DocumentResponse {
	t.Helper()
	d, err := s.Get(context.Background(), p, id)
	if err != nil {
		t.Fatalf("get %d: %v", id, err)
	}
	return d
}

// flags is the paper's held flag, status, step and whether it is in Trash.
func flags(t *testing.T, s *Store, id int) string {
	t.Helper()
	return one[string](t, s, "SELECT concat_ws('|', held, status, step, trashed_at IS NOT NULL) FROM documents WHERE id = ?", id)
}

func pairs(t *testing.T, s *Store) string {
	t.Helper()
	return one[string](t, s, "SELECT group_concat(id || ' ' || state, ', ' ORDER BY id) FROM copy_pairs")
}

func TestKeepingTheNewScanFilesItAndTrashesTheOldOne(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	out := answerCopy(t, s, 7, "new")
	if out.Kept != newScan || out.Dropped != oldScan || out.GoesAt == "" {
		t.Errorf("answered %+v", out)
	}
	if got := flags(t, s, newScan); got != "0|ready||0" {
		t.Errorf("new scan %s", got)
	}
	if got := flags(t, s, oldScan); got != "0|ready||1" {
		t.Errorf("old scan %s", got)
	}
	got := get(t, s, answerer, newScan)
	if got.Title != "beta" || got.Date != "2026-01-10" || got.Sender == nil || got.Sender.Name != "Acme Energy" || len(got.Tags) != 2 {
		t.Errorf("took over %+v", got.DocumentRow)
	}
	if n := one[int](t, s, "SELECT COUNT(*) FROM history WHERE field = 'trash'"); n != 0 {
		t.Errorf("%d trash entries", n)
	}
	if n := one[int](t, s, "SELECT COUNT(*) FROM jobs WHERE document_id = ? AND kind = 'embed'", newScan); n != 1 {
		t.Errorf("%d embed jobs", n)
	}
	for _, id := range []int64{oldScan, newScan} {
		h := get(t, s, answerer, id).History[0]
		want := "Kept this scan instead of the old one"
		if id == oldScan {
			want = "Moved to Trash: the other scan was kept"
		}
		if h.Field != "copy" || h.What != want || !h.CanUndo {
			t.Errorf("history of %d: %+v", id, h)
		}
	}
	if found := one[int](t, s, "SELECT COUNT(*) FROM fts WHERE rowid = ? AND sender = 'Acme Energy'", newScan*100000); found != 1 {
		t.Error("the search row is not rewritten")
	}
}

func TestAKeptNewScanWithUnreadPagesStillWarnsOfThem(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET missed_pages = '[2,3]' WHERE id = 30")
	exec(t, s, `INSERT INTO jobs (document_id, kind, state, payload, created_at, updated_at) VALUES (30, 'classify', 'done', '{"gave_up":true}', 1, 1)`)
	answerCopy(t, s, 7, "new")
	got := one[string](t, s, "SELECT concat_ws('|', status, step, reason, ai_blocked) FROM documents WHERE id = 30")
	if got != "needs_look|retry|Pages 2 and 3 could not be read|2" {
		t.Errorf("new scan %s", got)
	}
	undoKept(t, s, "new")
	if f := flags(t, s, newScan); f != "1|needs_look|copy|0" {
		t.Errorf("after undo the new scan is %s", f)
	}
}

func TestKeepingTheOldScanTakesOnlyTheNoteAndTagsPutOnTheNewOne(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET note = 'first' WHERE id = 1")
	do(t, s, newScan, api.PatchRequest{Note: str("second"), AddTags: names("garden"), Title: str("renamed")})
	answerCopy(t, s, 7, "old")
	got := get(t, s, answerer, oldScan)
	if got.Note != "first\n\nsecond" || got.Title != "beta" || len(got.Tags) != 3 {
		t.Errorf("old scan %q %q %v", got.Title, got.Note, got.Tags)
	}
	if f := flags(t, s, newScan); !strings.HasSuffix(f, "|1") {
		t.Errorf("new scan %s", f)
	}
	undoKept(t, s, "old")
	got = get(t, s, answerer, oldScan)
	if got.Note != "first" || len(got.Tags) != 2 {
		t.Errorf("after undo %q %v", got.Note, got.Tags)
	}
	if f := flags(t, s, newScan); f != "1|needs_look|copy|0" {
		t.Errorf("after undo the new scan is %s", f)
	}
}

func TestKeepingBothReleasesTheWaitingScan(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "both")
	if got := flags(t, s, newScan); got != "0|processing|classifying|0" {
		t.Errorf("new scan %s", got)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM jobs WHERE document_id = ? AND kind = 'classify' AND state = 'queued'", newScan); got != 1 {
		t.Errorf("%d classify jobs", got)
	}
}

func TestWhatAPersonSetOnTheNewScanStaysWhenItIsKept(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET note = 'first' WHERE id = 1")
	do(t, s, newScan, api.PatchRequest{Title: str("mine"), Note: str("second"), AddTags: names("garden")})
	answerCopy(t, s, 7, "new")
	got := get(t, s, answerer, newScan)
	if got.Title != "mine" || got.Note != "first\n\nsecond" || len(got.Tags) != 3 || got.Sender == nil {
		t.Errorf("new scan %q %q %v %v", got.Title, got.Note, got.Tags, got.Sender)
	}
	undoKept(t, s, "new")
	got = get(t, s, answerer, newScan)
	if got.Title != "mine" || got.Note != "second" || len(got.Tags) != 1 || got.Sender != nil {
		t.Errorf("after undo %q %q %v %v", got.Title, got.Note, got.Tags, got.Sender)
	}
}

func TestOnlyAPersonWhoMayDeleteBothCanAnswer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
	claude := answerer
	claude.ViaClaude = true
	for name, p := range map[string]authz.Principal{"viewer": viewer, "editor without Trash": noTrash, "one side": oneSided, "claude": claude} {
		if _, err := s.AnswerCopy(ctx, p, 7, "new"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := flags(t, s, oldScan); got != "0|ready||0" || pairs(t, s) != "7 open" {
		t.Errorf("something was dropped: %s, %s", got, pairs(t, s))
	}
}

func TestAQuestionWithAScanGoneOrBeingReadRefusesTheAnswer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET status = 'processing' WHERE id = 1")
	var said *refusal
	if _, err := s.AnswerCopy(ctx, answerer, 7, "new"); !errors.As(err, &said) || said.Text() != "Archive is still reading one of them. Try again when it has finished." {
		t.Errorf("while being read: %v", err)
	}
	if err := s.MoveToTrash(ctx, answerer, oldScan); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AnswerCopy(ctx, answerer, 7, "old"); !errors.As(err, &said) || said.Text() != "This question has gone." {
		t.Errorf("after one left: %v", err)
	}
	if got := flags(t, s, newScan); got != "0|processing|classifying|0" || pairs(t, s) != "7 gone" {
		t.Errorf("the other scan is %s, %s", got, pairs(t, s))
	}
}

func TestTrashingTheOtherScanInBulkWakesTheQueueForTheWaitingOne(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	woken := false
	s.Wake = func() { woken = true }
	if _, err := s.Bulk(context.Background(), answerer, api.BulkRequest{IDs: []int64{oldScan}, Op: "trash"}, 0); err != nil {
		t.Fatal(err)
	}
	if got := flags(t, s, newScan); got != "0|processing|classifying|0" || !woken {
		t.Errorf("waiting scan %s, woken %v", got, woken)
	}
}

func TestPuttingATrashedScanBackByHandAsksAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	if err := s.MoveToTrash(ctx, answerer, oldScan); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(ctx, answerer, oldScan); err != nil {
		t.Fatal(err)
	}
	if got := pairs(t, s); got != "7 open" {
		t.Errorf("pairs %s", got)
	}
}

func TestAHeldPaperIsNotConfirmed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	// A later write of the step must not open a way round the question.
	for name, run := range map[string]func() error{
		"confirm": func() error { _, err := s.Confirm(ctx, answerer, newScan); return err },
		"no date": func() error { _, err := s.NoDate(ctx, answerer, newScan); return err },
		"save and confirm": func() error {
			_, err := s.Edit(ctx, answerer, newScan, api.PatchRequest{Note: str("seen"), Confirm: true})
			return err
		},
	} {
		if name == "save and confirm" {
			exec(t, s, "UPDATE documents SET step = 'copy' WHERE id = 30")
		} else {
			exec(t, s, "UPDATE documents SET step = 'date' WHERE id = 30")
		}
		err := run()
		if name == "confirm" && (err == nil || !strings.Contains(err.Error(), "Choose in Archive which scan to keep")) {
			t.Errorf("%s: %v", name, err)
		}
		if got := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = ? AND held = 1 AND status = 'needs_look'", newScan); got != 1 {
			t.Errorf("%s filed it: %s", name, flags(t, s, newScan))
		}
	}
	_, err := s.Confirm(ctx, noTrash, newScan)
	if err == nil || !strings.Contains(err.Error(), "someone who may move papers to the Trash") {
		t.Errorf("without Trash: %v", err)
	}
	_, err = s.Confirm(ctx, oneSidedOn(t, s), newScan)
	if err == nil || !strings.Contains(err.Error(), "this document does not need a look") {
		t.Errorf("one side: %v", err)
	}
}

func TestAnEditOfAHeldPaperIsSavedAndSettlesNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		step string
		edit api.PatchRequest
	}{
		"confirmed without a date": {"date", api.PatchRequest{Note: str("seen"), Date: str(""), Confirm: true}},
		"given the date":           {"date", api.PatchRequest{Note: str("seen"), Date: str("2026-02-03")}},
		"given the sender":         {"sender", api.PatchRequest{Note: str("seen"), Sender: &api.SetRef{Name: "Acme Water"}}},
	} {
		s := copyStore(t)
		run(t, s, "UPDATE documents SET step = ? WHERE id = 30", c.step)
		do(t, s, newScan, c.edit)
		if got, want := flags(t, s, newScan), "1|needs_look|"+c.step+"|0"; got != want {
			t.Errorf("%s: %s", name, got)
		}
		if n := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 30 AND note = 'seen'"); n != 1 {
			t.Errorf("%s: the edit is not saved", name)
		}
		if n := one[int](t, s, "SELECT COUNT(*) FROM history WHERE document_id = 30 AND field IN ('settled', 'confirmed')"); n != 0 {
			t.Errorf("%s: %d answers recorded", name, n)
		}
	}
}

func TestUndoingClaudesUndoDoesNotFileAHeldPaper(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	claude := answerer
	claude.ViaClaude = true
	collection := int64(2)
	if _, err := s.Edit(ctx, answerer, newScan, api.PatchRequest{Collection: &collection}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UndoAsOne(ctx, claude, entry(t, s, newScan, "collection")); err != nil {
		t.Fatal(err)
	}
	exec(t, s, "UPDATE documents SET step = 'collection' WHERE id = 30")
	if _, err := s.Undo(ctx, answerer, entry(t, s, newScan, "collection")); err != nil {
		t.Fatal(err)
	}
	if got := flags(t, s, newScan); got != "1|needs_look|collection|0" {
		t.Errorf("new scan %s", got)
	}
}

// oneSidedOn moves the old scan where oneSided cannot see it.
func oneSidedOn(t *testing.T, s *Store) authz.Principal {
	t.Helper()
	exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
	return oneSided
}

func TestThreeScansDropOnlyTheOneChosenAndFileTheRest(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	paper(t, s, 31, 1, "third.pdf", "needs_look", "copy", 1)
	pair(t, s, 8, oldScan, 31, 31, "open")
	pair(t, s, 9, newScan, 31, 31, "open")
	answerCopy(t, s, 7, "new")
	if got := pairs(t, s); got != "7 answered, 8 gone, 9 open" {
		t.Errorf("pairs %s", got)
	}
	if got := flags(t, s, 31); got != "1|needs_look|copy|0" {
		t.Errorf("third scan %s", got)
	}
}

// Every column of a paper and every table with a key to one has been decided on.
func TestEverythingKeptAboutAPaperIsTakenOverOrStays(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	named := slices.Concat(copyTaken, copyStays, copyNotApplicable)
	var missing []string
	for _, q := range []string{
		`SELECT 'documents.' || name FROM pragma_table_info('documents')`,
		`SELECT m.name FROM sqlite_schema m WHERE m.type = 'table' AND EXISTS (SELECT 1 FROM pragma_foreign_key_list(m.name) f WHERE f."table" = 'documents')`,
	} {
		rows, err := s.db.R.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var name sql.NullString
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(named, name.String) {
				missing = append(missing, name.String)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	if len(missing) > 0 {
		t.Errorf("say in copies.go what keeping the new scan does with %v", missing)
	}
}
