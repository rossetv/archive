package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/db"
)

func setup(t *testing.T, docs int) *Queue {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	must := func(q string, a ...any) {
		if _, err := d.W.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	must(`INSERT INTO users (id, email, created_at) VALUES (1, 'a@example.com', 1)`)
	must(`INSERT INTO collections (id, name) VALUES (1, 'Home')`)
	for i := 1; i <= docs; i++ {
		must(`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at)
			VALUES (?, 1, 1, ?, 'upload', 1, 1)`, i, fmt.Sprintf("%064d", i))
	}
	return NewQueue(d)
}

func state(t *testing.T, q *Queue, id int64) (st string, attempts int, runAfter int64, lastErr string) {
	t.Helper()
	err := q.db.R.QueryRow(`SELECT state, attempts, run_after, last_error FROM jobs WHERE id = ?`, id).
		Scan(&st, &attempts, &runAfter, &lastErr)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func start(t *testing.T, r *Runner) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = r.Run(ctx); close(done) }()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func TestEnqueueTwiceReturnsTheSameJob(t *testing.T) {
	q := setup(t, 1)
	ctx := context.Background()
	a, err := q.Enqueue(ctx, nil, 1, "ocr", map[string]int{"n": 1})
	if err != nil {
		t.Fatal(err)
	}
	b, err := q.Enqueue(ctx, nil, 1, "ocr", nil)
	if err != nil || a != b {
		t.Fatalf("a=%d b=%d err=%v", a, b, err)
	}
	c, _ := q.Enqueue(ctx, nil, 1, "ai", nil)
	if c == a {
		t.Fatal("different kind must be a different job")
	}
	var n int
	_ = q.db.R.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n)
	if n != 2 {
		t.Fatalf("rows = %d", n)
	}
}

func TestEnqueueInCallerTransactionRollsBackWithIt(t *testing.T) {
	q := setup(t, 1)
	boom := errors.New("boom")
	err := q.db.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := q.Enqueue(context.Background(), tx, 1, "ocr", nil); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	var n int
	_ = q.db.R.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n)
	if n != 0 {
		t.Fatal("job survived rollback")
	}
}

func TestEveryJobRunsExactlyOnceAcrossWorkers(t *testing.T) {
	const n = 20
	q := setup(t, n)
	var mu sync.Mutex
	seen := map[int64]int{}
	r := &Runner{Queue: q, Workers: 5, Handlers: map[string]Handler{"k": func(_ context.Context, j Job) error {
		mu.Lock()
		seen[j.ID]++
		mu.Unlock()
		return nil
	}}}
	for i := 1; i <= n; i++ {
		if _, err := q.Enqueue(context.Background(), nil, int64(i), "k", nil); err != nil {
			t.Fatal(err)
		}
	}
	start(t, r)
	waitFor(t, func() bool {
		var done int
		_ = q.db.R.QueryRow(`SELECT COUNT(*) FROM jobs WHERE state = 'done'`).Scan(&done)
		return done == n
	})
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != n {
		t.Fatalf("ran %d distinct jobs", len(seen))
	}
	for id, c := range seen {
		if c != 1 {
			t.Fatalf("job %d ran %d times", id, c)
		}
	}
}

func TestTemporaryFailureRetriesWithBackoffThenSucceeds(t *testing.T) {
	q := setup(t, 1)
	base := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	var offset atomic.Int64 // seconds the test clock has moved
	q.now = func() time.Time { return base.Add(time.Duration(offset.Load()) * time.Second) }
	var calls atomic.Int32
	var retried atomic.Pointer[time.Time]
	r := &Runner{Queue: q, Workers: 1,
		OnRetry: func(_ Job, _ error, next time.Time) { retried.Store(&next) },
		Handlers: map[string]Handler{"k": func(context.Context, Job) error {
			if calls.Add(1) == 1 {
				return errors.New("provider down")
			}
			return nil
		}}}
	id, _ := q.Enqueue(context.Background(), nil, 1, "k", nil)
	start(t, r)
	waitFor(t, func() bool { return retried.Load() != nil })
	st, attempts, runAfter, lastErr := state(t, q, id)
	wait := time.Duration(runAfter-base.Unix()) * time.Second
	if st != "queued" || attempts != 1 || lastErr != "provider down" || wait < 27*time.Second || wait > 33*time.Second {
		t.Fatalf("state=%s attempts=%d wait=%v err=%q", st, attempts, wait, lastErr)
	}
	// Time passes: the retry becomes due and succeeds.
	offset.Store(60)
	q.Wake()
	waitFor(t, func() bool { s, _, _, _ := state(t, q, id); return s == "done" })
}

