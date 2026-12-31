package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// Handler does the work of one job.
type Handler func(ctx context.Context, job Job) error

type kindError struct {
	err       error
	permanent bool
	// giveUpAt, when set, fails the job at its nth error that carries one.
	giveUpAt int
}

func (e *kindError) Error() string { return e.err.Error() }
func (e *kindError) Unwrap() error { return e.err }

// Temporary marks err as worth retrying later. This is the default.
func Temporary(err error) error {
	if err == nil {
		return nil
	}
	return &kindError{err: err}
}

// Permanent marks err as final: the job fails and is not retried.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &kindError{err: err, permanent: true}
}

// Limited marks err as worth a few more tries only: the job fails at its nth
// such error, instead of waiting out the full retry schedule. Tries lost to
// anything else, such as an outage, do not count. Use it for
// errors that will not change by waiting.
func Limited(err error, n int) error {
	if err == nil {
		return nil
	}
	return &kindError{err: err, giveUpAt: n}
}

// Parked is the run_after of a job set aside until something brings it back.
const Parked = 1 << 40

var errPark = errors.New("job parked: its document is in the Trash")

// Park asks for the job to be set aside, without counting an attempt, until its
// document leaves the Trash; Unpark brings it back.
func Park() error { return errPark }

// ErrInterrupted ends a job that was running each time the process stopped
// without finishing it, which suggests the job itself stops the process. A stop
// the runner was asked for does not count.
var ErrInterrupted = errors.New("job interrupted too many times")

// maxCrashes is how many times a job may be found running after a crash
// before it is set aside.
const maxCrashes = 3

func giveUpAt(err error) int {
	var k *kindError
	if errors.As(err, &k) {
		return k.giveUpAt
	}
	return 0
}

func isPermanent(err error) bool {
	var k *kindError
	return errors.As(err, &k) && k.permanent
}

const defaultMaxAttempts = 48

var backoffSteps = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour}

// backoff is the wait before retry number attempt (1-based), +-10% jitter.
func backoff(attempt int) time.Duration {
	d := time.Hour
	if attempt <= len(backoffSteps) {
		d = backoffSteps[attempt-1]
	}
	return d + time.Duration((rand.Float64()*0.2-0.1)*float64(d)) // #nosec G404 -- jitter, not security
}

// Runner runs queued jobs on a fixed number of workers.
type Runner struct {
	Queue    *Queue
	Handlers map[string]Handler
	Workers  int
	// MaxAttempts of temporary failures before a job fails; 0 means 48.
	MaxAttempts int
	// OnRetry runs after a temporary failure was scheduled again.
	OnRetry func(job Job, err error, next time.Time)
	// OnFailed runs after a job failed for good.
	OnFailed func(job Job, err error)

	complained atomic.Int64 // when a failed claim was last logged
}

// complainEvery is how often failed claims are logged: with the disk full, every
// worker fails once a second.
const complainEvery = 10 // seconds

// Run recovers interrupted jobs, then works until ctx ends and in-flight
// handlers have returned. Jobs cancelled mid-way go back to the queue.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.Queue.Recover(ctx); err != nil {
		// Stopped as it started: the next start does this again.
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	var wg sync.WaitGroup
	for range max(r.Workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.work(ctx)
		}()
	}
	wg.Wait()
	return nil
}

func (r *Runner) work(ctx context.Context) {
	q := r.Queue
	for ctx.Err() == nil {
		woken := q.waitCh() // taken before claiming so an enqueue in between is not missed
		job, ok, err := q.next(ctx)
		if err == nil && ok {
			saved := r.handle(ctx, job)
			q.letGo(job.ID)
			if !saved {
				q.lost.Store(true)
			}
			continue
		}
		delay := time.Duration(-1) // block until woken
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			now, last := q.now().Unix(), r.complained.Load()
			if now-last >= complainEvery && r.complained.CompareAndSwap(last, now) {
				slog.Error("job claim failed", "err", err)
			}
			delay = time.Second
		} else if at, has, nerr := q.nextDue(ctx); nerr == nil && has {
			// A job already due may have come due since the claim, with nothing left to wake us.
			delay = max(at.Sub(q.now()), time.Second)
		}
		var timer <-chan time.Time
		var t *time.Timer
		if delay >= 0 {
			t = time.NewTimer(delay)
			timer = t.C
		}
		select {
		case <-ctx.Done():
		case <-woken:
		case <-timer:
		}
		if t != nil {
			t.Stop()
		}
	}
}

