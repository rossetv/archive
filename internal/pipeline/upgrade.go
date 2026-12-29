package pipeline

// What an update owes the papers filed before it, each done once: the release
// of those waiting for a date they do not have, and another reading of the PDFs
// whose notes were not read.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/pdf"
)

// The reason stored for a missing date the model said nothing about.
const oldReasonNoDate = "The date is missing"

// ReleaseDates takes the question about a date from the documents that have none
// to give, once, when the database asks for it, in one transaction.
func ReleaseDates(ctx context.Context, d *db.DB, now time.Time) error {
	return d.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM date_release_due`)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n == 0 {
			return err
		}
		set, err := attributes.Load(ctx, tx)
		if err != nil {
			return err
		}
		// A date a person answered, undid or confirmed is left as it is.
		rows, err := tx.QueryContext(ctx, `SELECT d.id, d.reason, d.doubts, d.sender_id IS NULL, COALESCE(d.collection_id, 0), d.set_by_person
			FROM documents d WHERE d.status = 'needs_look' AND d.step = ? AND d.doc_date IS NULL AND d.missed_pages = '[]'
				AND d.ai_blocked = 0 AND d.awaiting_rules = 0 AND d.set_by_person & ? = 0
				AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state IN ('queued', 'running'))
				AND NOT EXISTS (SELECT 1 FROM history h WHERE h.document_id = d.id AND (h.field = 'confirmed'
					OR h.field = 'date' AND (h.undone_at IS NOT NULL OR h.user_id IS NOT NULL OR h.via_claude = 1)))`,
			fixDate, int64(classify.FieldDate))
		if err != nil {
			return err
		}
		var all []dateWait
		for rows.Next() {
			var w dateWait
			if err := rows.Scan(&w.id, &w.reason, &w.doubts, &w.noSender, &w.collection, &w.bits); err != nil {
				_ = rows.Close()
				return err
			}
			all = append(all, w)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, w := range all {
			if err := release(ctx, tx, set, w, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// dateWait is a document waiting on a date.
type dateWait struct {
	id, collection int64
	reason, doubts string
	noSender       bool
	bits           classify.Field
}

func release(ctx context.Context, tx *sql.Tx, set attributes.Set, w dateWait, now time.Time) error {
	doubts, err := storedDoubts(w.doubts)
	if err != nil {
		slog.Warn("could not read a document's questions", "document", w.id, "err", err)
		return nil
	}
	ours := w.reason == oldReasonNoDate
	for _, q := range doubts {
		if q.Field != "date" {
			continue
		}
		// A date that is offered and could not be used is still to be asked about.
		if q.Value != "" || slices.ContainsFunc(q.Others, func(o classify.Alternative) bool { return !classify.PlausibleDate(o.Value, now) }) {
			return nil
		}
		ours = ours || w.reason == StoredReason(q.Why)
	}
	if !ours {
		return nil
	}
	byHand, err := addedByHand(ctx, tx, w.id)
	if err != nil {
		return err
	}
	left := slices.DeleteFunc(doubts, func(q classify.Doubt) bool {
		return q.Field == "date" || byHand[q.Field] || w.bits&fieldOf[q.Field] != 0
	})
	status, step, reason, doubt := "ready", "", "", false
	sender, ok := set.ByKey("sender")
	switch {
	case w.noSender && w.bits&classify.FieldSender == 0 && ok && sender.On() && sender.Applies(w.collection) && sender.Ask:
		status, step, reason = "needs_look", fixSender, "The sender is missing"
		if i := slices.IndexFunc(left, func(q classify.Doubt) bool { return q.Field == "sender" }); i >= 0 {
			reason = cmp.Or(StoredReason(left[i].Why), reason)
		}
	case len(left) > 0:
		status, step, reason, doubt = "needs_look", fixRetry, cmp.Or(StoredReason(left[0].Why), reasonUnsure), true
	}
	stored, err := doubtsJSON(left)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET status = ?, step = ?, reason = ?, doubts = ?, updated_at = ? WHERE id = ?`,
		status, step, reason, stored, now.Unix(), w.id); err != nil {
		return err
	}
	// Set on its own: the change of status above would clear it.
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET doubt = ? WHERE id = ?`, doubt, w.id); err != nil {
		return err
	}
	if err := releaseHeld(ctx, tx, w.id); err != nil {
		return err
	}
	return noteNoDate(ctx, tx, w.id, now)
}

// releaseHeld takes the date out of the questions kept for attributes that are
// off, or it would be asked again when one is turned on.
func releaseHeld(ctx context.Context, tx *sql.Tx, id int64) error {
	var stored string
	err := tx.QueryRowContext(ctx, `SELECT doubts FROM held_questions WHERE document_id = ?`, id).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	held, err := storedDoubts(stored)
	if err != nil {
		slog.Warn("could not read a document's held questions", "document", id, "err", err)
		return nil
	}
	held = slices.DeleteFunc(held, func(q classify.Doubt) bool { return q.Field == "date" })
	if len(held) == 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM held_questions WHERE document_id = ?`, id)
		return err
	}
	if stored, err = doubtsJSON(held); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE held_questions SET step = ?, reason = ?, doubts = ?, doubt = 1 WHERE document_id = ?`,
		fixRetry, cmp.Or(StoredReason(held[0].Why), reasonUnsure), stored, id)
	return err
}

// noteNoDate records that the document has no date, as Archive's own doing.
// Undoing it asks for one again.
func noteNoDate(ctx context.Context, tx *sql.Tx, id int64, now time.Time) error {
	res, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, field, new) VALUES (?, ?, 'date', ?)`, id, now.Unix(), strJSON("no date"))
	if err != nil {
		return err
	}
	entry, err := res.LastInsertId()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO history (document_id, at, field, new) VALUES (?, ?, 'settled', ?)`, id, now.Unix(), entry)
	return err
}

func storedDoubts(stored string) (out []classify.Doubt, err error) {
	if stored == "" {
		return nil, nil
	}
	return out, json.Unmarshal([]byte(stored), &out)
}

func doubtsJSON(doubts []classify.Doubt) (string, error) {
	if len(doubts) == 0 {
		return "", nil
	}
	b, err := json.Marshal(doubts)
	return string(b), err
}

// RereadNoted reads again, every page by the model, the filed PDFs that carry
// notes, stamps or filled fields. It takes one at a time, gives way to the queue
// and waits while no AI is set up. It returns once all outside the Trash have
// been looked at, or when ctx ends.
func (p *Pipeline) RereadNoted(ctx context.Context) {
	for ctx.Err() == nil {
		left, asked, err := p.rereadNext(ctx)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				slog.Error("could not look for notes on filed documents", "err", err)
			}
			return
		case !left:
			return
		case !asked:
			select {
			case <-ctx.Done():
			case <-time.After(p.rereadWait):
			}
		}
	}
}

// rereadNext looks at one file. left says whether any remain to be looked at,
// asked whether this call dealt with one.
func (p *Pipeline) rereadNext(ctx context.Context) (left, asked bool, err error) {
	err = p.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM notes_unchecked n JOIN documents d ON d.id = n.document_id
		WHERE d.trashed_at IS NULL)`).Scan(&left)
	if err != nil || !left {
		return left, false, err
	}
	if busy, err := jobs.Busy(ctx, p.DB.R, p.Now()); err != nil || busy {
		return true, false, err
	}
	if ready, err := p.canReread(ctx); err != nil || !ready {
		return true, false, err
	}
	var id int64
	var sha string
	err = p.DB.R.QueryRowContext(ctx, `SELECT d.id, d.sha256 FROM notes_unchecked n JOIN documents d ON d.id = n.document_id
		WHERE `+idleDocument+` ORDER BY d.id LIMIT 1`).Scan(&id, &sha)
	if errors.Is(err, sql.ErrNoRows) {
		return true, false, nil
	}
	if err != nil {
		return true, false, err
	}
	noted, err := p.hasNotes(ctx, id, sha)
	if err != nil {
		return true, false, err
	}
	if !noted {
		err = p.DB.Write(ctx, func(tx *sql.Tx) error { return looked(ctx, tx, id) })
		return true, err == nil, err
	}
	asked, err = p.reread(ctx, id)
	return true, asked, err
}

