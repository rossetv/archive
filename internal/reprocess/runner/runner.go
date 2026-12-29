// Package runner carries the reprocessing runs on: it sends their documents to
// the AI, at half price in batches where it can, takes the answers in, has the
// pipeline use them and ends the runs. All it must remember is in the database,
// so it can stop at any moment and go on.
package runner

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync/atomic"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/reprocess"
)

const (
	mostTries  = 3
	waitLimit  = 6 * time.Hour
	usedALook  = 50
	rememberAt = 1000 // calls, past which ai_use is halved

	running = "running"

	// A try counted: the document waits again, until it has had them all.
	countTry = `state = IIF(tries + 1 >= 3, 'unanswered', 'waiting'), tries = tries + 1`
)

// Runner is the one loop over the runs. Its waits are set by New and may be
// changed before Run.
type Runner struct {
	Service *reprocess.Service

	Idle      time.Duration // with nothing to do, unless woken
	FirstLook time.Duration // at a batch after sending it
	MaxLook   time.Duration // between looks at a batch
	FindFor   time.Duration // after which a batch nobody knows was never made
	DeleteFor time.Duration // a failing delete is tried
	Retry     time.Duration // before a failed document or delete is tried again
	RateWait  time.Duration // after the provider says it has too much
	DownFirst time.Duration // for a provider that is down, doubling
	DownMax   time.Duration
	KeyWait   time.Duration // without a key or credit
	Busy      time.Duration // while jobs are due

	wake  chan struct{}
	woken atomic.Bool

	rests map[int64]rest
	// unheard is when each batch with no reply was first looked for, by token.
	unheard map[string]time.Time
	// asked is when each document was first asked to wait, by run and document.
	asked map[[2]int64]time.Time
	caps  map[string]*limit // by provider and model
}

// rest keeps a run from sending until it is over.
type rest struct {
	until time.Time
	pause time.Duration
	why   string
}

// limit is what a provider would take of a model's documents at once.
type limit struct {
	most    int
	refused bool // once, by Anthropic, whose refusal may be no more than a rate limit
	until   time.Time
	ended   bool // wait for a batch to end
}

// New is a runner over the service's runs.
func New(s *reprocess.Service) *Runner {
	return &Runner{
		Service: s,
		Idle:    5 * time.Minute, FirstLook: 2 * time.Second, MaxLook: time.Minute,
		FindFor: 10 * time.Minute, DeleteFor: 24 * time.Hour, Retry: time.Minute, RateWait: time.Minute,
		DownFirst: time.Minute, DownMax: 15 * time.Minute, KeyWait: 5 * time.Minute,
		Busy: 2 * time.Second,
		wake: make(chan struct{}, 1), rests: map[int64]rest{}, unheard: map[string]time.Time{}, asked: map[[2]int64]time.Time{}, caps: map[string]*limit{},
	}
}

// Wake tells the loop there is work, or that Settings changed. It never blocks.
func (r *Runner) Wake() {
	r.woken.Store(true)
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run carries the runs on until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	for ctx.Err() == nil {
		wait := r.look(ctx)
		if wait == 0 {
			continue
		}
		select {
		case <-ctx.Done():
		case <-r.wake:
		case <-time.After(wait):
		}
	}
}

func (r *Runner) now() time.Time {
	if r.Service.Now != nil {
		return r.Service.Now()
	}
	return time.Now()
}

