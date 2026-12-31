// Package jobs is the durable work queue: every step on a document is a row
// in the jobs table, so a restart never loses or repeats work.
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

// Job is a claimed unit of work.
type Job struct {
	ID         int64
	DocumentID int64
	Kind       string
	Payload    json.RawMessage
	Attempts   int

	limited int // what LimitedTries is from now on, when it changes
}

// Queue stores jobs and wakes idle workers when one is added.
type Queue struct {
	db  *db.DB
	now func() time.Time

	mu   sync.Mutex
	wake chan struct{} // closed and replaced on every wake-up
	// hands counts the workers that have a job in hand, by its id.
	hands map[int64]int
	// lost is set when a job may be running with no worker at it.
	lost atomic.Bool
}

// NewQueue returns a queue over d.
func NewQueue(d *db.DB) *Queue {
	return &Queue{db: d, now: time.Now, wake: make(chan struct{}), hands: map[int64]int{}}
}

// Wake rouses idle workers. Call it after committing a transaction that
// passed through Enqueue with a non-nil tx.
func (q *Queue) Wake() {
	q.mu.Lock()
	close(q.wake)
	q.wake = make(chan struct{})
	q.mu.Unlock()
}

func (q *Queue) waitCh() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.wake
}

// Behind is the payload of a job that is claimed only when no other is due,
// such as work redone on a document that is already finished.
var Behind = map[string]bool{"behind": true}

// Busy reports whether a job is running or due at now, those behind aside: work
// that gives way to the queue has no need to give way to them.
func Busy(ctx context.Context, r db.Queryer, now time.Time) (busy bool, err error) {
	err = r.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs j WHERE (state = 'running' OR state = 'queued' AND run_after <= ?)
		AND NOT `+hasKey("j", "behind")+`)`, now.Unix()).Scan(&busy)
	return busy, err
}

// Enqueue adds a job for the document, or returns the queued or running job of
// the same kind, which is no longer behind once asked for without it. With a
// nil tx it runs in its own transaction and wakes workers; otherwise it joins the caller's transaction and the caller calls
// Wake after commit.
func (q *Queue) Enqueue(ctx context.Context, tx *sql.Tx, documentID int64, kind string, payload any) (int64, error) {
	body := []byte("{}")
	if payload != nil {
		var err error
		if body, err = json.Marshal(payload); err != nil {
			return 0, err
		}
	}
	var id int64
	if tx != nil {
		return id, q.enqueue(ctx, tx, documentID, kind, string(body), &id)
	}
	err := q.db.Write(ctx, func(tx *sql.Tx) error {
		return q.enqueue(ctx, tx, documentID, kind, string(body), &id)
	})
	if err == nil {
		q.Wake()
	}
	return id, err
}

func (q *Queue) enqueue(ctx context.Context, tx *sql.Tx, documentID int64, kind, payload string, id *int64) error {
	now := q.now().Unix()
	_, err := tx.ExecContext(ctx, `INSERT INTO jobs (document_id, kind, payload, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (document_id, kind) WHERE state IN ('queued', 'running')
		DO UPDATE SET payload = json_remove(payload, '$.behind') WHERE json_extract(excluded.payload, '$.behind') IS NULL`,
		documentID, kind, payload, now, now)
	if err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `SELECT id FROM jobs
		WHERE document_id = ? AND kind = ? AND state IN ('queued', 'running')`, documentID, kind).Scan(id)
}

// Unpark makes a document's parked jobs due, inside the transaction that takes
// it out of the Trash; the caller calls Wake after commit.
func Unpark(ctx context.Context, tx *sql.Tx, documentID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE jobs SET run_after = 0 WHERE document_id = ? AND state = 'queued' AND run_after = ?`,
		documentID, Parked)
	return err
}

// take and letGo say that a worker has a job in hand, and that it no longer has.
func (q *Queue) take(id int64) {
	q.mu.Lock()
	q.hands[id]++
	q.mu.Unlock()
}

func (q *Queue) letGo(id int64) {
	q.mu.Lock()
	if q.hands[id]--; q.hands[id] <= 0 {
		delete(q.hands, id)
	}
	q.mu.Unlock()
}

// next claims a job, after queueing again those lost to a failed write.
func (q *Queue) next(ctx context.Context) (Job, bool, error) {
	if q.lost.Swap(false) {
		if err := q.findLost(ctx); err != nil {
			q.lost.Store(true)
			return Job{}, false, err
		}
	}
	return q.claim(ctx)
}

