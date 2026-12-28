package store

import (
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/jobs"
)

func TestEveryWayOutOfTheTrashBringsBackTheDocumentsJobs(t *testing.T) {
	ctx := context.Background()
	trash := func(t *testing.T, s *Store) api.BulkResponse {
		t.Helper()
		r, err := s.Bulk(ctx, boss, api.BulkRequest{IDs: []int64{1}, Op: "trash"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for name, restore := range map[string]func(*testing.T, *Store){
		"restore": func(t *testing.T, s *Store) {
			trash(t, s)
			if err := s.Restore(ctx, boss, 1); err != nil {
				t.Fatal(err)
			}
		},
		"undo": func(t *testing.T, s *Store) {
			trash(t, s)
			hid := one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = 1 AND field = 'trash'")
			if _, err := s.Undo(ctx, boss, hid); err != nil {
				t.Fatal(err)
			}
		},
		"undo of a bulk trashing": func(t *testing.T, s *Store) {
			if _, err := s.UndoBatch(ctx, boss, trash(t, s).Batch); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			woken := 0
			s.Wake = func() { woken++ }
			if _, err := s.db.W.Exec(`INSERT INTO jobs (document_id, kind, run_after, created_at, updated_at)
				VALUES (1, 'ocr', ?, 1, 1), (8, 'ocr', ?, 1, 1)`, int64(jobs.Parked), int64(jobs.Parked)); err != nil {
				t.Fatal(err)
			}
			restore(t, s)
			if got := one[int64](t, s, "SELECT run_after FROM jobs WHERE document_id = 1"); got > time.Now().Unix() {
				t.Errorf("the restored document's job waits until %d", got)
			}
			if got := one[int64](t, s, "SELECT run_after FROM jobs WHERE document_id = 8"); got != jobs.Parked {
				t.Errorf("a job of a document still in the Trash was brought back")
			}
			if woken == 0 {
				t.Error("the queue was not woken")
			}
		})
	}
}
