package store

import (
	"context"
	"testing"
)

func TestADocumentSaysItWaits(t *testing.T) {
	s := newStore(t)
	for _, q := range []string{
		`UPDATE documents SET awaiting_rules = 1 WHERE id = 5`,
	} {
		if _, err := s.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[int64]bool{5: true, 3: false} {
		got, err := s.Get(context.Background(), alex, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Waiting != want {
			t.Errorf("document %d: waiting = %v", id, got.Waiting)
		}
	}
}