// guarded runs one step, turning a panic into an error: the loop must not end
// the program, nor meet the same thing at once.
func guarded(f func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			slog.Error("reprocessing panicked", "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return f()
}

// look goes once over every batch and run, and says how long to wait before the
// next: 0 to go on at once. Each run does a bounded piece, so they take turns.
func (r *Runner) look(ctx context.Context) time.Duration {
	p := &pass{wait: r.Idle}
	step := func(what string, id int64, f func() error) {
		if ctx.Err() != nil {
			return
		}
		if err := guarded(f); err != nil && ctx.Err() == nil {
			slog.Warn("reprocessing: "+what, "id", id, "err", err)
			p.within(r.Retry)
		}
	}
	step("could not read what is left over", 0, func() error { return r.tidy(ctx) })

	open, err := r.Service.Open(ctx)
	if err != nil {
		slog.Warn("reprocessing: could not read the runs", "err", err)
		return r.Retry
	}
	for _, run := range open {
		step("could not check the rule", run.ID, func() error {
			return r.Service.DB.Write(ctx, func(tx *sql.Tx) error {
				_, err := r.Service.Guard(ctx, tx, run)
				return err
			})
		})
	}

	batches, err := r.batches(ctx)
	if err != nil {
		slog.Warn("reprocessing: could not read the batches", "err", err)
		return r.Retry
	}
	for _, b := range batches {
		step("could not look at a batch", b.id, func() error { return r.lookAt(ctx, p, b) })
	}

	// Read again: the looks may have ended some.
	open, err = r.Service.Open(ctx)
	if err != nil {
		slog.Warn("reprocessing: could not read the runs", "err", err)
		return r.Retry
	}
	for _, run := range open {
		if run.State != running {
			continue
		}
		step("could not go on with a run", run.ID, func() error { return r.goOn(ctx, p, run) })
	}
	if p.moved {
		return 0
	}
	return p.wait
}

// pass is what one look found out: whether to go on at once, and else how long
// to wait.
type pass struct {
	moved bool
	wait  time.Duration
}

func (p *pass) within(d time.Duration) { p.wait = min(p.wait, max(d, time.Second)) }

// tidy settles what a stop or a change of Settings left.
func (r *Runner) tidy(ctx context.Context) error {
	if r.woken.Swap(false) {
		for id, rs := range r.rests {
			if rs.why == "down" {
				continue
			}
			delete(r.rests, id)
			if _, err := r.Service.DB.W.ExecContext(ctx, `UPDATE reprocess_batches SET look_at = 0 WHERE run_id = ?`, id); err != nil {
				return err
			}
		}
	}
	// A single call the program stopped during may be billed, so only the person
	// may have it sent again.
	_, err := r.Service.DB.W.ExecContext(ctx, `UPDATE reprocess_documents
		SET state = 'unanswered', tries = tries + 1 WHERE state = 'sent' AND batch_id IS NULL`)
	return err
}

// goOn uses what is answered, sends what waits and ends a run with neither.
func (r *Runner) goOn(ctx context.Context, p *pass, run reprocess.Run) error {
	if run.Way == "origin" {
		if err := r.looks(ctx, p, run); err != nil {
			return err
		}
		return r.finish(ctx, p, run)
	}
	if err := r.use(ctx, p, run); err != nil {
		return err
	}
	rs := r.rests[run.ID]
	if wait := rs.until.Sub(r.now()); wait > 0 {
		p.within(wait)
	} else if ok, err := r.turn(ctx, run); err != nil {
		return err
	} else if ok {
		if run.Rate == "full" {
			err = r.call(ctx, p, run)
		} else {
			err = r.send(ctx, p, run)
		}
		if err != nil {
			return err
		}
	}
	return r.finish(ctx, p, run)
}

// turn reports whether the run may send now, and tells on it while it may not.
// It waits for an older running run that shares a detail, which may still change
// what it would ask about, unless that one rests for want of a key or credit,
// which may never end by itself, and for any running one that shares a detail and has
// an answer it paid for still to come or be written, which a change made here
// would make worthless. Neither gate holds what is out, so no two runs ever wait
// for each other.
func (r *Runner) turn(ctx context.Context, run reprocess.Run) (bool, error) {
	open, err := r.Service.Open(ctx)
	if err != nil {
		return false, err
	}
	for _, o := range open {
		if o.ID == run.ID || o.State != running ||
			!slices.ContainsFunc(run.Scope.Details, func(d string) bool { return slices.Contains(o.Scope.Details, d) }) {
			continue
		}
		wait := o.ID < run.ID && o.Resting != "key" && o.Resting != "billing"
		if !wait {
			if err := r.Service.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM reprocess_documents
				WHERE run_id = ? AND state IN ('sent', 'answered'))`, o.ID).Scan(&wait); err != nil {
				return false, err
			}
		}
		if !wait {
			continue
		}
		// One with work of its own out is still going on, so it says nothing.
		_, err := r.Service.DB.W.ExecContext(ctx, `UPDATE reprocess_runs SET resting = 'other'
			WHERE id = ?1 AND state = 'running' AND resting <> 'other'
			AND EXISTS (SELECT 1 FROM reprocess_documents WHERE run_id = ?1 AND state = 'waiting')
			AND NOT EXISTS (SELECT 1 FROM reprocess_documents WHERE run_id = ?1 AND state IN ('sent', 'answered'))`, run.ID)
		return false, err
	}
	if run.Resting == "other" {
		_, err = r.Service.DB.W.ExecContext(ctx, `UPDATE reprocess_runs SET resting = '' WHERE id = ? AND resting = 'other'`, run.ID)
	}
	return true, err
}

// finish ends a run with nothing left to do, and notes when a document that was
// put off is due.
func (r *Runner) finish(ctx context.Context, p *pass, run reprocess.Run) error {
	var left int
	var due sql.NullInt64
	err := r.Service.DB.R.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM reprocess_documents WHERE run_id = ?1 AND state IN ('waiting', 'sent', 'answered'))
		+ (SELECT count(*) FROM reprocess_batches WHERE run_id = ?1 AND state IN ('sending', 'sent', 'cancelling')),
		(SELECT min(after) FROM reprocess_documents WHERE run_id = ?1 AND state IN ('waiting', 'answered') AND after > ?2)`,
		run.ID, r.now().Unix()).Scan(&left, &due)
	if err != nil {
		return err
	}
	if due.Valid {
		p.within(time.Unix(due.Int64, 0).Sub(r.now()))
	}
	if left > 0 {
		return nil
	}
	delete(r.rests, run.ID)
	p.moved = true
	return r.Service.DB.Write(ctx, func(tx *sql.Tx) error {
		// Carry on or Try again may have come meanwhile.
		now, err := reprocess.Get(ctx, tx, run.ID)
		if err != nil || now.State != running {
			return err
		}
		return r.Service.End(ctx, tx, run.ID, "")
	})
}

// may reports, inside a write, whether the run still runs under its rule.
func (r *Runner) may(ctx context.Context, tx *sql.Tx, run reprocess.Run) (bool, error) {
	ok, err := r.Service.Guard(ctx, tx, run)
	if err != nil || !ok {
		return false, err
	}
	now, err := reprocess.Get(ctx, tx, run.ID)
	return err == nil && now.State == running, err
}

func (r *Runner) mayNow(ctx context.Context, run reprocess.Run) (ok bool, err error) {
	err = r.Service.DB.Write(ctx, func(tx *sql.Tx) error {
		ok, err = r.may(ctx, tx, run)
		return err
	})
	return ok, err
}

// affords stops the run whose next send would pass what was agreed, and says how
// many documents that send may hold.
func (r *Runner) affords(ctx context.Context, p *pass, run reprocess.Run) (int, error) {
	s, err := r.Service.Spend(ctx, run)
	if err != nil {
		return 0, err
	}
	if !s.Within {
		p.moved = true
		return 0, r.Service.Halt(ctx, run.ID)
	}
	return s.Most, nil
}

// resting puts a run off and tells why.
func (r *Runner) resting(ctx context.Context, p *pass, id int64, why string) error {
	rs := r.rests[id]
	wait := r.KeyWait
	if why == "down" {
		rs.pause = min(max(2*rs.pause, r.DownFirst), r.DownMax)
		wait = rs.pause
	}
	r.rests[id] = rest{until: r.now().Add(wait), pause: rs.pause, why: why}
	p.within(wait)
	_, err := r.Service.DB.W.ExecContext(ctx, `UPDATE reprocess_runs SET resting = ? WHERE id = ? AND state = 'running'`, why, id)
	return err
}

// rested ends a run's rest: the provider answers again.
func (r *Runner) rested(ctx context.Context, id int64) error {
	delete(r.rests, id)
	_, err := r.Service.DB.W.ExecContext(ctx, `UPDATE reprocess_runs SET resting = '' WHERE id = ? AND resting <> ''`, id)
	return err
}

// client is the run's provider. No client means no key, whatever it says.
func (r *Runner) client(ctx context.Context, p *pass, run reprocess.Run) (*ai.Client, error) {
	c, err := r.Service.Filer.Client(ctx, run.Provider)
	if err != nil {
		slog.Warn("reprocessing: no AI provider to use", "run", run.ID, "err", err)
		return nil, r.resting(ctx, p, run.ID, "key")
	}
	return c, nil
}