func TestBackoffGrowsThenStaysHourly(t *testing.T) {
	want := []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, time.Hour, time.Hour}
	for i, w := range want {
		got := backoff(i + 1)
		if got < w*9/10 || got > w*11/10 {
			t.Errorf("attempt %d: %v not within 10%% of %v", i+1, got, w)
		}
	}
}

func TestPermanentFailureStopsAndReports(t *testing.T) {
	q := setup(t, 1)
	var calls atomic.Int32
	var failed atomic.Pointer[error]
	r := &Runner{Queue: q, Workers: 1,
		OnFailed: func(_ Job, err error) { failed.Store(&err) },
		Handlers: map[string]Handler{"k": func(context.Context, Job) error {
			calls.Add(1)
			return Permanent(errors.New("unreadable file"))
		}}}
	id, _ := q.Enqueue(context.Background(), nil, 1, "k", nil)
	start(t, r)
	waitFor(t, func() bool { return failed.Load() != nil })
	st, _, _, lastErr := state(t, q, id)
	if st != "failed" || lastErr != "unreadable file" || calls.Load() != 1 {
		t.Fatalf("state=%s err=%q calls=%d", st, lastErr, calls.Load())
	}
}

func TestTemporaryFailureGivesUpAtMaxAttempts(t *testing.T) {
	q := setup(t, 1)
	var failed atomic.Bool
	r := &Runner{Queue: q, Workers: 1, MaxAttempts: 1,
		OnFailed: func(Job, error) { failed.Store(true) },
		Handlers: map[string]Handler{"k": func(context.Context, Job) error { return errors.New("down") }}}
	id, _ := q.Enqueue(context.Background(), nil, 1, "k", nil)
	start(t, r)
	waitFor(t, failed.Load)
	if st, _, _, _ := state(t, q, id); st != "failed" {
		t.Fatal(st)
	}
}

func TestRunRequeuesJobsLeftRunningByACrash(t *testing.T) {
	q := setup(t, 1)
	id, _ := q.Enqueue(context.Background(), nil, 1, "k", nil)
	if _, ok, err := q.claim(context.Background()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if st, _, _, _ := state(t, q, id); st != "running" {
		t.Fatal(st)
	}
	ran := make(chan struct{}, 1)
	start(t, &Runner{Queue: q, Workers: 1, Handlers: map[string]Handler{"k": func(context.Context, Job) error {
		ran <- struct{}{}
		return nil
	}}})
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("interrupted job did not resume")
	}
}

func TestIdleWorkersWakeOnEnqueue(t *testing.T) {
	q := setup(t, 1)
	ran := make(chan struct{}, 1)
	start(t, &Runner{Queue: q, Workers: 3, Handlers: map[string]Handler{"k": func(context.Context, Job) error {
		ran <- struct{}{}
		return nil
	}}})
	time.Sleep(50 * time.Millisecond) // let the workers go idle
	if _, err := q.Enqueue(context.Background(), nil, 1, "k", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("enqueue did not wake a worker")
	}
}

