package store

import (
	"context"
	"errors"
	"testing"
)

func TestUndoingAnOldTrashingLeavesALaterOneInPlace(t *testing.T) {
	s := newStore(t)
	// A trashing from before the document was restored and trashed again, never marked used up.
	exec(t, s, `INSERT INTO history (id, document_id, at, user_id, field, new, batch) VALUES (100, 8, 500, 1, 'trash', '"trashed"', 'b')`)
	if _, err := s.Undo(context.Background(), boss, 100); !errors.Is(err, ErrInvalid) {
		t.Errorf("Undo = %v, want ErrInvalid", err)
	}
	if n := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 8 AND trashed_at IS NOT NULL"); n != 1 {
		t.Error("the document left the Trash")
	}
}
