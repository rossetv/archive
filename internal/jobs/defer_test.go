package jobs

import (
	"context"
	"testing"
	"time"
)

func TestADeferredJobCountsNoAttemptAndHoldsNothingUp(t *testing.T) {
	q := setup(t, 2)
	ctx := context.Background()
	waiting, err := q.Enqueue(ctx, nil, 1, "ocr", nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.Enqueue(ctx, nil, 2, "ocr", nil)
	if err != nil {
		t.Fatal(err)
	}
	fail := func(j Job, err error) { t.Errorf("job %d failed: %v", j.ID, err) }
	start(t, &Runner{Queue: q, Workers: 1, MaxAttempts: 1, OnFailed: fail, Handlers: map[string]Handler{
		"ocr": func(_ context.Context, j Job) error {
			if j.DocumentID == 1 {
				return Defer(time.Hour)
			}
			return nil
		},
	}})
	waitFor(t, func() bool { st, _, _, _ := state(t, q, other); return st == "done" })
	st, attempts, runAfter, lastErr := state(t, q, waiting)
	if st != "queued" || attempts != 0 || lastErr != "" || runAfter < time.Now().Add(59*time.Minute).Unix() {
		t.Errorf("deferred job: %s, %d attempts, run after %d, error %q", st, attempts, runAfter, lastErr)
	}
}
