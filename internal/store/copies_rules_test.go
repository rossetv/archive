package store

import (
	"context"
	"errors"
	"testing"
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
