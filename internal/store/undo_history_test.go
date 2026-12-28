package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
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

func TestUndoingLooksRightBringsBackWhyTheDocumentWasWaiting(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct{ before, want string }{
		"a doubt":        {"", doubtedState},
		"a missing date": {"UPDATE documents SET step = 'date', reason = 'The date is missing' WHERE id = 1", "needs_look/date/The date is missing/0"},
	} {
		t.Run(name, func(t *testing.T) {
			s := doubted(t)
			if c.before != "" {
				exec(t, s, c.before)
			}
			doc, err := s.Confirm(ctx, boss, 1)
			if err != nil {
				t.Fatal(err)
			}
			h := doc.History[0]
			if h.What != "Marked as looking right" || !h.CanUndo {
				t.Fatalf("entry reads %q, can undo %v", h.What, h.CanUndo)
			}
			if _, err := s.Undo(ctx, boss, h.ID); err != nil {
				t.Fatal(err)
			}
			if got := state(t, s); got != c.want {
				t.Errorf("after undo: %s", got)
			}
		})
	}
}

func TestUndoingLooksRightHandsABlockedDocumentBackToTheAI(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'No key', ai_blocked = 1 WHERE id = 1")
	doc, err := s.Confirm(ctx, boss, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := one[int](t, s, "SELECT ai_blocked FROM documents WHERE id = 1"); n != 1 {
		t.Error("saving the AI settings would no longer start it again")
	}
}

func TestLooksRightCannotBeUndoneOnceTheDocumentHasMovedOn(t *testing.T) {
	ctx := context.Background()
	for name, after := range map[string]string{
		"read again":           "INSERT INTO history (document_id, at, field) VALUES (1, 2000, 'reclassify')",
		"corrected":            `INSERT INTO history (document_id, at, user_id, field, old, new) VALUES (1, 2000, 1, 'title', '"a"', '"b"')`,
		"being processed":      "UPDATE documents SET status = 'processing' WHERE id = 1",
		"an entry from before": "UPDATE history SET old = NULL WHERE field = 'confirmed'",
	} {
		t.Run(name, func(t *testing.T) {
			s := doubted(t)
			doc, err := s.Confirm(ctx, boss, 1)
			if err != nil {
				t.Fatal(err)
			}
			exec(t, s, after)
			before := state(t, s)
			if _, err := s.Undo(ctx, boss, doc.History[0].ID); !errors.Is(err, ErrInvalid) {
				t.Errorf("Undo = %v, want ErrInvalid", err)
			}
			if got := state(t, s); got != before {
				t.Errorf("changed to %s", got)
			}
		})
	}
}

func TestAPartialBatchUndoSaysWhichDocumentsItLeftAndWhy(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	done, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "add_tag", Value: &api.SetRef{Name: "Receipts"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Edit(ctx, boss, 2, api.PatchRequest{RemoveTags: []int64{20}}); err != nil {
		t.Fatal(err)
	}
	// Document 3 has since moved out of this person's reach.
	exec(t, s, "UPDATE documents SET collection_id = 2, owner_id = 2 WHERE id = 3")

	got, left, err := s.UndoBatchSkips(ctx, boss, done.Batch)
	if err != nil {
		t.Fatal(err)
	}
	want := []Skipped{{2, "a later change replaced this one"}, {3, "not found"}}
	if got.Count != 1 || !slices.Equal(left, want) {
		t.Errorf("restored %d, left %v", got.Count, left)
	}
	// Someone who sees none of it learns nothing about what the batch holds.
	stranger := authz.Principal{UserID: 3, Perms: authz.View | authz.Edit}
	if _, left, err := s.UndoBatchSkips(ctx, stranger, done.Batch); err != nil || len(left) != 0 {
		t.Errorf("a stranger: left %v, %v", left, err)
	}
}

func TestABatchUndoNamesADocumentAlreadyRestored(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	done, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1, 2}, Op: "trash"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(ctx, boss, 2); err != nil {
		t.Fatal(err)
	}
	got, left, err := s.UndoBatchSkips(ctx, boss, done.Batch)
	if err != nil || got.Count != 1 || !slices.Equal(left, []Skipped{{2, "already restored"}}) {
		t.Errorf("restored %d, left %v, %v", got.Count, left, err)
	}
	if err := s.MoveToTrash(ctx, boss, 2); err != nil {
		t.Fatal(err)
	}
	if _, left, err = s.UndoBatchSkips(ctx, boss, done.Batch); err != nil || !slices.Contains(left, Skipped{2, "moved to the Trash again later"}) {
		t.Errorf("trashed again: left %v, %v", left, err)
	}
	stranger := authz.Principal{UserID: 3, Perms: authz.View | authz.Restore}
	if _, left, err := s.UndoBatchSkips(ctx, stranger, done.Batch); err != nil || len(left) != 0 {
		t.Errorf("a stranger: left %v, %v", left, err)
	}
}

func TestUndoingAnAcceptanceWithNoJobLeftPromisesNoRetry(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct{ job, want string }{
		"nothing will retry": {"DELETE FROM jobs", "needs_look/retry/The AI provider was unavailable/0"},
		"a job is retrying":  {"", "needs_look/retry/AI provider unavailable, will retry/0"},
	} {
		t.Run(name, func(t *testing.T) {
			s := waiting(t)
			exec(t, s, "UPDATE documents SET reason = 'AI provider unavailable, will retry', ai_blocked = 1 WHERE id = 1")
			doc, err := s.Confirm(ctx, boss, 1)
			if err != nil {
				t.Fatal(err)
			}
			if c.job != "" {
				exec(t, s, c.job)
			}
			if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
				t.Fatal(err)
			}
			if got := state(t, s); got != c.want {
				t.Errorf("after undo: %s", got)
			}
		})
	}
}

