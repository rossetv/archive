package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// waiting makes document 1 need a look, with text on its only page.
func waiting(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'why' WHERE id = 1")
	exec(t, s, "INSERT OR REPLACE INTO pages (document_id, page, text, source) VALUES (1, 1, 'Dear Alex', 'layer')")
	return s
}

func TestLooksRightIsRefusedWhileADocumentWaitsForItsRules(t *testing.T) {
	s := waiting(t)
	exec(t, s, "UPDATE documents SET awaiting_rules = 1 WHERE id = 1")
	exec(t, s, "INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (1, 'classify', 1, 1)")
	_, err := s.Confirm(context.Background(), boss, 1)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "choose a collection first") {
		t.Fatalf("confirm: %v", err)
	}
	if got := state(t, s); got != "needs_look/retry/why/0" {
		t.Errorf("refused, but now %s", got)
	}
}

func TestAcceptingADocumentTheAIStoppedIndexesItAndStopsRestartingIt(t *testing.T) {
	s := waiting(t)
	exec(t, s, "UPDATE documents SET ai_blocked = 1 WHERE id = 1")
	woken := false
	s.Wake = func() { woken = true }
	if _, err := s.Confirm(context.Background(), boss, 1); err != nil {
		t.Fatal(err)
	}
	got := one[string](t, s, "SELECT ai_blocked || '/' || (SELECT COALESCE(group_concat(kind), '') FROM jobs WHERE document_id = 1) FROM documents WHERE id = 1")
	if got != "0/embed" || !woken {
		t.Errorf("blocked/jobs %s, woken %v", got, woken)
	}
}

func TestAConfirmationRecordsWhatTheDocumentWaitedFor(t *testing.T) {
	s := waiting(t)
	exec(t, s, "UPDATE documents SET doubt = 1, ai_blocked = 1 WHERE id = 1")
	if _, err := s.Confirm(context.Background(), boss, 1); err != nil {
		t.Fatal(err)
	}
	got := one[string](t, s, "SELECT old FROM history WHERE document_id = 1 AND field = 'confirmed'")
	if got != `{"step":"retry","reason":"why","doubt":true,"blocked":1}` {
		t.Errorf("recorded %s", got)
	}
}

func TestAFileWithNoTextCanBeAcceptedOnceNoJobIsLeft(t *testing.T) {
	s := waiting(t)
	exec(t, s, "DELETE FROM pages WHERE document_id = 1")
	exec(t, s, "INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (1, 'ocr', 1, 1)")
	if _, err := s.Confirm(context.Background(), boss, 1); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "still being read") {
		t.Fatalf("with a job queued: %v", err)
	}
	exec(t, s, "UPDATE jobs SET state = 'failed' WHERE document_id = 1")
	doc, err := s.Confirm(context.Background(), boss, 1)
	if err != nil || doc.Status != "ready" {
		t.Fatalf("with no job left: %q, %v", doc.Status, err)
	}
}

func TestSendingBackAnUnnamedCollectionLeavesTheDocumentWhereItIs(t *testing.T) {
	s := newStore(t)
	exec(t, s, "UPDATE documents SET owner_id = 1, collection_id = 2 WHERE id = 1")
	p := authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Edit}
	unnamed := int64(0)
	if _, err := s.Edit(context.Background(), p, 1, api.PatchRequest{Title: str("Winter bill"), Collection: &unnamed}); err != nil {
		t.Fatal(err)
	}
	if got := one[string](t, s, "SELECT title || '/' || collection_id FROM documents WHERE id = 1"); got != "Winter bill/2" {
		t.Errorf("got %s", got)
	}
}