// findLost queues again the jobs that are running with no worker at them. A
// write can fail and still stand, as when the disk fails while the database
// notes that it was made: a job claimed so would run, for all others know, until
// the next start.
func (q *Queue) findLost(ctx context.Context) error {
	var n int64
	err := q.db.Write(ctx, func(tx *sql.Tx) error {
		// A claim takes its job in hand within its write, so none is under way.
		q.mu.Lock()
		held, err := json.Marshal(slices.AppendSeq([]int64{}, maps.Keys(q.hands)))
		q.mu.Unlock()
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', updated_at = ?
			WHERE state = 'running' AND id NOT IN (SELECT value FROM json_each(?))`, q.now().Unix(), string(held))
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	if err == nil && n > 0 {
		slog.Warn("queued again jobs that no worker had", "jobs", n)
	}
	return err
}

// claim atomically moves the next due job to running and counts the attempt,
// so a job that crashes the process still uses one up. The job is in the
// caller's hands until letGo.
func (q *Queue) claim(ctx context.Context) (Job, bool, error) {
	var j Job
	var payload string
	now := q.now().Unix()
	err := q.db.Write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, claimSQL, now, now, now).
			Scan(&j.ID, &j.DocumentID, &j.Kind, &payload, &j.Attempts)
		if err == nil {
			q.take(j.ID)
		}
		return err
	})
	if err == sql.ErrNoRows {
		return Job{}, false, nil
	}
	if err != nil {
		if j.ID != 0 {
			q.letGo(j.ID)
			q.lost.Store(true)
		}
		return Job{}, false, err
	}
	j.Payload = json.RawMessage(payload)
	return j, true, nil
}

// claimSQL takes the time three times. The newest document goes first, so that
// a paper just added does not wait out a long batch; an older one waits for as
// long as newer ones are due. A job suspected of a crash (solo) runs alone, and
// nothing else starts while one is due, so that a further crash can be pinned on it.
var claimSQL = `UPDATE jobs SET state = 'running', attempts = attempts + 1, updated_at = ?
	WHERE id = (SELECT id FROM jobs j WHERE state = 'queued' AND run_after <= ?
		AND CASE WHEN ` + soloExpr("j") + `
			THEN NOT EXISTS (SELECT 1 FROM jobs r WHERE r.state = 'running')
			ELSE NOT EXISTS (SELECT 1 FROM jobs r WHERE r.state = 'running' AND ` + soloExpr("r") + `)
				AND NOT EXISTS (SELECT 1 FROM jobs s WHERE s.state = 'queued' AND s.run_after <= ? AND ` + soloExpr("s") + `)
			END
		ORDER BY ` + hasKey("j", "behind") + `, document_id DESC, id LIMIT 1)
	RETURNING id, document_id, kind, payload, attempts`

// soloExpr is true for a job of alias a that must run alone.
func soloExpr(a string) string { return hasKey(a, "solo") }

// hasKey is true for a job of alias a whose payload holds key.
func hasKey(a, key string) string {
	return `(CASE WHEN json_type(` + a + `.payload) = 'object' THEN json_extract(` + a + `.payload, '$.` + key + `') ELSE NULL END) IS NOT NULL`
}

// nextDue reports the earliest run_after among queued jobs.
func (q *Queue) nextDue(ctx context.Context) (time.Time, bool, error) {
	var at sql.NullInt64
	err := q.db.R.QueryRowContext(ctx, `SELECT MIN(run_after) FROM jobs WHERE state = 'queued'`).Scan(&at)
	if err != nil || !at.Valid {
		return time.Time{}, false, err
	}
	return time.Unix(at.Int64, 0), true, nil
}

// counts are kept in the payload, beside the handler's own fields.
type counts struct {
	Crashes int `json:"crashes"`
	Limited int `json:"limited"`
}

func (j Job) counts() (c counts) {
	_ = json.Unmarshal(j.Payload, &c)
	return c
}

// crashes is how many times the job was found running after a crash.
func (j Job) crashes() int { return j.counts().Crashes }

// LimitedTries is how many earlier tries ended in a Limited error.
func (j Job) LimitedTries() int { return j.counts().Limited }

// failedRetention is how long failed job rows are kept for inspection.
const failedRetention = 30 * 24 * time.Hour

// Recover re-queues jobs left running by a crash. A lone job running is the
// one that crashed, so the crash is counted on it. When several were running
// there is no telling which stopped the process, and it was most likely none:
// each is a suspect. One found so at a second crash runs alone from then on, so
// that a third is pinned on the right one.
func (q *Queue) Recover(ctx context.Context) error {
	err := q.db.Write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE state = 'running'`).Scan(&n); err != nil {
			return err
		}
		key, set := "'$.crashes'", "coalesce(json_extract(payload, '$.crashes'), 0) + 1"
		if n > 1 {
			key, set = "iif("+hasKey("jobs", "suspect")+", '$.solo', '$.suspect')", "json('true')"
		}
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', updated_at = ?,
			payload = json_set(CASE WHEN json_type(payload) = 'object' THEN payload ELSE '{}' END, `+key+`, `+set+`)
			WHERE state = 'running'`, q.now().Unix())
		if err != nil {
			return err
		}
		// A version that does not park can have restored a document meanwhile.
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET run_after = 0 WHERE state = 'queued' AND run_after = ?
			AND NOT EXISTS (SELECT 1 FROM documents d WHERE d.id = jobs.document_id AND d.trashed_at IS NOT NULL)`, Parked)
		return err
	})
	if err == nil {
		q.Wake()
	}
	return err
}

// PruneDone deletes done jobs older than the given age, and failed ones older
// than thirty days, and returns how many. Those of a paper that waits for a
// person stay, however long it waits: what they hold is carried on when it is filed.
func (q *Queue) PruneDone(ctx context.Context, olderThan time.Duration) (int64, error) {
	var n int64
	err := q.db.Write(ctx, func(tx *sql.Tx) error {
		//nolint:gosec // the predicate is query.Held
		res, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE ((state = 'done' AND updated_at < ?) OR (state = 'failed' AND updated_at < ?))
			AND document_id NOT IN (SELECT d.id FROM documents d WHERE `+query.Held("d")+`)`,
			q.now().Add(-olderThan).Unix(), q.now().Add(-failedRetention).Unix())
		if err == nil {
			n, err = res.RowsAffected()
		}
		return err
	})
	return n, err
}
