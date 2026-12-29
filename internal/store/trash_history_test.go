package store

import (
	"context"
	"errors"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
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

func TestEveryWayIntoTheTrashIsInTheHistoryOnceAndCanBeUndone(t *testing.T) {
	ctx := context.Background()
	claude := boss
	claude.ViaClaude = true
	bulk := func(s *Store) error {
		_, err := s.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{1}, Op: "trash"}, 0)
		return err
	}
	for name, door := range map[string]struct {
		trash    func(*Store) error
		byClaude bool
	}{
		"one by a person": {func(s *Store) error { return s.MoveToTrash(ctx, boss, 1) }, false},
		"one by Claude":   {func(s *Store) error { return s.MoveToTrash(ctx, claude, 1) }, true},
		"many by Claude":  {bulk, true},
	} {
		s := newStore(t)
		if err := door.trash(s); err != nil {
			t.Fatal(err)
		}
		doc, err := s.Get(ctx, boss, 1)
		if err != nil {
			t.Fatal(err)
		}
		var got []api.HistoryEntry
		for _, h := range doc.History {
			if h.Field == "trash" {
				got = append(got, h)
			}
		}
		if len(got) != 1 || got[0].Who != "Alex" || got[0].ByClaude != door.byClaude || !got[0].CanUndo {
			t.Errorf("%s: %+v", name, got)
			continue
		}
		if back, err := s.Undo(ctx, boss, got[0].ID); err != nil || back.InTrash {
			t.Errorf("%s: undo left it in the Trash = %v, %v", name, back.InTrash, err)
		}
	}
}

func TestATrashEntryIsNotFoundByWhoeverCannotSeeTheTrash(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if err := s.MoveToTrash(ctx, boss, 1); err != nil {
		t.Fatal(err)
	}
	viewer := authz.Principal{UserID: 2, Collections: []int64{1}, Perms: authz.View | authz.Edit}
	id := one[int64](t, s, "SELECT COALESCE(MAX(id), 0) FROM history WHERE document_id = 1 AND field = 'trash'")
	if _, err := s.Undo(ctx, viewer, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("undo of an entry in the Trash: %v", err)
	}
}

func TestAPutBackIsInTheHistory(t *testing.T) {
	ctx := context.Background()
	for name, back := range map[string]func(*Store, api.BulkResponse, int64) error{
		"from the Trash": func(s *Store, _ api.BulkResponse, _ int64) error { return s.Restore(ctx, boss, 1) },
		"by undoing the move": func(s *Store, _ api.BulkResponse, entry int64) error {
			_, err := s.Undo(ctx, boss, entry)
			return err
		},
		"by undoing a move of many": func(s *Store, moved api.BulkResponse, _ int64) error {
			_, err := s.UndoBatch(ctx, boss, moved.Batch)
			return err
		},
	} {
		s := newStore(t)
		moved, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1}, Op: "trash"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := s.Get(ctx, boss, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := back(s, moved, doc.History[0].ID); err != nil {
			t.Fatal(err)
		}
		if doc, err = s.Get(ctx, boss, 1); err != nil {
			t.Fatal(err)
		}
		h := doc.History
		if len(h) < 2 || h[0].What != "Put back" || h[0].Who != "Alex" || h[0].ByClaude || h[0].At == "" || h[0].CanUndo || h[1].What != "Moved to Trash" {
			t.Errorf("%s: %+v", name, h)
		}
		if n := one[int](t, s, "SELECT COUNT(*) FROM history WHERE field = 'restored'"); n != 1 {
			t.Errorf("%s: %d entries", name, n)
		}
	}
}

func TestPuttingBackWhatIsNotInTheTrashWritesNothing(t *testing.T) {
	s := newStore(t)
	if err := s.Restore(context.Background(), boss, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Restore = %v", err)
	}
	if n := one[int](t, s, "SELECT COUNT(*) FROM history WHERE field = 'restored'"); n != 0 {
		t.Errorf("%d entries", n)
	}
}
