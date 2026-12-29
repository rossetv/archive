package jobs

import (
	"context"
	"testing"
)

func park(t *testing.T, q *Queue, docs ...int64) {
	t.Helper()
	for _, d := range docs {
		if _, err := q.db.W.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = ?`, d); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAParkedJobCountsNoAttemptAndHoldsNothingUp(t *testing.T) {
	q := setup(t, 2)
	ctx := context.Background()
	park(t, q, 2) // the newest, so it is claimed first
	waiting, err := q.Enqueue(ctx, nil, 2, "ocr", nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.Enqueue(ctx, nil, 1, "ocr", nil)
	if err != nil {
		t.Fatal(err)
	}
	fail := func(j Job, err error) { t.Errorf("job %d failed: %v", j.ID, err) }
	start(t, &Runner{Queue: q, Workers: 1, MaxAttempts: 1, OnFailed: fail, Handlers: map[string]Handler{
		"ocr": func(_ context.Context, j Job) error {
			if j.DocumentID == 2 {
				return Park()
			}
			return nil
		},
	}})
	waitFor(t, func() bool { st, _, _, _ := state(t, q, other); return st == "done" })
	st, attempts, runAfter, lastErr := state(t, q, waiting)
	if st != "queued" || attempts != 0 || lastErr != "" || runAfter != Parked {
		t.Errorf("parked job: %s, %d attempts, run after %d, error %q", st, attempts, runAfter, lastErr)
	}
}

func TestAJobWhoseDocumentLeftTheTrashWhileItRanIsNotParked(t *testing.T) {
	q := setup(t, 1)
	id, err := q.Enqueue(context.Background(), nil, 1, "ocr", nil)
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	start(t, &Runner{Queue: q, Workers: 1, Handlers: map[string]Handler{
		"ocr": func(context.Context, Job) error {
			if !ran {
				ran = true
				return Park() // the document was restored after the handler looked
			}
			return nil
		},
	}})
	waitFor(t, func() bool { st, _, _, _ := state(t, q, id); return st == "done" })
}

// A version without parking restores a document and leaves its job as it was.
func TestStartingUpBringsBackParkedJobsOfDocumentsNoLongerInTheTrash(t *testing.T) {
	q := setup(t, 2)
	ctx := context.Background()
	park(t, q, 2)
	for _, d := range []int64{1, 2} {
		if _, err := q.Enqueue(ctx, nil, d, "ocr", nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.db.W.Exec(`UPDATE jobs SET run_after = ?`, int64(Parked)); err != nil {
		t.Fatal(err)
	}
	if err := q.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, runAfter, _ := state(t, q, 1); runAfter != 0 {
		t.Errorf("restored document's job: run after %d", runAfter)
	}
	if _, _, runAfter, _ := state(t, q, 2); runAfter != Parked {
		t.Errorf("trashed document's job: run after %d", runAfter)
	}
}