// canUndo is what the history offers p on document id's newest entry of field.
func canUndo(t *testing.T, s *Store, p authz.Principal, id int64, field string) (int64, bool) {
	t.Helper()
	doc, err := s.Get(context.Background(), p, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range doc.History {
		if h.Field == field {
			return h.ID, h.CanUndo
		}
	}
	t.Fatalf("no %s entry", field)
	return 0, false
}

func TestUndoIsOfferedOnlyForACollectionThatCanBeReturnedTo(t *testing.T) {
	everything := authz.Principal{UserID: 1, Perms: authz.View | authz.Edit, AllCollections: true}
	for name, old := range map[string]string{
		"renamed since": `{"id":0,"name":"Old name"}`,
		"deleted since": `{"id":77,"name":"Gone"}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			exec(t, s, `INSERT INTO history (document_id, at, user_id, field, old, new)
				VALUES (1, 50, 1, 'collection', '`+old+`', '{"id":1,"name":"Household"}')`)
			id, can := canUndo(t, s, everything, 1, "collection")
			if _, err := s.Undo(context.Background(), everything, id); can || !errors.Is(err, ErrInvalid) {
				t.Errorf("can_undo %v, Undo = %v", can, err)
			}
		})
	}
}

func TestUndoIsOfferedOnlyToThoseItWouldBeAcceptedFrom(t *testing.T) {
	s := newStore(t)
	exec(t, s, `INSERT INTO history (document_id, at, user_id, field, new) VALUES (8, 1000, 1, 'trash', '"trashed"')`)
	editor := authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Edit | authz.Trash}
	if _, can := canUndo(t, s, editor, 8, "trash"); can {
		t.Error("offered to someone who may not restore")
	}
	editor.Perms |= authz.Restore
	if _, can := canUndo(t, s, editor, 8, "trash"); !can {
		t.Error("not offered to someone who may")
	}
	exec(t, s, "UPDATE documents SET trashed_at = 1000 WHERE id = 1")
	if _, can := canUndo(t, s, editor, 1, "sender"); can {
		t.Error("offered on a document in the Trash")
	}
}

func TestAnAcceptanceALaterChangeReplacedIsNotOfferedForUndo(t *testing.T) {
	for name, after := range map[string]string{
		"read again": "INSERT INTO history (document_id, at, field) VALUES (1, 2000, 'reclassify')",
		"corrected":  `INSERT INTO history (document_id, at, user_id, field, old, new) VALUES (1, 2000, 1, 'title', '"a"', '"b"')`,
		"moved on":   "UPDATE documents SET status = 'processing' WHERE id = 1",
		"accepted again after a re-read": `INSERT INTO history (document_id, at, field) VALUES (1, 2000, 'reread');
			INSERT INTO history (document_id, at, user_id, field, old, new) VALUES (1, 3000, 1, 'confirmed', '{"step":"retry"}', NULL)`,
	} {
		t.Run(name, func(t *testing.T) {
			s := doubted(t)
			doc, err := s.Confirm(context.Background(), boss, 1)
			if err != nil {
				t.Fatal(err)
			}
			first := doc.History[0].ID
			exec(t, s, after)
			doc, err = s.Get(context.Background(), boss, 1)
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range doc.History {
				if h.ID == first && h.CanUndo {
					t.Error("offered")
				}
			}
		})
	}
}