// idleDocument holds for a document d that is out of the Trash and being
// neither read nor filed.
const idleDocument = `d.trashed_at IS NULL AND d.status <> 'processing' AND NOT EXISTS
	(SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state IN ('queued', 'running') AND j.kind <> 'embed')`

// canReread reports whether there is an AI to read with and to file with.
func (p *Pipeline) canReread(ctx context.Context) (bool, error) {
	if _, _, ready, err := p.Ready(ctx); err != nil || !ready {
		return false, err
	}
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return false, err
	}
	_, err = p.client(ctx, cfg.OCR)
	if errors.Is(err, ErrNoKey) {
		return false, nil
	}
	return err == nil, err
}

// hasNotes is false for a file that cannot be looked into, which would be no
// better read again. An error that does not name the file is returned.
func (p *Pipeline) hasNotes(ctx context.Context, id int64, sha string) (bool, error) {
	noted := false
	path, err := p.Files.Path(sha)
	if err == nil {
		var doc *pdf.Doc
		if doc, err = p.PDF.Open(ctx, path); err == nil {
			noted, err = doc.HasNotes(ctx)
			_ = doc.Close(context.WithoutCancel(ctx))
		}
	}
	for _, about := range []error{fs.ErrNotExist, pdf.ErrEncrypted, pdf.ErrTooManyPages, pdf.ErrInvalid, pdf.ErrFailed, pdf.ErrUnread, pdf.ErrTooSlow} {
		if errors.Is(err, about) && ctx.Err() == nil {
			slog.Warn("could not look for notes on a document", "document", id, "err", err)
			return false, nil
		}
	}
	return noted, err
}

