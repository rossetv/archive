package pipeline

// What an update owes, once, the papers filed before it: the release of those
// waiting for a date they do not have, or for an order of day and month that
// they show themselves.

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
	"github.com/rossetv/archive/internal/authz/system"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/store"
)

// dateUntouched holds for a document d that no job is about to read and whose
// date nobody answered, undid or confirmed. Its argument is classify.FieldDate.
const dateUntouched = `d.set_by_person & ? = 0
	AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state IN ('queued', 'running') AND j.kind <> 'embed')
	AND NOT EXISTS (SELECT 1 FROM history h WHERE h.document_id = d.id AND (h.field = 'confirmed'
		OR h.field = 'date' AND (h.undone_at IS NOT NULL OR h.user_id IS NOT NULL OR h.via_claude = 1)))`

// ReleaseDates takes the question about a date from the documents that have none
// to give and from those that show its order, once, when the database asks for it.
func ReleaseDates(ctx context.Context, d *db.DB, now time.Time) error {
	if err := releaseMissing(ctx, d, now); err != nil {
		return err
	}
	return releaseOrders(ctx, d, now)
}

// releaseOrders files the documents that show whether their date is day or month
// first. Each is a transaction of its own, so that a stop loses none and repeats
// none, and one that fails goes on waiting and holds up neither the rest nor the start.
func releaseOrders(ctx context.Context, d *db.DB, now time.Time) error {
	due, err := dueForOrder(ctx, d)
	if err != nil {
		return err
	}
	for _, id := range due {
		looked := func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM date_order_due WHERE document_id = ?`, id)
			return err
		}
		err := d.Write(ctx, func(tx *sql.Tx) error {
			if err := looked(tx); err != nil {
				return err
			}
			var untouched bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents d WHERE d.id = ? AND `+dateUntouched+`)`,
				id, int64(classify.FieldDate)).Scan(&untouched); err != nil || !untouched {
				return err
			}
			return store.SettlePrintedOrder(ctx, tx, system.Principal(), id, now)
		})
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Not the error, which may quote the document.
		slog.Warn("could not tell the order of a document's date", "document", id)
		if err := d.Write(ctx, looked); err != nil {
			slog.Warn("could not take a document off the list of dates to look at", "document", id, "err", err)
		}
	}
	return nil
}

func dueForOrder(ctx context.Context, d *db.DB) (ids []int64, err error) {
	rows, err := d.R.QueryContext(ctx, `SELECT document_id FROM date_order_due ORDER BY document_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func releaseMissing(ctx context.Context, d *db.DB, now time.Time) error {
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
		//nolint:gosec // conditions are fixed text
		rows, err := tx.QueryContext(ctx, `SELECT d.id, d.reason, d.doubts, d.sender_id IS NULL, COALESCE(d.collection_id, 0), d.set_by_person
			FROM documents d WHERE d.status = 'needs_look' AND d.step = ? AND d.doc_date IS NULL AND d.missed_pages = '[]'
				AND d.ai_blocked = 0 AND d.awaiting_rules = 0 AND NOT `+query.Held("d")+`
				AND `+dateUntouched, fixDate, int64(classify.FieldDate))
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

// release files or keeps waiting a document with no date as a new reading with
// the same answer would.
func release(ctx context.Context, tx *sql.Tx, set attributes.Set, w dateWait, now time.Time) error {
	doubts, err := storedDoubts(w.doubts)
	if err != nil {
		slog.Warn("could not read a document's questions", "document", w.id, "err", err)
		return nil
	}
	// A date that was read or offered and could not be used is still to be asked about.
	if w.reason == reasonBadDate || slices.ContainsFunc(doubts, func(q classify.Doubt) bool {
		return q.Field == "date" && (q.Value != "" || slices.ContainsFunc(q.Others, func(o classify.Alternative) bool { return !classify.PlausibleDate(o.Value, now) }))
	}) {
		return nil
	}
	byHand, err := addedByHand(ctx, tx, w.id)
	if err != nil {
		return err
	}
	said := w.reason
	if said == reasonUnsure {
		said = ""
	}
	for _, q := range doubts {
		if said == StoredReason(q.Why) {
			said = q.Why
		}
	}
	applies := func(key string) bool {
		a, ok := set.ByKey(key)
		return ok && a.On() && a.Applies(w.collection)
	}
	res := classify.Stored(set, said, doubts)
	res.Settle(applies, func(key string) bool { return byHand[key] || w.bits&fieldOf[key] != 0 })
	status, step, reason := "ready", "", ""
	if res.NeedsLook {
		status = "needs_look"
		step, reason = waitsOn(res, w.noSender && w.bits&classify.FieldSender == 0)
	}
	stored, err := doubtsJSON(res.Doubts)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET status = ?, step = ?, reason = ?, doubts = ?, updated_at = ? WHERE id = ?`,
		status, step, reason, stored, now.Unix(), w.id); err != nil {
		return err
	}
	// Set on its own: the change of status above would clear it.
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET doubt = ? WHERE id = ?`, step == fixRetry, w.id); err != nil {
		return err
	}
	if err := releaseHeld(ctx, tx, w.id); err != nil {
		return err
	}
	return noteNoDate(ctx, tx, w.id, res.NoDate, now)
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

// noteNoDate records that the document has no date, as Archive's own doing, with
// the question q that is then not put, which undoing the entry asks. It takes the
// place of such an entry from an earlier reading.
func noteNoDate(ctx context.Context, tx *sql.Tx, id int64, q *classify.DateQuestion, now time.Time) error {
	var last int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM (SELECT * FROM history WHERE document_id = ? AND field = 'date' ORDER BY id DESC LIMIT 1)
		WHERE undone_at IS NULL AND user_id IS NULL AND via_claude = 0 AND `+store.IsNoDateNote, id).Scan(&last)
	if err == nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM history WHERE id = ?1 OR document_id = ?2 AND field = 'settled' AND new = ?1`, last, id)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	note, err := store.NoDateNote(q)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, field, new) VALUES (?, ?, 'date', ?)`, id, now.Unix(), note)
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
