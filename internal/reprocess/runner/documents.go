package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/reprocess"
)

// hold is the run's say in the write of one document.
type hold struct {
	r   *Runner
	ctx context.Context
	run reprocess.Run
	doc int64
}

func (h hold) Go(tx *sql.Tx) (bool, error) { return h.r.may(h.ctx, tx, h.run) }

func (h hold) End(tx *sql.Tx, o reprocess.Outcome) error {
	var q string
	switch {
	// Nothing was asked: the document is only being read, so it is looked at later.
	case o == reprocess.Again && h.run.Way == "origin":
		_, err := tx.ExecContext(h.ctx, `UPDATE reprocess_documents SET after = ? WHERE run_id = ? AND document_id = ?`,
			h.r.now().Add(h.r.Retry).Unix(), h.run.ID, h.doc)
		return err
	case o == reprocess.Again:
		q = `UPDATE reprocess_documents SET ` + countTry + `,
			batch_id = NULL, answer = NULL WHERE run_id = ? AND document_id = ?`
	case o == reprocess.Unusable:
		q = `UPDATE reprocess_documents SET state = IIF(tries >= 1, 'unanswered', 'waiting'), tries = tries + 1,
			batch_id = NULL, answer = NULL WHERE run_id = ? AND document_id = ?`
	default:
		q = `UPDATE reprocess_documents SET state = 'done', answer = NULL WHERE run_id = ? AND document_id = ?`
	}
	_, err := tx.ExecContext(h.ctx, q, h.run.ID, h.doc)
	return err
}

type document struct {
	id     int64
	held   []byte
	answer []byte
}