// handle runs a job, and reports whether its outcome was saved.
func (r *Runner) handle(ctx context.Context, job Job) (saved bool) {
	h, known := r.Handlers[job.Kind]
	var err error
	switch {
	case !known:
		err = Permanent(errors.New("no handler for job kind " + job.Kind))
	case job.Attempts > r.maxAttempts() || job.crashes() >= maxCrashes:
		// Earlier runs crashed the process; stop before it happens again.
		err = Permanent(ErrInterrupted)
	default:
		err = call(ctx, h, job)
	}
	// The outcome is saved even when ctx ended, or the job would be lost.
	save := context.WithoutCancel(ctx)
	tries, wait := 0, job.Attempts
	if giveUpAt(err) > 0 {
		tries = job.LimitedTries() + 1
		wait = tries
	}
	defer r.Queue.Wake()
	switch {
	case errors.Is(err, errPark):
		job.Attempts--
		saved = r.finish(save, job, "parked", "", nil)
	case err == nil:
		saved = r.finish(save, job, "done", "", nil)
	case ctx.Err() != nil && !isPermanent(err):
		job.Attempts-- // a stop is not a failed attempt
		saved = r.finish(save, job, "queued", "", nil)
	case isPermanent(err) || job.Attempts >= r.maxAttempts() || (tries > 0 && tries >= giveUpAt(err)):
		saved = r.finish(save, job, "failed", err.Error(), nil)
		if r.OnFailed != nil {
			r.OnFailed(job, err)
		}
	default:
		next := r.Queue.now().Add(backoff(wait))
		job.limited = tries
		saved = r.finish(save, job, "queued", err.Error(), &next)
		if r.OnRetry != nil {
			r.OnRetry(job, err, next)
		}
	}
	return saved
}

// call runs the handler, turning a panic into a temporary failure.
func call(ctx context.Context, h Handler, job Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("job handler panicked", "job", job.ID, "kind", job.Kind, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = fmt.Errorf("handler panicked: %v", p)
		}
	}()
	return h(ctx, job)
}

func (r *Runner) maxAttempts() int {
	if r.MaxAttempts > 0 {
		return r.MaxAttempts
	}
	return defaultMaxAttempts
}

// saveRetries and saveBackoff bound how long a failed final save is retried.
const (
	saveRetries = 4
	saveBackoff = 200 * time.Millisecond
)

// finish records the outcome; a non-nil retryAt schedules the next attempt.
// The attempt itself was counted when the job was claimed.
func (r *Runner) finish(ctx context.Context, job Job, state, lastErr string, retryAt *time.Time) (saved bool) {
	var err error
	for i := range saveRetries {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(saveBackoff << (i - 1)):
			}
		}
		if err = r.save(ctx, job, state, lastErr, retryAt); err == nil {
			return true
		}
	}
	slog.Error("job state not saved", "job", job.ID, "err", err)
	return false
}

func (r *Runner) save(ctx context.Context, job Job, state, lastErr string, retryAt *time.Time) error {
	now := r.Queue.now().Unix()
	return r.Queue.db.Write(ctx, func(tx *sql.Tx) error {
		switch {
		case retryAt != nil:
			_, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', run_after = ?, last_error = ?, updated_at = ?,
				payload = CASE WHEN ?4 > 0 THEN json_set(CASE WHEN json_type(payload) = 'object' THEN payload ELSE '{}' END, '$.limited', ?4) ELSE payload END
				WHERE id = ?5`, retryAt.Unix(), lastErr, now, job.limited, job.ID)
			return err
		case state == "failed":
			_, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'failed', last_error = ?, updated_at = ? WHERE id = ?`,
				lastErr, now, job.ID)
			return err
		case state == "parked":
			// Looked at in this write: a restore since the handler ran must not be missed.
			_, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', attempts = ?, updated_at = ?,
				run_after = CASE WHEN EXISTS (SELECT 1 FROM documents d WHERE d.id = jobs.document_id AND d.trashed_at IS NOT NULL) THEN ? ELSE 0 END
				WHERE id = ?`, job.Attempts, now, Parked, job.ID)
			return err
		default:
			_, err := tx.ExecContext(ctx, `UPDATE jobs SET state = ?, attempts = ?, updated_at = ? WHERE id = ?`, state, job.Attempts, now, job.ID)
			return err
		}
	})
}
