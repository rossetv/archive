package runner

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/reprocess"
)

type batch struct {
	id, run   int64
	token     string
	remote    string
	files     []string
	documents int
	state     string
	sentAt    int64 // since it is 'stored', when that was
	lookAt    int64
}

func (b batch) sent() ai.Sent { return ai.Sent{ID: b.remote, Files: b.files} }

func (r *Runner) batches(ctx context.Context) ([]batch, error) {
	rows, err := r.Service.DB.R.QueryContext(ctx, `SELECT id, run_id, token, remote, files, documents, state, sent_at, look_at
		FROM reprocess_batches WHERE state <> 'ended' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []batch
	for rows.Next() {
		var b batch
		var files string
		if err := rows.Scan(&b.id, &b.run, &b.token, &b.remote, &files, &b.documents, &b.state, &b.sentAt, &b.lookAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(files), &b.files); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

func (r *Runner) exec(ctx context.Context, q string, args ...any) error {
	_, err := r.Service.DB.W.ExecContext(ctx, q, args...)
	return err
}

// later sets when the batch is looked at next.
func (r *Runner) later(ctx context.Context, p *pass, b batch, in time.Duration) error {
	p.within(in)
	return r.exec(ctx, `UPDATE reprocess_batches SET look_at = ? WHERE id = ?`, r.now().Add(in).Unix(), b.id)
}

// age is how long to leave a batch before the next look: a quarter of its age.
func (r *Runner) age(b batch) time.Duration {
	return min(max(r.now().Sub(time.Unix(b.sentAt, 0))/4, r.FirstLook), r.MaxLook)
}

// lookAt takes one batch as far as it can go now.
func (r *Runner) lookAt(ctx context.Context, p *pass, b batch) error {
	run, err := reprocess.Get(ctx, r.Service.DB.R, b.run)
	if err != nil {
		return err
	}
	// One that is not running any more is cancelled without waiting.
	cancel := b.state == "sent" && run.State != running
	if wait := time.Unix(b.lookAt, 0).Sub(r.now()); wait > 0 && !cancel {
		p.within(wait)
		return nil
	}
	c, err := r.client(ctx, p, run)
	if err != nil || c == nil {
		return errors.Join(err, r.later(ctx, p, b, r.KeyWait))
	}
	switch {
	case b.state == "stored":
		return r.delete(ctx, p, c, b)
	case b.state == "sending":
		return r.find(ctx, p, c, run, b)
	case cancel:
		if err := c.CancelBatch(ctx, b.sent()); err != nil {
			return r.lookFailed(ctx, p, run, b, err)
		}
		b.state = "cancelling"
		if err := r.exec(ctx, `UPDATE reprocess_batches SET state = 'cancelling' WHERE id = ?`, b.id); err != nil {
			return err
		}
	}
	l, err := c.LookBatch(ctx, b.sent())
	if err != nil {
		return r.lookFailed(ctx, p, run, b, err)
	}
	b.files = l.Sent.Files
	files, err := json.Marshal(b.files)
	if err != nil {
		return err
	}
	if err := r.exec(ctx, `UPDATE reprocess_batches SET files = ? WHERE id = ?`, string(files), b.id); err != nil {
		return err
	}
	if !l.Ended {
		return r.later(ctx, p, b, r.age(b))
	}
	r.batchEnded(run)
	switch {
	case l.TooMany:
		if err := r.stored(ctx, run, b, nil, wait); err != nil {
			return err
		}
		r.tooMany(p, run, b.documents, r.out(ctx, run))
	case l.Failed != nil:
		// The whole batch was refused, so none of it was billed.
		slog.Warn("reprocessing: the provider refused a batch", "run", run.ID, "err", l.Failed)
		f, about := judge(l.Failed, true)
		if f != wait {
			f = again
		}
		if err := r.stored(ctx, run, b, nil, f); err != nil {
			return err
		}
		if err := r.says(ctx, p, c, run, about); err != nil {
			return err
		}
	default:
		var answers []ai.Answer
		if err := c.BatchAnswers(ctx, l.Sent, func(a ai.Answer) error {
			answers = append(answers, a)
			return nil
		}); err != nil {
			return r.lookFailed(ctx, p, run, b, err)
		}
		// What is paid for is written down even as the program stops.
		about, err := r.take(context.WithoutCancel(ctx), run, b, answers)
		if err != nil {
			return err
		}
		if err := r.rested(ctx, run.ID); err != nil {
			return err
		}
		if err := r.says(ctx, p, c, run, about); err != nil {
			return err
		}
	}
	p.moved = true
	b.sentAt = r.now().Unix()
	return r.delete(ctx, p, c, b)
}

// lookFailed handles a call about a batch that did not get through. A batch the
// provider no longer knows may have been paid for, so its documents are never
// sent again by themselves.
func (r *Runner) lookFailed(ctx context.Context, p *pass, run reprocess.Run, b batch, failure error) error {
	if ctx.Err() != nil {
		return nil
	}
	var e *ai.Error
	if errors.As(failure, &e) && e.Gone {
		slog.Warn("reprocessing: a batch is gone", "run", run.ID, "err", failure)
		p.moved = true
		b.sentAt = r.now().Unix()
		if err := r.stored(ctx, run, b, nil, noMore); err != nil {
			return err
		}
		r.batchEnded(run)
		return nil
	}
	slog.Warn("reprocessing: could not look at a batch", "run", run.ID, "err", failure)
	why := "down"
	switch ai.KindOf(failure) {
	case ai.Auth:
		why = "key"
	case ai.Billing:
		why = "billing"
	}
	if err := r.resting(ctx, p, run.ID, why); err != nil {
		return err
	}
	return r.later(ctx, p, b, max(r.rests[run.ID].until.Sub(r.now()), r.FirstLook))
}

// stored gives the batch's unanswered documents their fate and leaves only the
// deleting to do.
func (r *Runner) stored(ctx context.Context, run reprocess.Run, b batch, tx *sql.Tx, f fate) error {
	write := func(tx *sql.Tx) error {
		docs, err := ids(ctx, tx, `SELECT document_id FROM reprocess_documents WHERE run_id = ? AND batch_id = ? AND state = 'sent'`, run.ID, b.id)
		if err != nil {
			return err
		}
		for _, doc := range docs {
			if err := settle(ctx, tx, run.ID, doc, f, r.now().Add(r.Retry).Unix()); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE reprocess_batches SET state = 'stored', sent_at = ?, look_at = 0 WHERE id = ?`, r.now().Unix(), b.id)
		return err
	}
	if tx != nil {
		return write(tx)
	}
	return r.Service.DB.Write(ctx, write)
}

