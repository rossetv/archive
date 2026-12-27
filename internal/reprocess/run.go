package reprocess

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

const (
	keptFor    = 30 * 24 * time.Hour
	firstAlone = 25 // documents a paid run has answered before the rest goes
	mostASend  = 500
)

// Guard reports whether the run's rule is still the one it started with, and
// ends a running or stopped run where it is not. It says nothing of whether the
// run is running.
func (s *Service) Guard(ctx context.Context, tx *sql.Tx, run Run) (bool, error) {
	why, err := ruleChange(ctx, tx, run)
	if err != nil || why == "" {
		return err == nil, err
	}
	// One ended with nothing to say takes the reason, so it is not tried again.
	_, err = tx.ExecContext(ctx, `UPDATE reprocess_runs SET why = ?, resting = '',
		ended_at = CASE WHEN state = 'ended' THEN ended_at ELSE ? END, state = 'ended'
		WHERE id = ? AND (state <> 'ended' OR why = '')`, why, s.now().Unix(), run.ID)
	return false, err
}

func ruleChange(ctx context.Context, tx *sql.Tx, run Run) (string, error) {
	if run.AttributeID == 0 {
		list, err := instructions(ctx, tx)
		if err != nil {
			return "", err
		}
		for _, t := range run.Rules {
			if !slices.Contains(list, t) {
				return "rule_changed", nil
			}
		}
		return "", nil
	}
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return "", err
	}
	a, ok := set.ByKey(run.Key)
	switch {
	case !ok || a.DeletedAt != 0:
		return "rule_deleted", nil
	case !a.Enabled:
		return "rule_off", nil
	case len(run.Rules) != 2 || a.Rule != run.Rules[0] || run.Way == wayFill && a.Name != run.Rules[1]:
		return "rule_changed", nil
	}
	return "", nil
}

// End ends a run that has not ended yet.
func (s *Service) End(ctx context.Context, tx *sql.Tx, id int64, why string) error {
	_, err := tx.ExecContext(ctx, `UPDATE reprocess_runs SET state = 'ended', why = ?, resting = '', ended_at = ?
		WHERE id = ? AND state <> 'ended'`, why, s.now().Unix(), id)
	return err
}

// Halt stops a running run whose next send would pass what was agreed. Only
// Carry on starts it again.
func (s *Service) Halt(ctx context.Context, id int64) error {
	_, err := s.stop(ctx, id, "over_estimate")
	return err
}

// stop reports whether the run was running.
func (s *Service) stop(ctx context.Context, id int64, why string) (stopped bool, err error) {
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE reprocess_runs SET state = 'stopped', why = ?, resting = '', ended_at = ?
			WHERE id = ? AND state = 'running'`, why, s.now().Unix(), id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		stopped = n > 0
		return err
	})
	return stopped, err
}

// Stop sends no more documents of a run. It reports whether this stopped it,
// as CarryOn and Retry report whether they took it up.
func (s *Service) Stop(ctx context.Context, p authz.Principal, id int64) (api.Run, bool, error) {
	if err := admin(p); err != nil {
		return api.Run{}, false, err
	}
	stopped, err := s.stop(ctx, id, "person")
	if err != nil {
		return api.Run{}, false, err
	}
	s.wake()
	run, err := s.view(ctx, p, id)
	return run, stopped, err
}

// Spending is what a run has spent and would still spend.
type Spending struct {
	// Within says the next send keeps within what was agreed.
	Within bool
	// Spent and Rest are millionths of a dollar, both 0 where no price is known.
	Spent, Rest int64
	// RestTokens is the input still to be sent.
	RestTokens int64
	// Most is how many documents the next send may hold: 0 means wait.
	Most int
}

// Spend is asked before every send of a run.
func (s *Service) Spend(ctx context.Context, run Run) (Spending, error) {
	run, err := Get(ctx, s.DB.R, run.ID)
	if err != nil {
		return Spending{}, err
	}
	out, err := rest(ctx, s.DB.R, run, "waiting", "sent")
	if err != nil {
		return out, err
	}
	switch {
	case run.Rate == free:
		out.Within = true
	case run.Priced:
		out.Within = withinCost(out.Spent+out.Rest, run.Estimate)
	default:
		out.Within = withinTokens(run.InputTokens+out.RestTokens, run.Tokens)
	}
	out.Most = mostASend
	// Earlier runs do not count: this one's documents may cost far more than theirs.
	if run.Rate == free || run.Billed >= firstAlone {
		return out, nil
	}
	var sent int
	err = s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM reprocess_documents WHERE run_id = ? AND state = 'sent'`, run.ID).Scan(&sent)
	// Some are refused unbilled: with none of them still out, most tell enough, and another small round would take as long.
	if run.Billed <= firstAlone/2 || sent > 0 && int(run.Billed)+sent <= firstAlone {
		out.Most = max(0, firstAlone-int(run.Billed)-sent)
	}
	return out, err
}

