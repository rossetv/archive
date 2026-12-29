package pipeline

// What an update owes, once, the papers filed before it: the release of those
// waiting for a date they do not have.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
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