func looked(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM notes_unchecked WHERE document_id = ?`, id)
	return err
}

// reread queues what a person's Read again would, keeping what the document had
// so that a failure gives it back. It reports false where the document is no
// longer idle.
func (p *Pipeline) reread(ctx context.Context, id int64) (bool, error) {
	queued := false
	err := p.DB.Write(ctx, func(tx *sql.Tx) error {
		was := filed{}
		err := tx.QueryRowContext(ctx, `SELECT d.status, d.step, d.reason, d.ai_blocked, d.doubt FROM documents d WHERE d.id = ? AND `+idleDocument, id).
			Scan(&was.Status, &was.Step, &was.Reason, &was.Blocked, &was.Doubt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, field) VALUES (?, ?, 'reread')`, id, p.Now().Unix())
		if err != nil {
			return err
		}
		if was.Entry, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := clearReread(ctx, tx, id); err != nil {
			return err
		}
		if err := p.requeue(ctx, tx, id, KindExtract, stepReading, extractPayload{ForceOCR: true, Restore: &was}); err != nil {
			return err
		}
		queued = true
		return looked(ctx, tx, id)
	})
	if err == nil && queued {
		p.Queue.Wake()
	}
	return queued, err
}

// giveBack returns a document to how it was before a whole reading that failed.
func (p *Pipeline) giveBack(ctx context.Context, tx *sql.Tx, id int64, was *filed) error {
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET status = ?, step = ?, reason = ?, ai_blocked = ?, updated_at = ? WHERE id = ?`,
		was.Status, was.Step, was.Reason, was.Blocked, p.Now().Unix(), id); err != nil {
		return err
	}
	// Set on its own: the change of status above would clear it.
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET doubt = ? WHERE id = ?`, was.Doubt, id); err != nil {
		return err
	}
	if err := clearReread(ctx, tx, id); err != nil {
		return err
	}
	// With no entry to take back, the new pages are in and want their vectors.
	if was.Entry == 0 {
		return p.next(ctx, tx, id, KindEmbed, nil)
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM history WHERE id = ?`, was.Entry)
	return err
}
