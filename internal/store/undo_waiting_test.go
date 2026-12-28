package store

import (
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

var filer = authz.Principal{UserID: 1, Perms: authz.View | authz.Edit, AllCollections: true}

// confirmed returns a store where document 9, owned by someone else, waited for
// the rules until its collection was named, and the history entry that did it.
func confirmed(t *testing.T) (*Store, int64) {
	t.Helper()
	s := newStore(t)
	s.Now = time.Now
	for _, q := range []string{
		"UPDATE documents SET status = 'ready', step = '', reason = '', owner_id = 2, collection_id = 1, set_by_person = 0 WHERE id = 9",
		"UPDATE documents SET awaiting_rules = 1 WHERE id = 9",
		"INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'ai', 'payslips', 2)",
		"DELETE FROM jobs WHERE document_id = 9",
	} {
		if _, err := s.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	col := int64(1)
	doc, err := s.Edit(context.Background(), filer, 9, api.PatchRequest{Collection: &col})
	if err != nil {
		t.Fatal(err)
	}
	return s, doc.History[0].ID
}

func TestUndoThatLeavesNothingToFileADocumentAsksForACollection(t *testing.T) {
	ctx := context.Background()
	s, hid := confirmed(t)
	if _, err := s.Undo(ctx, filer, hid); err != nil {
		t.Fatal(err)
	}
	if st, step, reason := status(t, s, 9); st != "needs_look" || step != "collection" || reason != "Choose a collection" {
		t.Errorf("status %q step %q reason %q", st, step, reason)
	}
	col := int64(1)
	if _, err := s.Edit(ctx, filer, 9, api.PatchRequest{Collection: &col}); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := status(t, s, 9); st != "ready" {
		t.Errorf("choosing a collection should settle it: %q", st)
	}
}

func TestSettlingAnotherFieldStillAsksForTheMissingCollection(t *testing.T) {
	ctx := context.Background()
	s, hid := confirmed(t)
	if _, err := s.db.W.Exec("UPDATE documents SET status = 'needs_look', step = 'date', doc_date = NULL WHERE id = 9"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(ctx, filer, hid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Edit(ctx, filer, 9, api.PatchRequest{Date: str("2026-03-04")}); err != nil {
		t.Fatal(err)
	}
	if st, step, _ := status(t, s, 9); st != "needs_look" || step != "collection" {
		t.Errorf("status %q step %q", st, step)
	}
}

func TestUndoLeavesADocumentStillToBeFiledWaiting(t *testing.T) {
	s, hid := confirmed(t)
	if _, err := s.db.W.Exec("INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (9, 'classify', 1, 1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(context.Background(), filer, hid); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := status(t, s, 9); st != "ready" {
		t.Errorf("status %q", st)
	}
}

func TestAnUndoThatHidesTheDocumentFromItsAuthorSucceeds(t *testing.T) {
	s, hid := confirmed(t)
	doc, err := s.Undo(context.Background(), alex, hid)
	if err != nil || doc.ID != 0 || doc.Title != "" {
		t.Errorf("got %+v, %v", doc, err)
	}
	if n := one[int](t, s, "SELECT awaiting_rules FROM documents WHERE id = 9"); n != 1 {
		t.Error("the undo should have applied")
	}
}
