package store

import (
	"context"
	"errors"
	"testing"
)

func TestAnAnsweredCopyQuestionSaysThatItWasAnswered(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	var said *refusal
	if _, err := s.AnswerCopy(context.Background(), answerer, 7, "old"); !errors.As(err, &said) || said.Text() != "This question has been answered already." {
		t.Errorf("answered twice: %v", err)
	}
}
