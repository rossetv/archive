package store

import (
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/classify"
)

func TestUndoDoesNotBringBackAnImpossibleDate(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	s.Now = time.Now // the fixture's 1970 clock would refuse these dates
	if _, err := s.db.W.Exec("UPDATE documents SET status = 'ready', step = '', reason = '', doc_date = '0202-03-04', set_by_person = 0 WHERE id = 9"); err != nil {
		t.Fatal(err)
	}
	doc, err := s.Edit(ctx, alex, 9, api.PatchRequest{Date: str("2026-03-04")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(ctx, alex, doc.History[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 9 AND doc_date IS NULL AND set_by_person & ? = 0", int64(classify.FieldDate)); n != 1 {
		t.Error("the date should be empty and left for Archive to fill")
	}
	if st, step, reason := status(t, s, 9); st != "needs_look" || step != "date" || reason == "" {
		t.Errorf("status %q step %q reason %q", st, step, reason)
	}
}
