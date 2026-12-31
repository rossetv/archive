package pipeline

// What happens when a provider asks to be waited for.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/jobs"
)

// How many calls to the providers are in flight at once: leastCalls to begin
// with and after refusals, and up to mostCalls while they are taken. What a
// provider allows differs a lot from one account to the next, and a sudden rush
// is refused even below that.
const (
	leastCalls = 12
	mostCalls  = 96
)

// A job the provider would not take goes back for after its pause, but for no
// less than putBackMin, so that it does not ask over and over, and no more than
// putBackMax, so that a change of Settings is soon taken up.
const (
	putBackMin = 5 * time.Minute
	putBackMax = 15 * time.Minute
)

// waitLimit is how long after it was first put back a job still waits without
// counting tries. No busy spell of a provider lasts so long, so what is still
// refused then may be this request alone, and a person is told.
const waitLimit = 6 * time.Hour

// waiting is kept in a job's payload: when it was first put back.
type waiting struct {
	Since int64 `json:"waiting_since"`
}

func (p *Pipeline) waitedLongEnough(payload []byte) bool {
	var w waiting
	_ = json.Unmarshal(payload, &w)
	return w.Since != 0 && p.Now().Sub(time.Unix(w.Since, 0)) >= waitLimit
}

// jobWaitedLongEnough is waitedLongEnough of j as it is now: a reading that gets
// on forgets its wait after the job was taken.
func (p *Pipeline) jobWaitedLongEnough(j jobs.Job) bool {
	var payload []byte
	if err := p.DB.R.QueryRow(`SELECT payload FROM jobs WHERE id = ?`, j.ID).Scan(&payload); err != nil {
		payload = j.Payload
	}
	return p.waitedLongEnough(payload)
}

// runningWaitedLongEnough is waitedLongEnough of the paper's job that is running.
func (p *Pipeline) runningWaitedLongEnough(ctx context.Context, document int64, kind string) bool {
	var payload []byte
	err := p.DB.R.QueryRowContext(ctx, `SELECT payload FROM jobs WHERE document_id = ? AND kind = ? AND state = 'running'`,
		document, kind).Scan(&payload)
	return err == nil && p.waitedLongEnough(payload)
}

// asksToWait reports a refusal that only waiting cures, and how long the
// provider asked for, 0 when it did not say.
func asksToWait(err error) (time.Duration, bool) {
	var e *ai.Error
	if errors.As(err, &e) && e.Kind == ai.Temporary && e.Pause {
		return e.RetryAfter, true
	}
	return 0, false
}

// request makes one request to a provider in one of the limiter's slots, and
// again after each pause the provider asks for, holding no slot while it waits.
// call must be one request: all of it is repeated. document is the paper it is
// about, 0 for none.
func (p *Pipeline) request(ctx context.Context, provider string, document int64, call func() error) error {
	refused := false
	return p.Limiter.Do(ctx, provider, func() error {
		// A paper can be trashed while its provider is waited for.
		if refused && document != 0 {
			if err := p.putOffTrashed(ctx, document); err != nil {
				return err
			}
		}
		err := call()
		if wait, ok := asksToWait(err); ok {
			refused = true
			return jobs.RateLimited(err, wait)
		}
		return err
	})
}

// putBack queues a job the provider would not take for after its pause, without
// the try it used.
func (p *Pipeline) putBack(j jobs.Job, wait time.Duration) {
	ctx := context.Background()
	at := p.Now().Add(min(max(wait, putBackMin), putBackMax))
	err := p.DB.Write(ctx, func(tx *sql.Tx) error {
		// Ignored when the paper has been given a new job of this kind meanwhile.
		_, err := tx.ExecContext(ctx, `UPDATE OR IGNORE jobs SET state = 'queued', attempts = ?, run_after = ?,
			payload = json_set(payload, '$.waiting_since', coalesce(json_extract(payload, '$.waiting_since'), ?)) WHERE id = ?`,
			j.Attempts-1, at.Unix(), p.Now().Unix(), j.ID)
		return err
	})
	if err != nil {
		slog.Error("could not put a job back for later", "job", j.ID, "document", j.DocumentID, "err", err)
	}
}