func TestABulkChangeOrAClearedValueLeavesTheDoubt(t *testing.T) {
	ctx := context.Background()
	cleared := ""
	for name, change := range map[string]func(*Store) error{
		"bulk sender": func(s *Store) error {
			_, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1}, Op: "set_sender", Value: &api.SetRef{Name: "Brand New Ltd"}}, 0)
			return err
		},
		"cleared date": func(s *Store) error {
			_, err := s.Edit(ctx, boss, 1, api.PatchRequest{Date: &cleared})
			return err
		},
		"cleared sender": func(s *Store) error {
			_, err := s.Edit(ctx, boss, 1, api.PatchRequest{Sender: &api.SetRef{}})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := doubted(t)
			if err := change(s); err != nil {
				t.Fatal(err)
			}
			if got := state(t, s); got != doubtedState {
				t.Errorf("after the change: %s", got)
			}
		})
	}
}

func TestAScanNoAICouldReadCanBeAcceptedAndStaysToBeRead(t *testing.T) {
	s := waiting(t)
	exec(t, s, "DELETE FROM pages WHERE document_id = 1")
	exec(t, s, "UPDATE documents SET ai_blocked = 1 WHERE id = 1")
	doc, err := s.Confirm(context.Background(), boss, 1)
	if err != nil || doc.Status != "ready" {
		t.Fatalf("confirm: %q, %v", doc.Status, err)
	}
	got := one[string](t, s, "SELECT ai_blocked || '/' || (SELECT COUNT(*) FROM jobs WHERE document_id = 1) FROM documents WHERE id = 1")
	if got != "1/0" {
		t.Errorf("blocked/jobs %s", got)
	}
}

func TestADocumentFiledWithPagesMissingCanBeAcceptedAndTheAcceptanceUndone(t *testing.T) {
	s := waiting(t)
	exec(t, s, "UPDATE documents SET ai_blocked = 2, missed_pages = '[2]' WHERE id = 1")
	const row = "SELECT status || '/' || ai_blocked || '/' || missed_pages || '/' || (SELECT COUNT(*) FROM jobs WHERE document_id = 1) FROM documents WHERE id = 1"
	doc, err := s.Confirm(context.Background(), boss, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Already indexed, so nothing more is paid for.
	if got := one[string](t, s, row); got != "ready/0/[2]/0" {
		t.Errorf("accepted: %s", got)
	}
	if _, err := s.Undo(context.Background(), boss, doc.History[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := one[string](t, s, row); got != "needs_look/2/[2]/0" {
		t.Errorf("undone: %s", got)
	}
}

func TestLooksRightIsRefusedWhileTheProviderIsBeingRetried(t *testing.T) {
	s := waiting(t)
	exec(t, s, "UPDATE documents SET reason = '"+ReasonProviderDown+"' WHERE id = 1")
	exec(t, s, "INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (1, 'classify', 1, 1)")
	_, err := s.Confirm(context.Background(), boss, 1)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "tries this again by itself") {
		t.Fatalf("confirm: %v", err)
	}
	if got := state(t, s); got != "needs_look/retry/"+ReasonProviderDown+"/0" {
		t.Errorf("refused, but now %s", got)
	}
}

func TestUndoingAnAnswerTakesOffTheMarkItPutOnAValueLeftAsItWas(t *testing.T) {
	none := set("account", api.AttributeChange{Clear: true})
	answer := none
	answer.Confirm = true
	for name, tc := range map[string]struct {
		before []api.PatchRequest
		marked bool
	}{
		"the answer's own mark":         {},
		"a mark from before the answer": {before: []api.PatchRequest{typedID("1234 5678"), none}, marked: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			for _, r := range tc.before {
				do(t, s, 9, r)
			}
			inReview(t, s, 9, `[{"field":"account","why":"two","accounts":[{"ids":["AE-20417"]}]}]`)
			do(t, s, 9, answer)
			undo(t, s, one[int64](t, s, "SELECT MAX(id) FROM history WHERE field = 'confirmed'"))
			if _, byHand := value(t, s, 9, "account"); byHand != tc.marked {
				t.Errorf("marked = %v, want %v", byHand, tc.marked)
			}
		})
	}
}