func TestPanickingHandlerIsRetriedThenFailsAtTheLimit(t *testing.T) {
	q := setup(t, 1)
	var failed atomic.Bool
	var retried atomic.Int64
	r := &Runner{Queue: q, Workers: 1, MaxAttempts: 2,
		OnRetry:  func(Job, error, time.Time) { retried.Add(1) },
		OnFailed: func(Job, error) { failed.Store(true) },
		Handlers: map[string]Handler{"k": func(context.Context, Job) error { panic("boom") }}}
	id, _ := q.Enqueue(context.Background(), nil, 1, "k", nil)
	start(t, r)
	waitFor(t, func() bool { return retried.Load() == 1 })
	if st, n, _, _ := state(t, q, id); st != "queued" || n != 1 {
		t.Fatal(st, n)
	}
	// make the retry due now
	if _, err := q.db.W.Exec(`UPDATE jobs SET run_after = 0`); err != nil {
		t.Fatal(err)
	}
	q.Wake()
	waitFor(t, failed.Load)
	if st, n, _, _ := state(t, q, id); st != "failed" || n != 2 {
		t.Fatal(st, n)
	}
}

func TestCrashedJobsUseUpAttemptsAcrossRecover(t *testing.T) {
	q := setup(t, 1)
	ctx := context.Background()
	id, _ := q.Enqueue(ctx, nil, 1, "k", nil)
	for range 2 { // two runs that never finished
		if _, ok, err := q.claim(ctx); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if err := q.Recover(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, n, _, _ := state(t, q, id); n != 2 {
		t.Fatalf("attempts=%d", n)
	}
	var failed atomic.Bool
	var ran atomic.Bool
	start(t, &Runner{Queue: q, Workers: 1, MaxAttempts: 2,
		OnFailed: func(Job, error) { failed.Store(true) },
		Handlers: map[string]Handler{"k": func(context.Context, Job) error { ran.Store(true); return nil }}})
	waitFor(t, failed.Load)
	if st, _, _, _ := state(t, q, id); st != "failed" || ran.Load() {
		t.Fatalf("state=%s ran=%v", st, ran.Load())
	}
}

func TestStopRequeuesInFlightJobWithoutCountingAttempt(t *testing.T) {
	q := setup(t, 1)
	started := make(chan struct{})
	id, _ := q.Enqueue(context.Background(), nil, 1, "k", nil)
	var failed atomic.Bool
	r := &Runner{Queue: q, Workers: 1, OnFailed: func(Job, error) { failed.Store(true) },
		Handlers: map[string]Handler{"k": func(ctx context.Context, _ Job) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}}}
	stop := start(t, r)
	<-started
	stop()
	st, attempts, _, _ := state(t, q, id)
	if st != "queued" || attempts != 0 || failed.Load() {
		t.Fatalf("state=%s attempts=%d failed=%v", st, attempts, failed.Load())
	}
}

func TestStoppedAsItStartsIsNoFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (&Runner{Queue: setup(t, 1)}).Run(ctx); err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestPruneDoneKeepsRecentAndUnfinished(t *testing.T) {
	q := setup(t, 2)
	ctx := context.Background()
	old, _ := q.Enqueue(ctx, nil, 1, "k", nil)
	fresh, _ := q.Enqueue(ctx, nil, 2, "k", nil)
	now := q.now().Unix()
	for id, at := range map[int64]int64{old: now - 7200, fresh: now} {
		if _, err := q.db.W.Exec(`UPDATE jobs SET state = 'done', updated_at = ? WHERE id = ?`, at, id); err != nil {
			t.Fatal(err)
		}
	}
	n, err := q.PruneDone(ctx, time.Hour)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var left int64
	_ = q.db.R.QueryRow(`SELECT id FROM jobs`).Scan(&left)
	if left != fresh {
		t.Fatal(left)
	}
}

func TestPruneDoneLeavesTheJobsOfAPaperThatWaits(t *testing.T) {
	q := setup(t, 1)
	ctx := context.Background()
	if _, err := q.Enqueue(ctx, nil, 1, "k", nil); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"UPDATE documents SET held = 1", "UPDATE jobs SET state = 'done', updated_at = 0"} {
		if _, err := q.db.W.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := q.PruneDone(ctx, time.Hour); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestLimiterCapsConcurrencyAndResizes(t *testing.T) {
	l := NewLimiter(2)
	ctx := context.Background()
	_ = l.Acquire(ctx)
	_ = l.Acquire(ctx)
	got := make(chan struct{}, 3)
	for range 3 {
		go func() { _ = l.Acquire(ctx); got <- struct{}{} }()
	}
	select {
	case <-got:
		t.Fatal("third holder got in over the cap")
	case <-time.After(50 * time.Millisecond):
	}
	l.SetLimit(4) // raising frees two waiters at once
	for range 2 {
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatal("resize did not release waiters")
		}
	}
	select {
	case <-got:
		t.Fatal("fifth holder got in over the new cap")
	case <-time.After(50 * time.Millisecond):
	}
	l.Release()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("release did not admit the waiter")
	}
}

