package jobs

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestAJobComingDueJustAfterTheClaimStillRuns(t *testing.T) {
	q := setup(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	id, err := q.Enqueue(ctx, nil, 1, "ocr", nil)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1_000_000, 0)
	if _, err := q.db.W.Exec(`UPDATE jobs SET run_after = ?`, base.Unix()+1); err != nil {
		t.Fatal(err)
	}
	// The claim reads the clock just before the job is due, all later reads just after.
	var reads atomic.Int64
	q.now = func() time.Time {
		if reads.Add(1) == 1 {
			return base
		}
		return base.Add(time.Second)
	}
	r := &Runner{Queue: q, Handlers: map[string]Handler{"ocr": func(context.Context, Job) error { return nil }}}
	done := make(chan struct{})
	go func() { r.work(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, func() bool { st, _, _, _ := state(t, q, id); return st == "done" })
}
