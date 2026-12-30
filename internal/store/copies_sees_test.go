package store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// sent is a document as JSON, without what tells two uploads of one file apart.
func sent(t *testing.T, s *Store, p authz.Principal, id int64) map[string]any {
	t.Helper()
	b, err := json.Marshal(get(t, s, p, id))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "title", "file", "added_at", "date"} {
		delete(out, k)
	}
	return out
}

func TestSomeoneWhoSeesOnlyTheNewScanSeesAQueuedPaper(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	p := oneSidedOn(t, s)
	// As one is once read, until its filing starts.
	paper(t, s, 31, 1, "queued.pdf", "processing", "text", 0)
	exec(t, s, "UPDATE documents SET pages = 2, text_cut = 1 WHERE id IN (30, 31)")
	got, want := sent(t, s, p, newScan), sent(t, s, p, 31)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sent\n%v\nfor a queued paper\n%v", got, want)
	}
	n, err := s.Waiting(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if n.Total != 0 {
		t.Errorf("needs a look: %+v", n)
	}
	r, err := s.Review(ctx, p, newScan)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r, api.ReviewResponse{Doubts: []api.Doubt{}}) {
		t.Errorf("review %+v", r)
	}
}

func TestWhoSeesBothButMayNotAnswerIsToldThatItWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET pages = 2, text_cut = 1 WHERE id = 30")
	for name, p := range map[string]authz.Principal{"viewer": viewer, "editor without Trash": noTrash} {
		d := get(t, s, p, newScan)
		if d.Pages != 2 || !d.TextCut {
			t.Errorf("%s: %d pages, cut %v", name, d.Pages, d.TextCut)
		}
		if d.Status != "processing" || !d.Queued || !d.Waits || d.Cause != "" || d.Reason != "" || d.SecondCopy != nil {
			t.Errorf("%s: %+v, second %v", name, d.DocumentRow, d.SecondCopy)
		}
		r, err := s.Review(ctx, p, newScan)
		if err != nil || r.Copy != nil || r.Cause != "" {
			t.Errorf("%s: review %+v %v", name, r, err)
		}
		n, err := s.Waiting(ctx, p)
		if err != nil || n.Total != 0 {
			t.Errorf("%s: needs a look %+v %v", name, n, err)
		}
	}
}

func TestWhoMayAnswerGetsTheQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	d := get(t, s, answerer, newScan)
	if d.Status != statusNeeds || d.Cause != "copy" || d.Waits || d.SecondCopy == nil || d.SecondCopy.Asks != newScan || !d.SecondCopy.Judged {
		t.Errorf("new scan %+v, second %+v", d.DocumentRow, d.SecondCopy)
	}
	old := get(t, s, answerer, oldScan)
	if old.Cause != "" || old.Status != "ready" || old.SecondCopy == nil || old.SecondCopy.Twice {
		t.Errorf("old scan %+v, second %+v", old.DocumentRow, old.SecondCopy)
	}
	r, err := s.Review(ctx, answerer, newScan)
	if err != nil {
		t.Fatal(err)
	}
	q := r.Copy
	if q == nil || q.ID != 7 || q.Title != "beta" || q.New.ID != newScan || q.Old.ID != oldScan || !q.Old.Filed || q.New.Filed || q.Look.Suggest != "new" {
		t.Errorf("question %+v", q)
	}
	n, err := s.Waiting(ctx, answerer)
	if err != nil || n.Causes["copy"] != 1 || len(n.Causes) > 3 || n.Causes["failed"] != 0 {
		t.Errorf("needs a look %+v %v", n, err)
	}
}

func TestAFiledPaperWithAQuestionLooksAsAlwaysToOthers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET held = 0, status = 'ready', step = '' WHERE id = 30")
	if d := get(t, s, viewer, newScan); d.Status != "ready" || d.Cause != "" || d.Waits {
		t.Errorf("viewer %+v", d.DocumentRow)
	}
	if d := get(t, s, answerer, newScan); d.Status != statusNeeds || d.Cause != "copy" {
		t.Errorf("answerer %+v", d.DocumentRow)
	}
	n, err := s.Waiting(ctx, answerer)
	if err != nil || n.Causes["copy"] != 1 || n.Causes["failed"] != 0 {
		t.Errorf("needs a look %+v %v", n, err)
	}
}

func TestClaudeIsToldAPaperWaitsOnlyWhereItSeesBothScans(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	claude := answerer
	claude.ViaClaude = true
	d := get(t, s, claude, newScan)
	if d.Status != statusNeeds || d.Reason != "It waits for a person to answer a question about it in Archive" || d.SecondCopy != nil {
		t.Errorf("sees both: %+v", d.DocumentRow)
	}
	blind := oneSidedOn(t, s)
	blind.ViaClaude = true
	if d := get(t, s, blind, newScan); d.Status != "processing" || !d.Queued || d.Reason != "" || d.Waits {
		t.Errorf("sees one: %+v", d.DocumentRow)
	}
}