// rest estimates the documents in the two states that hold no paid answer: from
// what this run's billed calls really used, and until there are any from their
// share of what was agreed at the start. What was spent on them comes off
// neither: they have to be paid for again.
func rest(ctx context.Context, q db.Queryer, run Run, state, other string) (Spending, error) {
	out := Spending{Spent: run.Cost}
	if run.Rate == free {
		return out, nil
	}
	var left, total float64
	rows, err := q.QueryContext(ctx, `SELECT count(*) FILTER (WHERE state IN (?, ?) AND answer IS NULL), count(*)
		FROM reprocess_documents WHERE run_id = ?`, state, other, run.ID)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := rows.Scan(&left, &total); err != nil {
			return out, err
		}
	}
	if err := rows.Err(); err != nil || total == 0 {
		return out, err
	}
	estimate := func(used, agreed int64) int64 {
		if run.Billed > 0 {
			return int64(math.Ceil(float64(used) / float64(run.Billed) * left))
		}
		return int64(math.Ceil(float64(agreed) * left / total))
	}
	out.RestTokens = estimate(run.InputTokens, run.FirstTokens)
	if run.Priced {
		out.Rest = estimate(run.Cost, run.FirstEstimate)
	}
	return out, nil
}

// CarryOn takes a stopped run up again, at the figure the person saw.
func (s *Service) CarryOn(ctx context.Context, p authz.Principal, id int64, seen string) (api.Run, bool, error) {
	return s.resume(ctx, p, id, seen, false)
}

// Retry asks again for the documents of an ended run that got no answer.
func (s *Service) Retry(ctx context.Context, p authz.Principal, id int64, seen string) (api.Run, bool, error) {
	return s.resume(ctx, p, id, seen, true)
}

func (s *Service) resume(ctx context.Context, p authz.Principal, id int64, seen string, retry bool) (api.Run, bool, error) {
	if err := admin(p); err != nil {
		return api.Run{}, false, err
	}
	refused, running := false, false
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		refused, running = false, false
		run, err := Get(ctx, tx, id)
		if err != nil {
			return err
		}
		if !retry && run.State == stateRunning {
			running = true
			return nil
		}
		ok, err := s.Guard(ctx, tx, run)
		if err != nil || !ok {
			// Returned without an error, so that what Guard wrote stays.
			refused = !ok
			return err
		}
		states := [2]string{"waiting", "sent"}
		if retry {
			var unanswered int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM reprocess_documents WHERE run_id = ? AND state = 'unanswered'`, id).Scan(&unanswered); err != nil {
				return err
			}
			if run.State != stateEnded || run.Why != "" || unanswered == 0 {
				refused = true
				return nil
			}
			states = [2]string{"unanswered", "unanswered"}
		} else if run.State != stateStopped {
			refused = true
			return nil
		}
		now, err := rest(ctx, tx, run, states[0], states[1])
		if err != nil {
			return err
		}
		if seen != figure(run, now) {
			refused = true
			return nil
		}
		open, err := runs(ctx, tx, "WHERE r.state = 'running' AND r.id <> ?", id)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(open, func(o Run) bool { return sameRule(run, o) }) {
			return ErrAlreadyRunning
		}
		// The quarter over is on the rest only: a quarter of what is spent comes off
		// first, which the limit's own quarter gives back.
		limit := func(spent, rest int64) int64 { return spent - spent/5 + rest }
		var estimate any
		if run.Priced {
			estimate = limit(now.Spent, now.Rest)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE reprocess_runs SET state = 'running', why = '', resting = '', ended_at = NULL,
			estimate = ?, tokens = ? WHERE id = ?`, estimate, limit(run.InputTokens, now.RestTokens), id); err != nil {
			return err
		}
		if retry {
			// An answer already paid for is used, not asked for again.
			_, err = tx.ExecContext(ctx, `UPDATE reprocess_documents SET state = IIF(answer IS NULL, 'waiting', 'answered'),
				tries = 0, after = 0, batch_id = NULL WHERE run_id = ? AND state = 'unanswered'`, id)
		}
		if err != nil || run.AttributeID == 0 {
			return err
		}
		// What was queued to be filled since is asked for by the run again.
		_, err = tx.ExecContext(ctx, `DELETE FROM attribute_fills WHERE attribute_id = ? AND document_id IN
			(SELECT document_id FROM reprocess_documents WHERE run_id = ? AND state IN ('waiting', 'sent', 'answered'))`,
			run.AttributeID, id)
		return err
	})
	if err != nil {
		return api.Run{}, false, err
	}
	view, err := s.view(ctx, p, id)
	switch {
	case err != nil:
		return api.Run{}, false, err
	case refused:
		return api.Run{}, false, &RunChanged{view}
	case !running:
		s.wake()
	}
	return view, !running, nil
}

// Prune ends the runs left stopped for 30 days and deletes those that ended that
// long ago. The history of what they changed stays.
func (s *Service) Prune(ctx context.Context) error {
	now := s.now()
	before := now.Add(-keptFor).Unix()
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE reprocess_runs SET state = 'ended', why = 'old', resting = '', ended_at = ?
			WHERE state = 'stopped' AND ended_at < ?`, now.Unix(), before); err != nil {
			return err
		}
		// A batch still out is paid for, and has to be found and deleted. An undo
		// cut off has to be there to be finished.
		_, err := tx.ExecContext(ctx, `DELETE FROM reprocess_runs WHERE state = 'ended' AND ended_at < ?
			AND NOT (why = 'undone' AND undone_at IS NULL)
			AND id NOT IN (SELECT run_id FROM reprocess_batches WHERE state IN ('sending', 'sent', 'cancelling'))`, before)
		return err
	})
}
