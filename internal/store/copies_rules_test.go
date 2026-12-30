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

func TestAnAnsweredCopyQuestionSaysThatItWasAnswered(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	var said *refusal
	if _, err := s.AnswerCopy(context.Background(), answerer, 7, "old"); !errors.As(err, &said) || said.Text() != "This question has been answered already." {
		t.Errorf("answered twice: %v", err)
	}
}