func TestAnAnswerIsInTheHistoryOnlyForWhoSeesTheOtherScan(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "both")
	copyEntries := func(p authz.Principal) (n int) {
		for _, h := range get(t, s, p, newScan).History {
			if h.Field == "copy" {
				n++
			}
		}
		return n
	}
	if got := copyEntries(viewer); got != 1 {
		t.Errorf("who sees both: %d entries", got)
	}
	p := oneSidedOn(t, s)
	if got := copyEntries(p); got != 0 {
		t.Errorf("who sees one: %d entries", got)
	}
	hid := one[int64](t, s, "SELECT id FROM history WHERE document_id = 30 AND field = 'copy'")
	if _, err := s.Undo(context.Background(), p, hid); err != ErrNotFound {
		t.Errorf("undo by who sees one: %v", err)
	}
	exec(t, s, "DELETE FROM documents WHERE id = 1")
	if got := copyEntries(p); got != 0 {
		t.Errorf("who sees one, with the other gone: %d entries", got)
	}
	if got := copyEntries(answerer); got != 1 {
		t.Errorf("who sees every collection, with the other gone: %d entries", got)
	}
}

func TestAHeldPaperIsOnNeitherListOfReadPapers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET source = 'email', created_at = 99999999999 WHERE id = 30")
	got, err := s.LastLetter(ctx, viewer)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Reading || got.Letter != nil && got.Letter.ID == newScan {
		t.Errorf("letter %+v", got)
	}
}

func TestAKeptPaperDoesNotTellOfADroppedScanTheReaderMayNotSee(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	check := func(when string) {
		for who, want := range map[*authz.Principal]bool{&viewer: false, &noTrash: false, &answerer: true} {
			told := slices.ContainsFunc(get(t, s, *who, newScan).History, func(h api.HistoryEntry) bool { return h.Field == "copy" })
			if told != want {
				t.Errorf("%s, user %d told of the answer: %v", when, who.UserID, told)
			}
		}
	}
	check("in the Trash")
	exec(t, s, "DELETE FROM documents WHERE id = 1")
	check("deleted for good")
}

func TestAWaitingScanInTheTrashKeepsItsPages(t *testing.T) {
	t.Parallel()
	for name, drop := range map[string]func(*testing.T, *Store){
		"not kept": func(t *testing.T, s *Store) { answerCopy(t, s, 7, "old") },
		"moved by hand": func(t *testing.T, s *Store) {
			if err := s.MoveToTrash(context.Background(), answerer, newScan); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := copyStore(t)
			exec(t, s, "UPDATE documents SET pages = 2, text_cut = 1 WHERE id = 30")
			drop(t, s)
			if d := get(t, s, answerer, newScan); d.Pages != 2 || !d.TextCut || d.Status != "processing" {
				t.Errorf("pages %d, cut %v, status %s", d.Pages, d.TextCut, d.Status)
			}
		})
	}
}

func TestAWaitingScanInTheTrashTellsNothingToWhoSeesItAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	p := oneSidedOn(t, s)
	paper(t, s, 31, 1, "queued.pdf", "processing", "text", 0)
	exec(t, s, "UPDATE documents SET pages = 2, text_cut = 1 WHERE id IN (30, 31)")
	for _, id := range []int64{newScan, 31} {
		if err := s.MoveToTrash(ctx, p, id); err != nil {
			t.Fatal(err)
		}
	}
	got, want := sent(t, s, p, newScan), sent(t, s, p, 31)
	// Each entry has its own number.
	delete(got, "history")
	delete(want, "history")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sent\n%v\nfor a queued paper\n%v", got, want)
	}
}

func TestADroppedScanNamesTheKeptOneOnlyToWhoMaySeeIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	if d := get(t, s, answerer, oldScan); d.Kept != newScan {
		t.Errorf("dropped scan names %d", d.Kept)
	}
	if d := get(t, s, answerer, newScan); d.Kept != 0 {
		t.Errorf("kept scan names %d", d.Kept)
	}
	exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 30")
	if d := get(t, s, oneSided, oldScan); d.Kept != 0 {
		t.Errorf("names %d, which its reader does not see", d.Kept)
	}
	if err := s.MoveToTrash(ctx, answerer, newScan); err != nil {
		t.Fatal(err)
	}
	if d := get(t, s, answerer, oldScan); d.Kept != 0 {
		t.Errorf("names %d, which is in the Trash", d.Kept)
	}
	// Put back by hand, both are kept: thrown away again, it was not for the other.
	if err := errors.Join(s.Restore(ctx, answerer, newScan), s.Restore(ctx, answerer, oldScan), s.MoveToTrash(ctx, answerer, oldScan)); err != nil {
		t.Fatal(err)
	}
	if d := get(t, s, answerer, oldScan); d.Kept != 0 {
		t.Errorf("names %d once both were kept", d.Kept)
	}
}
