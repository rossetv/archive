package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/classify"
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

func TestUndoPutsBackWhetherAPersonHadSetTheField(t *testing.T) {
	ctx := context.Background()
	setByPerson := func(t *testing.T, s *Store, bit classify.Field) bool {
		t.Helper()
		return one[int64](t, s, "SELECT set_by_person FROM documents WHERE id = 9")&int64(bit) != 0
	}
	for name, c := range map[string]struct {
		bit    classify.Field
		change func(*Store) (api.DocumentResponse, error)
	}{
		"a date": {classify.FieldDate, func(s *Store) (api.DocumentResponse, error) {
			return s.Edit(ctx, boss, 9, api.PatchRequest{Date: str("2026-03-04")})
		}},
		"no date": {classify.FieldDate, func(s *Store) (api.DocumentResponse, error) { return s.NoDate(ctx, boss, 9) }},
		"a tag": {classify.FieldTags, func(s *Store) (api.DocumentResponse, error) {
			return s.Edit(ctx, boss, 9, api.PatchRequest{AddTags: []api.SetRef{{ID: 20}}})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			s.Now = time.Now
			if name == "no date" {
				exec(t, s, "UPDATE documents SET doc_date = NULL WHERE id = 9")
			}
			doc, err := c.change(s)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
				t.Fatal(err)
			}
			if setByPerson(t, s, c.bit) {
				t.Error("still marked as set by a person")
			}
		})
	}
	t.Run("an earlier correction keeps its mark", func(t *testing.T) {
		s := newStore(t)
		s.Now = time.Now
		if _, err := s.Edit(ctx, boss, 9, api.PatchRequest{Date: str("2026-03-04")}); err != nil {
			t.Fatal(err)
		}
		doc, err := s.Edit(ctx, boss, 9, api.PatchRequest{Date: str("2026-03-05")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
			t.Fatal(err)
		}
		if !setByPerson(t, s, classify.FieldDate) {
			t.Error("the first correction lost its mark")
		}
	})
}

func TestTheDoubtComesBackOnlyOnceEveryCorrectionThatAnsweredItIsUndone(t *testing.T) {
	ctx := context.Background()
	s := doubted(t)
	doc, err := s.Edit(ctx, boss, 1, api.PatchRequest{Title: str("Winter bill"), Sender: &api.SetRef{Name: "Brand New Ltd"}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{settledState, doubtedState} {
		if _, err := s.Undo(ctx, boss, doc.History[i].ID); err != nil {
			t.Fatal(err)
		}
		if got := state(t, s); got != want {
			t.Errorf("after undo %d: %s", i+1, got)
		}
	}
}

func TestUndoReopensADocumentThatHasSinceAskedForItsCollection(t *testing.T) {
	ctx := context.Background()
	t.Run("a doubt", func(t *testing.T) {
		s := doubted(t)
		exec(t, s, "UPDATE documents SET awaiting_rules = 1 WHERE id = 1")
		doc, err := s.Edit(ctx, boss, 1, api.PatchRequest{Title: str("Winter bill")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
			t.Fatal(err)
		}
		if got := state(t, s); got != doubtedState {
			t.Errorf("after undo: %s", got)
		}
	})
	t.Run("a missing date", func(t *testing.T) {
		s := newStore(t)
		exec(t, s, "UPDATE documents SET awaiting_rules = 1, doc_date = NULL WHERE id = 9")
		doc, err := s.NoDate(ctx, boss, 9)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
			t.Fatal(err)
		}
		if st, step, _ := status(t, s, 9); st != "needs_look" || step != "date" {
			t.Errorf("status %q step %q", st, step)
		}
	})
}
