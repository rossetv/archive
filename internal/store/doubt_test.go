package store

import (
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
)

// doubted makes document 1 one the AI was unsure about.
func doubted(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	s.Now = time.Now // the fixture's 1970 clock would refuse these dates
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'The sender is a guess' WHERE id = 1")
	exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 1")
	return s
}

func exec(t *testing.T, s *Store, q string) {
	t.Helper()
	if _, err := s.db.W.Exec(q); err != nil {
		t.Fatal(err)
	}
}

func state(t *testing.T, s *Store) string {
	t.Helper()
	return one[string](t, s, "SELECT status || '/' || step || '/' || reason || '/' || doubt FROM documents WHERE id = 1")
}

const settledState, doubtedState = "ready///0", "needs_look/retry/The sender is a guess/1"

func TestCorrectingADoubtedDocumentSettlesItAndUndoBringsTheDoubtBack(t *testing.T) {
	ctx := context.Background()
	for name, patch := range map[string]api.PatchRequest{
		"title":  {Title: str("Winter bill")},
		"date":   {Date: str("2026-02-03")},
		"sender": {Sender: &api.SetRef{Name: "Brand New Ltd"}},
		"type":   {Type: &api.SetRef{Name: "Invoice"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := doubted(t)
			doc, err := s.Edit(ctx, boss, 1, patch)
			if err != nil {
				t.Fatal(err)
			}
			if got := state(t, s); got != settledState {
				t.Fatalf("after the correction: %s", got)
			}
			if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
				t.Fatal(err)
			}
			if got := state(t, s); got != doubtedState {
				t.Errorf("after undo: %s", got)
			}
		})
	}
}

func TestOnlyACorrectionOfADoubtSettlesIt(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		before string
		patch  api.PatchRequest
	}{
		"a note":                  {"", api.PatchRequest{Note: str("seen")}},
		"a person":                {"", api.PatchRequest{AddPeople: []api.SetRef{{Name: "Robin"}}}},
		"reading failed instead":  {"UPDATE documents SET reason = 'Some pages could not be read' WHERE id = 1", api.PatchRequest{Title: str("x")}},
		"being read again failed": {"UPDATE documents SET status = 'processing' WHERE id = 1; UPDATE documents SET status = 'needs_look' WHERE id = 1", api.PatchRequest{Title: str("x")}},
	} {
		t.Run(name, func(t *testing.T) {
			s := doubted(t)
			if c.before != "" {
				exec(t, s, c.before)
			}
			if _, err := s.Edit(ctx, boss, 1, c.patch); err != nil {
				t.Fatal(err)
			}
			if got := one[string](t, s, "SELECT status FROM documents WHERE id = 1"); got != "needs_look" {
				t.Errorf("status %s", got)
			}
		})
	}
}

func TestUndoAfterAReReadKeepsTheNewJudgement(t *testing.T) {
	ctx := context.Background()
	s := doubted(t)
	doc, err := s.Edit(ctx, boss, 1, api.PatchRequest{Title: str("Winter bill")})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, s, "INSERT INTO history (document_id, at, field) VALUES (1, 2000, 'reclassify')")
	if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := state(t, s); got != settledState {
		t.Errorf("after undo: %s", got)
	}
}

func TestCorrectingADoubtedDocumentAsOneChangeSettlesItAndUndoBringsTheDoubtBack(t *testing.T) {
	ctx := context.Background()
	s := doubted(t)
	_, batch, err := s.EditAsOne(ctx, boss, 1, api.PatchRequest{Title: str("Winter bill")})
	if err != nil {
		t.Fatal(err)
	}
	if got := state(t, s); got != settledState {
		t.Fatalf("after the correction: %s", got)
	}
	if _, err := s.UndoBatch(ctx, boss, batch); err != nil {
		t.Fatal(err)
	}
	if got := state(t, s); got != doubtedState {
		t.Errorf("after undo: %s", got)
	}
}

func TestABulkEditLeavesADoubtedDocumentWaiting(t *testing.T) {
	s := doubted(t)
	if _, err := s.Bulk(context.Background(), boss, api.BulkRequest{IDs: []int64{1}, Op: "set_sender", Value: &api.SetRef{Name: "Brand New Ltd"}}, 0); err != nil {
		t.Fatal(err)
	}
	if got := state(t, s); got != doubtedState {
		t.Errorf("after the bulk edit: %s", got)
	}
}