func ids(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// take stores every answer with what it cost, all in one write, so that none is
// counted twice. It returns what the refusals say of the run.
func (r *Runner) take(ctx context.Context, run reprocess.Run, b batch, answers []ai.Answer) (about string, err error) {
	err = r.Service.DB.Write(ctx, func(tx *sql.Tx) error {
		about = ""
		var calls, bytes int64
		var all ai.Usage
		for _, a := range answers {
			if err := spend(ctx, tx, run, a.Usage); err != nil {
				return err
			}
			doc, err := strconv.ParseInt(strings.TrimPrefix(a.ID, b.token+"-"), 10, 64)
			if err != nil {
				continue
			}
			var sent int64
			switch err := tx.QueryRowContext(ctx, `SELECT bytes FROM reprocess_documents
				WHERE run_id = ? AND document_id = ? AND batch_id = ? AND state = 'sent'`, run.ID, doc, b.id).Scan(&sent); {
			case errors.Is(err, sql.ErrNoRows):
				continue
			case err != nil:
				return err
			}
			if a.Usage.InputTokens > 0 {
				calls, bytes = calls+1, bytes+sent
				all.InputTokens += a.Usage.InputTokens
				all.OutputTokens += a.Usage.OutputTokens
			}
			if a.Err == nil {
				if _, err := tx.ExecContext(ctx, `UPDATE reprocess_documents SET state = 'answered', answer = ?, after = 0
					WHERE run_id = ? AND document_id = ?`, string(a.Raw), run.ID, doc); err != nil {
					return err
				}
				continue
			}
			f, says := judge(a.Err, a.Sent)
			if says != "" {
				about = says
			}
			if f == noMore || f == twice {
				slog.Warn("reprocessing: no answer for a document", "run", run.ID, "document", doc, "err", a.Err)
			}
			if err := settle(ctx, tx, run.ID, doc, f, r.now().Add(r.Retry).Unix()); err != nil {
				return err
			}
		}
		if err := used(ctx, tx, run, calls, bytes, all); err != nil {
			return err
		}
		// Left out of the answers, so not billed. A try is counted unless we
		// cancelled, or a batch that keeps leaving one out would go round for ever.
		f := again
		if b.state == "cancelling" {
			f = wait
		}
		return r.stored(ctx, run, b, tx, f)
	})
	return about, err
}

// says acts on what a refusal said of the whole run.
func (r *Runner) says(ctx context.Context, p *pass, c *ai.Client, run reprocess.Run, about string) error {
	switch about {
	case "key", "billing":
		return r.resting(ctx, p, run.ID, about)
	case "model":
		return r.refusedModel(ctx, p, c, run)
	}
	return nil
}

// refusedModel ends a run whose model was refused: a model the provider still
// lists only lacks the half price, and one it does not list is gone.
func (r *Runner) refusedModel(ctx context.Context, p *pass, c *ai.Client, run reprocess.Run) error {
	why := "model_gone"
	if run.Rate == "half" {
		models, err := c.ListModels(ctx)
		if err != nil {
			slog.Warn("reprocessing: could not list the models", "run", run.ID, "err", err)
			return r.resting(ctx, p, run.ID, "down")
		}
		for _, m := range models {
			if m.ID == run.Model || strings.HasPrefix(m.ID, run.Model+"-20") {
				why = "no_half_price"
			}
		}
	}
	p.moved = true
	return r.Service.DB.Write(ctx, func(tx *sql.Tx) error {
		if why == "no_half_price" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO no_half_price (provider, model, at) VALUES (?, ?, ?)
				ON CONFLICT (provider, model) DO UPDATE SET at = excluded.at`, run.Provider, run.Model, r.now().Unix()); err != nil {
				return err
			}
		}
		// A stopped run too: Carry on would keep what was refused.
		return r.Service.End(ctx, tx, run.ID, why)
	})
}

// delete removes what the provider holds of a batch, which holds document text.
func (r *Runner) delete(ctx context.Context, p *pass, c *ai.Client, b batch) error {
	if b.remote != "" || len(b.files) > 0 {
		if err := c.DeleteBatch(ctx, b.sent()); err != nil {
			if r.now().Sub(time.Unix(b.sentAt, 0)) < r.DeleteFor {
				slog.Warn("reprocessing: could not delete a batch yet", "batch", b.id, "err", err)
				return r.later(ctx, p, b, r.Retry)
			}
			slog.Error("reprocessing: gave up deleting a batch at the provider", "batch", b.id, "err", err)
		}
	}
	return r.exec(ctx, `UPDATE reprocess_batches SET state = 'ended' WHERE id = ?`, b.id)
}

// find looks for a batch whose reply was lost, or that was written down just as
// the program stopped.
func (r *Runner) find(ctx context.Context, p *pass, c *ai.Client, run reprocess.Run, b batch) error {
	// The send may have gone on long after sentAt, so the waits count from the
	// first look for it: by then it is over, in this process or one that died.
	since, ok := r.unheard[b.token]
	if !ok {
		since = r.now()
		r.unheard[b.token] = since
	}
	// The client also looks around this time for the batch, so it moves no
	// further than an hour from the send.
	after := time.Unix(min(since.Unix(), b.sentAt+int64(time.Hour/time.Second)), 0)
	m, found, err := c.FindBatch(ctx, b.token, after, b.documents)
	var e *ai.Error
	switch {
	// Too soon to say there is none, or the provider is out of reach: either way
	// it is only not known yet, and nothing is sent in its place.
	case errors.As(err, &e) && e.Kind == ai.Temporary:
		return r.later(ctx, p, b, r.age(b))
	case err != nil:
		return r.lookFailed(ctx, p, run, b, err)
	case found && m.Proved:
		files, err := json.Marshal(append([]string{}, m.Sent.Files...))
		if err != nil {
			return err
		}
		p.moved = true
		return r.exec(ctx, `UPDATE reprocess_batches SET state = 'sent', remote = ?, files = ?, look_at = 0 WHERE id = ?`,
			m.Sent.ID, string(files), b.id)
	// One that may be another's is left alone until its ids tell.
	case found || r.now().Sub(since) < r.FindFor:
		return r.later(ctx, p, b, r.age(b))
	}
	p.moved = true
	return r.unsend(ctx, run, b, wait)
}

// unsend forgets a batch that never reached the provider.
func (r *Runner) unsend(ctx context.Context, run reprocess.Run, b batch, f fate) error {
	return r.Service.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := r.stored(ctx, run, b, tx, f); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE reprocess_batches SET state = 'ended' WHERE id = ?`, b.id)
		return err
	})
}