// documents are up to n of the run's in a state and not put off.
func (r *Runner) documents(ctx context.Context, run int64, state string, n int) ([]document, error) {
	rows, err := r.Service.DB.R.QueryContext(ctx, `SELECT document_id, held, answer FROM reprocess_documents
		WHERE run_id = ? AND state = ? AND after <= ? ORDER BY after, document_id LIMIT ?`, run, state, r.now().Unix(), n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []document
	for rows.Next() {
		var d document
		if err := rows.Scan(&d.id, &d.held, &d.answer); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// failed counts a failure of our own on a document, and puts it off.
func (r *Runner) failed(ctx context.Context, run, doc int64, why error) error {
	slog.Warn("reprocessing: a document failed", "run", run, "document", doc, "err", why)
	_, err := r.Service.DB.W.ExecContext(ctx, `UPDATE reprocess_documents SET state = IIF(tries + 1 >= ?, 'unanswered', state),
		tries = tries + 1, after = ? WHERE run_id = ? AND document_id = ?`, mostTries, r.now().Add(r.Retry).Unix(), run, doc)
	return err
}

func (r *Runner) mark(ctx context.Context, run, doc int64, state string, after time.Time) error {
	at := int64(0)
	if !after.IsZero() {
		at = after.Unix()
	}
	_, err := r.Service.DB.W.ExecContext(ctx, `UPDATE reprocess_documents SET state = ?, after = ? WHERE run_id = ? AND document_id = ?`,
		state, at, run, doc)
	return err
}

// each hands documents to the pipeline, one at a time while the run still runs.
// One the pipeline neither ended nor refused is put off, or it would be handed
// over for ever.
func (r *Runner) each(ctx context.Context, p *pass, run reprocess.Run, state string, do func(document, hold) error) error {
	docs, err := r.documents(ctx, run.ID, state, usedALook)
	if err != nil {
		return err
	}
	for _, d := range docs {
		ok, err := r.mayNow(ctx, run)
		if err != nil || !ok {
			return err
		}
		p.moved = true
		h := hold{r: r, ctx: ctx, run: run, doc: d.id}
		if err := guarded(func() error { return do(d, h) }); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if err := r.failed(ctx, run.ID, d.id, err); err != nil {
				return err
			}
			continue
		}
		var still bool
		if err := r.Service.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM reprocess_documents
			WHERE run_id = ? AND document_id = ? AND state = ? AND after <= ?)`, run.ID, d.id, state, r.now().Unix()).Scan(&still); err != nil {
			return err
		}
		if !still {
			continue
		}
		if ok, err := r.mayNow(ctx, run); err != nil || !ok {
			return err
		}
		if err := r.failed(ctx, run.ID, d.id, errors.New("the document was left as it was")); err != nil {
			return err
		}
	}
	return nil
}

// use writes the stored answers into their documents.
func (r *Runner) use(ctx context.Context, p *pass, run reprocess.Run) error {
	return r.each(ctx, p, run, "answered", func(d document, h hold) error {
		return r.Service.Filer.Use(ctx, run, d.id, d.held, json.RawMessage(d.answer), h)
	})
}

// looks goes through the documents of a run that asks no AI.
func (r *Runner) looks(ctx context.Context, p *pass, run reprocess.Run) error {
	return r.each(ctx, p, run, "waiting", func(d document, h hold) error {
		return r.Service.Filer.Look(ctx, run, d.id, h)
	})
}

// ask builds a document's request, and settles one that needs none.
func (r *Runner) ask(ctx context.Context, p *pass, run reprocess.Run, doc int64) (a ai.Ask, held []byte, send bool, err error) {
	var need reprocess.Need
	if err := guarded(func() (err error) {
		a, held, need, err = r.Service.Filer.Ask(ctx, run, doc)
		return err
	}); err != nil {
		if ctx.Err() != nil {
			return a, nil, false, ctx.Err()
		}
		return a, nil, false, r.failed(ctx, run.ID, doc, err)
	}
	switch need {
	case reprocess.Send:
		return a, held, true, nil
	case reprocess.Nothing:
		err = r.mark(ctx, run.ID, doc, "done", time.Time{})
	case reprocess.Gone:
		err = r.mark(ctx, run.ID, doc, "left", time.Time{})
	default:
		return a, nil, false, r.mark(ctx, run.ID, doc, "waiting", r.now().Add(r.Retry))
	}
	p.moved = true
	return a, nil, false, err
}

// fate is what an answer with an error makes of its document.
type fate int

const (
	wait   fate = iota // to be asked again, and no try counted
	again              // asked again, at most mostTries times
	twice              // asked once more
	noMore             // unanswered
	later              // asked again after the others, and no try counted
)

// judge reads why an item got no answer, and what it says of the run.
func judge(err error, sent bool) (f fate, run string) {
	var e *ai.Error
	typed := errors.As(err, &e)
	switch {
	// One refused for its model did not reach it, so this is asked first.
	case typed && e.NoModel:
		return wait, "model"
	case !sent:
		return wait, ""
	case !typed:
		return again, ""
	case e.Kind == ai.Auth:
		return wait, "key"
	case e.Kind == ai.Billing:
		return wait, "billing"
	// It may be billed, so only the person may have it sent again.
	case e.Lost:
		return noMore, ""
	case e.Kind == ai.Temporary:
		return again, ""
	case e.BadRequest || strings.Contains(e.Message, "refused"):
		return noMore, ""
	}
	return twice, ""
}

// settle writes what an item's failure makes of its document. after is when it
// may be asked again.
func settle(ctx context.Context, tx *sql.Tx, run, doc int64, f fate, after int64) error {
	var q string
	switch f {
	case wait:
		q, after = `state = 'waiting', after = ?1`, 0
	case later:
		q = `state = 'waiting', after = ?1`
	case again:
		q = countTry + `, after = ?1`
	case twice:
		q = `state = IIF(tries >= 1, 'unanswered', 'waiting'), tries = tries + 1, after = ?1`
	default:
		q, after = `state = 'unanswered', tries = tries + 1, after = ?1`, 0
	}
	_, err := tx.ExecContext(ctx, `UPDATE reprocess_documents SET `+q+`, batch_id = NULL WHERE run_id = ?2 AND document_id = ?3`, after, run, doc) //nolint:gosec // fixed text
	return err
}
