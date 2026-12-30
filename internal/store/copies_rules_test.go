package store

import (
	"context"
	"errors"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestUndoDoesNotTellOfALaterAnswerAboutAnotherScan(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	out := answerCopy(t, s, 7, "both")
	paper(t, s, 31, 2, "third.pdf", "needs_look", "copy", 1)
	pair(t, s, 8, newScan, 31, 31, "open")
	answerCopy(t, s, 8, "both")
	if _, err := s.Undo(context.Background(), oneSided, out.Entry); !errors.Is(err, refusedMovedOn) {
		t.Errorf("undo: %v", err)
	}
}

func TestAThirdCopyTakesOverFromAScanKeptBefore(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]struct{ before, since string }{
		"with a question":     {"UPDATE documents SET status = 'needs_look', step = 'date' WHERE id = 1", ""},
		"with unread pages":   {"UPDATE documents SET missed_pages = '[2]' WHERE id = 30", ""},
		"that failed a rerun": {"", "UPDATE documents SET status = 'needs_look', step = 'retry' WHERE id = 30"},
	} {
		s := copyStore(t)
		exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (1, 50, 'title', '"beta"')`)
		for i, q := range []string{set.before, set.since} {
			if q != "" {
				exec(t, s, q)
			}
			if i == 0 {
				answerCopy(t, s, 7, "new")
			}
		}
		paper(t, s, 31, 1, "third.pdf", "needs_look", "copy", 1)
		pair(t, s, 8, newScan, 31, 31, "open")
		answerCopy(t, s, 8, "new")
		if got := get(t, s, answerer, 31); got.Title != "beta" || got.Sender == nil {
			t.Errorf("%s: third scan %q %v", name, got.Title, got.Sender)
		}
		if n := one[int](t, s, "SELECT COUNT(*) FROM jobs WHERE document_id = 31 AND kind = 'classify'"); n != 0 {
			t.Errorf("%s: the AI files it again", name)
		}
	}
}

func TestAnAnsweredCopyQuestionSaysThatItWasAnswered(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	var said *refusal
	if _, err := s.AnswerCopy(context.Background(), answerer, 7, "old"); !errors.As(err, &said) || said.Text() != "This question has been answered already." {
		t.Errorf("answered twice: %v", err)
	}
}

func TestWhatAPersonClearedOnTheOldCopyIsClearedOnTheNewOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET held = 0, status = 'ready', step = '', doc_date = '2026-03-04', sender_id = 11 WHERE id = 30")
	amount := func(id int64) map[string]api.AttributeChange {
		return map[string]api.AttributeChange{"amount": {Amount: &api.AmountValue{Figure: "84.20", Currency: "EUR"}}}
	}
	do(t, s, newScan, api.PatchRequest{Attributes: amount(newScan)})
	exec(t, s, "DELETE FROM document_by_hand WHERE document_id = 30")
	do(t, s, oldScan, api.PatchRequest{Attributes: amount(oldScan)})
	hid := one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = 1 AND field LIKE '%amount%'")
	if _, err := s.Undo(ctx, answerer, hid); err != nil {
		t.Fatal(err)
	}
	exec(t, s, "INSERT OR IGNORE INTO document_by_hand (document_id, attribute_id) SELECT 1, id FROM attributes WHERE key = 'amount'")
	run(t, s, "UPDATE documents SET doc_date = NULL, sender_id = NULL, set_by_person = ? WHERE id = 1", int64(markOf("date")|markOf("sender")))
	old, before := filedAs(t, s, oldScan), filedAs(t, s, newScan)
	answerCopy(t, s, 7, "new")
	if got := filedAs(t, s, newScan); got != old {
		t.Errorf("new scan holds\n%s\nwant\n%s", got, old)
	}
	undoKept(t, s, "new")
	if got := filedAs(t, s, newScan); got != before {
		t.Errorf("after undo\n%s\nwant\n%s", got, before)
	}
}