func key(run reprocess.Run) string { return string(run.Provider) + " " + run.Model }

// out counts the batches waiting at the provider for the run's model.
func (r *Runner) out(ctx context.Context, run reprocess.Run) (n int) {
	err := r.Service.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM reprocess_batches b JOIN reprocess_runs r ON r.id = b.run_id
		WHERE b.state IN ('sending', 'sent', 'cancelling') AND r.provider = ? AND r.model = ?`, run.Provider, run.Model).Scan(&n)
	if err != nil {
		slog.Warn("reprocessing: could not count the batches", "err", err)
	}
	return n
}

// tooMany holds the model's next batch back until one before it ends. With none
// out, the batch alone is too much, and the next ones are made smaller.
func (r *Runner) tooMany(p *pass, run reprocess.Run, documents, out int) {
	l := r.caps[key(run)]
	if l == nil {
		l = &limit{}
		r.caps[key(run)] = l
	}
	if out > 0 {
		l.ended = true
		return
	}
	if run.Provider != ai.Anthropic || l.refused {
		l.most, l.ended = max(1, documents/2), false
	}
	l.refused = true
	if !l.ended {
		l.until = r.now().Add(r.RateWait)
		p.within(r.RateWait)
	}
}

func (r *Runner) batchEnded(run reprocess.Run) {
	if l := r.caps[key(run)]; l != nil {
		l.ended, l.until = false, time.Time{}
	}
}

// send makes one batch of what waits, if the run may, can afford it and has no
// batch whose fate is unknown.
func (r *Runner) send(ctx context.Context, p *pass, run reprocess.Run) error {
	var unsure bool
	if err := r.Service.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM reprocess_batches WHERE run_id = ? AND state = 'sending')`,
		run.ID).Scan(&unsure); err != nil || unsure {
		return err
	}
	l := r.caps[key(run)]
	if l != nil {
		if wait := l.until.Sub(r.now()); wait > 0 {
			p.within(wait)
			return nil
		}
		if l.ended && r.out(ctx, run) > 0 {
			return nil
		}
	}
	waiting, err := r.documents(ctx, run.ID, "waiting", 1)
	if err != nil || len(waiting) == 0 {
		return err
	}
	if ok, err := r.mayNow(ctx, run); err != nil || !ok {
		return err
	}
	most, err := r.affords(ctx, p, run)
	if err != nil || most == 0 {
		return err
	}
	if l != nil && l.most > 0 {
		most = min(most, l.most)
	}
	c, err := r.client(ctx, p, run)
	if err != nil || c == nil {
		return err
	}
	docs, err := r.documents(ctx, run.ID, "waiting", most)
	if err != nil {
		return err
	}
	token := rand.Text()
	var items []ai.Item
	var held [][]byte
	var chosen []int64
	for _, d := range docs {
		a, h, send, err := r.ask(ctx, p, run, d.id)
		if err != nil {
			return err
		}
		if send {
			items = append(items, ai.Item{ID: token + "-" + strconv.FormatInt(d.id, 10), Ask: a})
			held, chosen = append(held, h), append(chosen, d.id)
		}
	}
	if len(items) == 0 {
		return nil
	}

	b := batch{run: run.ID, token: token, documents: len(items), state: "sending", sentAt: r.now().Unix()}
	if err := r.Service.DB.Write(ctx, func(tx *sql.Tx) error {
		b.id = 0
		// Stop may have come while the requests were built.
		ok, err := r.may(ctx, tx, run)
		if err != nil || !ok {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO reprocess_batches (run_id, token, documents, state, sent_at, look_at)
			VALUES (?, ?, ?, 'sending', ?, ?)`, run.ID, token, len(items), b.sentAt, r.now().Add(r.FirstLook).Unix())
		if err != nil {
			return err
		}
		if b.id, err = res.LastInsertId(); err != nil {
			return err
		}
		for i, doc := range chosen {
			if _, err := tx.ExecContext(ctx, `UPDATE reprocess_documents SET state = 'sent', batch_id = ?, bytes = ?, held = ?, answer = NULL
				WHERE run_id = ? AND document_id = ?`, b.id, items[i].Ask.Bytes(), held[i], run.ID, doc); err != nil {
				return err
			}
		}
		return nil
	}); err != nil || b.id == 0 {
		return err
	}

	sent, err := c.SendBatch(ctx, run.Model, token, items)
	if err != nil {
		return r.sendFailed(ctx, p, c, run, b, err)
	}
	// A batch made must be written down even as the program stops.
	keep := context.WithoutCancel(ctx)
	files, err := json.Marshal(append([]string{}, sent.Files...))
	if err != nil {
		return err
	}
	if err := r.exec(keep, `UPDATE reprocess_batches SET state = 'sent', remote = ?, files = ? WHERE id = ?`, sent.ID, string(files), b.id); err != nil {
		return err
	}
	p.within(r.FirstLook)
	if l != nil {
		l.refused = false
	}
	return r.rested(keep, run.ID)
}

// sendFailed puts back what certainly did not get there. A batch that may have
// been made stays 'sending', to be looked for.
func (r *Runner) sendFailed(ctx context.Context, p *pass, c *ai.Client, run reprocess.Run, b batch, failure error) error {
	if ctx.Err() != nil {
		return nil
	}
	slog.Warn("reprocessing: could not send a batch", "run", run.ID, "err", failure)
	var e *ai.Error
	if !errors.As(failure, &e) || e.Kind == ai.Temporary && !e.Unsent && !e.TooMany {
		p.within(r.FirstLook)
		return nil
	}
	f, about := judge(failure, true)
	switch {
	case e.TooMany:
		if err := r.unsend(ctx, run, b, wait); err != nil {
			return err
		}
		r.tooMany(p, run, b.documents, r.out(ctx, run))
		return nil
	case e.Kind == ai.Temporary:
		if err := r.unsend(ctx, run, b, wait); err != nil {
			return err
		}
		return r.resting(ctx, p, run.ID, "down")
	case about == "":
		// An unknown refusal: its words are logged, and the documents tried again.
		f = again
	}
	if err := r.unsend(ctx, run, b, f); err != nil {
		return err
	}
	return r.says(ctx, p, c, run, about)
}

// askedTooLong notes that the provider asked this document to wait, and reports
// whether it has been doing so for longer than any busy spell lasts: then it may
// be this request alone, and counts as any other failure.
func (r *Runner) askedTooLong(run, doc int64) bool {
	k := [2]int64{run, doc}
	since, ok := r.asked[k]
	if !ok {
		r.asked[k] = r.now()
		return false
	}
	return r.now().Sub(since) >= waitLimit
}

// call does one document at full price, and only while filing has nothing due.
func (r *Runner) call(ctx context.Context, p *pass, run reprocess.Run) error {
	docs, err := r.documents(ctx, run.ID, "waiting", 1)
	if err != nil || len(docs) == 0 {
		return err
	}
	busy, err := jobs.Busy(ctx, r.Service.DB.R, r.now())
	if err != nil {
		return err
	}
	if busy {
		p.within(r.Busy)
		return nil
	}
	if ok, err := r.mayNow(ctx, run); err != nil || !ok {
		return err
	}
	if most, err := r.affords(ctx, p, run); err != nil || most == 0 {
		return err
	}
	c, err := r.client(ctx, p, run)
	if err != nil || c == nil {
		return err
	}
	doc := docs[0].id
	ask, held, send, err := r.ask(ctx, p, run, doc)
	if err != nil || !send {
		return err
	}
	ok := false
	if err := r.Service.DB.Write(ctx, func(tx *sql.Tx) error {
		if ok, err = r.may(ctx, tx, run); err != nil || !ok {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE reprocess_documents SET state = 'sent', batch_id = NULL, bytes = ?, held = ?, answer = NULL
			WHERE run_id = ? AND document_id = ?`, ask.Bytes(), held, run.ID, doc)
		return err
	}); err != nil || !ok {
		return err
	}
	p.moved = true

	// No deadline here: Call limits each request, and waits for a provider that asks.
	var raw json.RawMessage
	var u ai.Usage
	failure := guarded(func() (err error) {
		raw, u, err = r.Service.Filer.Call(ctx, run, doc, c, ask)
		return err
	})
	keep := context.WithoutCancel(ctx)
	var e *ai.Error
	if ctx.Err() != nil && failure != nil {
		// Stopped with nothing sent, the document only waits.
		if errors.As(failure, &e) && e.Unsent {
			return r.mark(keep, run.ID, doc, "waiting", time.Time{})
		}
		return nil
	}
	f, about := wait, ""
	down := errors.As(failure, &e) && e.Kind == ai.Temporary
	if failure != nil {
		slog.Warn("reprocessing: no answer for a document", "run", run.ID, "document", doc, "err", failure)
		f, about = judge(failure, e == nil || !e.Unsent)
		// A provider that only asks to wait uses no try up.
		if down && e.Pause && !r.askedTooLong(run.ID, doc) {
			f = later
		}
	} else {
		delete(r.asked, [2]int64{run.ID, doc})
	}
	if err := r.Service.DB.Write(keep, func(tx *sql.Tx) error {
		if err := spend(keep, tx, run, u); err != nil {
			return err
		}
		if failure != nil {
			after := r.now().Add(r.Retry)
			if f == later {
				after = r.now()
			}
			return settle(keep, tx, run.ID, doc, f, after.Unix())
		}
		_, err := tx.ExecContext(keep, `UPDATE reprocess_documents SET state = 'answered', answer = ?, after = 0
			WHERE run_id = ? AND document_id = ?`, string(raw), run.ID, doc)
		return err
	}); err != nil {
		return err
	}
	switch {
	case down:
		return r.resting(keep, p, run.ID, "down")
	case about != "":
		return r.says(keep, p, c, run, about)
	}
	return r.rested(keep, run.ID)
}
