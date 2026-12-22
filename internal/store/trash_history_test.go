package store

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestUndoingAnOldBulkTrashingLeavesALaterOneAlone(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	first, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1}, Op: "trash"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(ctx, boss, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveToTrash(ctx, boss, 1); err != nil {
		t.Fatal(err)
	}
	got, err := s.UndoBatch(ctx, boss, first.Batch)
	if err != nil || got.Count != 0 {
		t.Fatalf("undo restored %d documents: %v", got.Count, err)
	}
	if !one[bool](t, s, "SELECT trashed_at IS NOT NULL FROM documents WHERE id = 1") {
		t.Error("the document left the Trash")
	}
}