func TestLimiterAcquireHonoursCancellation(t *testing.T) {
	l := NewLimiter(1)
	_ = l.Acquire(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := l.Acquire(ctx); err == nil {
		t.Fatal("acquired over the cap")
	}
	l.Release()
	if err := l.Acquire(context.Background()); err != nil { // cancelled waiter left no ghost slot
		t.Fatal(err)
	}
}

func TestJobFoundRunningAfterThreeCrashesIsSetAside(t *testing.T) {
	q := setup(t, 1)
	ctx := context.Background()
	id, _ := q.Enqueue(ctx, nil, 1, "k", []string{"keep"})
	for range 3 {
		if _, ok, err := q.claim(ctx); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if err := q.Recover(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var failedErr atomic.Value
	var ran atomic.Bool
	start(t, &Runner{Queue: q, Workers: 1,
		OnFailed: func(_ Job, err error) { failedErr.Store(err) },
		Handlers: map[string]Handler{"k": func(context.Context, Job) error { ran.Store(true); return nil }}})
	waitFor(t, func() bool { return failedErr.Load() != nil })
	if err := failedErr.Load().(error); !errors.Is(err, ErrInterrupted) || ran.Load() {
		t.Fatalf("err=%v ran=%v", err, ran.Load())
	}
	if st, _, _, _ := state(t, q, id); st != "failed" {
		t.Fatal(st)
	}
}

func TestJobThatCrashedTwiceStillRuns(t *testing.T) {
	q := setup(t, 1)
	ctx := context.Background()
	q.Enqueue(ctx, nil, 1, "k", nil) //nolint:errcheck // test setup
	for range 2 {
		if _, ok, err := q.claim(ctx); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if err := q.Recover(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var ran atomic.Bool
	start(t, &Runner{Queue: q, Workers: 1,
		Handlers: map[string]Handler{"k": func(context.Context, Job) error { ran.Store(true); return nil }}})
	waitFor(t, ran.Load)
}

func crashesOf(t *testing.T, q *Queue, id int64) int {
	t.Helper()
	var n int
	if err := q.db.R.QueryRow(`SELECT coalesce(json_extract(payload, '$.crashes'), 0) FROM jobs WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCrashIsCountedOnlyAgainstTheJobThatWasRunningAlone(t *testing.T) {
	q := setup(t, 2)
	ctx := context.Background()
	bystander, _ := q.Enqueue(ctx, nil, 1, "k", nil)
	culprit, _ := q.Enqueue(ctx, nil, 2, "k", nil)
	// Both were running together when the process died, and again the next time:
	// one crash alone holds nothing back.
	for range 2 {
		for range 2 {
			if _, ok, _ := q.claim(ctx); !ok {
				t.Fatal("no job to claim")
			}
		}
		if err := q.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		if crashesOf(t, q, culprit)+crashesOf(t, q, bystander) != 0 {
			t.Fatal("a crash with two jobs running was counted on one of them")
		}
	}
	for range 3 { // from now the suspect runs alone, so each crash is its own
		j, ok, _ := q.claim(ctx)
		if !ok || j.ID != culprit {
			t.Fatalf("claimed %v %v, want the newest document's job alone", j.ID, ok)
		}
		if _, ok, _ := q.claim(ctx); ok {
			t.Fatal("a second job started beside a suspect one")
		}
		if err := q.Recover(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := crashesOf(t, q, culprit); got != 3 {
		t.Fatalf("crashes on the culprit = %d, want 3", got)
	}
	var failed atomic.Value
	var ran atomic.Int64
	start(t, &Runner{Queue: q, Workers: 2,
		OnFailed: func(j Job, err error) { failed.Store(j.ID) },
		Handlers: map[string]Handler{"k": func(_ context.Context, j Job) error { ran.Add(j.ID); return nil }}})
	waitFor(t, func() bool {
		st, _, _, _ := state(t, q, bystander)
		return st == "done" && failed.Load() == culprit
	})
	if ran.Load() != bystander {
		t.Fatalf("handlers ran for jobs worth %d, want only the bystander", ran.Load())
	}
}

func TestStopDoesNotCountACrash(t *testing.T) {
	q := setup(t, 1)
	started := make(chan struct{})
	id, _ := q.Enqueue(context.Background(), nil, 1, "k", nil)
	stop := start(t, &Runner{Queue: q, Workers: 1, Handlers: map[string]Handler{"k": func(ctx context.Context, _ Job) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}})
	<-started
	stop()
	if err := q.Recover(context.Background()); err != nil { // the restart
		t.Fatal(err)
	}
	if st, n, _, _ := state(t, q, id); st != "queued" || n != 0 || crashesOf(t, q, id) != 0 {
		t.Fatalf("state=%s attempts=%d crashes=%d", st, n, crashesOf(t, q, id))
	}
}

func TestLimitedErrorFailsAfterItsAttemptsNotTheLongSchedule(t *testing.T) {
	q := setup(t, 1)
	id, _ := q.Enqueue(context.Background(), nil, 1, "k", nil)
	var failed atomic.Bool
	var calls atomic.Int32
	start(t, &Runner{Queue: q, Workers: 1, OnFailed: func(Job, error) { failed.Store(true) },
		Handlers: map[string]Handler{"k": func(context.Context, Job) error {
			calls.Add(1)
			return Limited(errors.New("bad file"), 1)
		}}})
	waitFor(t, failed.Load)
	if st, n, _, _ := state(t, q, id); st != "failed" || n != 1 || calls.Load() != 1 {
		t.Fatalf("state=%s attempts=%d calls=%d", st, n, calls.Load())
	}
}

func TestPruneDoneDropsFailedJobsAfterThirtyDays(t *testing.T) {
	q := setup(t, 3)
	ctx := context.Background()
	now := q.now().Unix()
	var ids [3]int64
	for i := range ids {
		ids[i], _ = q.Enqueue(ctx, nil, int64(i+1), "k", nil)
	}
	for i, at := range []int64{now - 31*86400, now - 29*86400, now - 31*86400} {
		state := "failed"
		if i == 2 {
			state = "queued" // unfinished jobs are never pruned
		}
		if _, err := q.db.W.Exec(`UPDATE jobs SET state = ?, updated_at = ? WHERE id = ?`, state, at, ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	n, err := q.PruneDone(ctx, time.Hour)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestNothingStartsWhileAJobMarkedToRunAloneIsDueOrRunning(t *testing.T) {
	q := setup(t, 3)
	ctx := context.Background()
	other, _ := q.Enqueue(ctx, nil, 2, "k", nil)
	alone, _ := q.Enqueue(ctx, nil, 1, "k", map[string]bool{"solo": true})

	// The newer document's job is held back while the solo one is due.
	j, ok, err := q.claim(ctx)
	if err != nil || !ok || j.ID != alone {
		t.Fatalf("claimed %v %v %v, want the solo job first", j.ID, ok, err)
	}
	// And nothing else starts while it runs.
	if j, ok, _ := q.claim(ctx); ok {
		t.Fatalf("job %d started beside a job running alone", j.ID)
	}
	if _, err := q.db.W.Exec(`UPDATE jobs SET state = 'done' WHERE id = ?`, alone); err != nil {
		t.Fatal(err)
	}
	if j, ok, _ := q.claim(ctx); !ok || j.ID != other {
		t.Fatalf("claimed %v %v, want the other job once the solo one is done", j.ID, ok)
	}
	// A solo job runs only when nothing else is running.
	if _, err := q.Enqueue(ctx, nil, 3, "k", map[string]bool{"solo": true}); err != nil {
		t.Fatal(err)
	}
	if j, ok, _ := q.claim(ctx); ok {
		t.Fatalf("solo job %d started beside a running job", j.ID)
	}
}
