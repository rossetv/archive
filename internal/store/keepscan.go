package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/copies"
)

// errLeftToPerson rolls back a choice of scan that is a person's to make.
var errLeftToPerson = errors.New("store: which scan to keep is left to a person")

// KeepScan is Archive's own answer to which of two scans to keep, "new" or
// "old", given with the system principal. It changes nothing unless the pair is
// open and still to be decided; where the choice would not be safe it leaves the
// question open for a person, for good. later reports that one of the two is
// still being read, so that it is worth another try.
func (s *Store) KeepScan(ctx context.Context, p authz.Principal, pair int64, keep string) (later bool, err error) {
	if keep != "new" && keep != "old" {
		return false, invalid(`keep "new" or "old"`)
	}
	answered := false
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		later, answered = false, false
		c := copyPair{id: pair}
		var reading bool
		err := tx.QueryRowContext(ctx, `SELECT cp.old_id, cp.new_id, cp.asks_id, o.status = 'processing' OR n.status = 'processing'
			FROM copy_pairs cp JOIN documents o ON o.id = cp.old_id JOIN documents n ON n.id = cp.new_id
			WHERE cp.id = ? AND cp.state = 'open' AND cp.untried > 0`, pair).Scan(&c.old, &c.neu, &c.asks, &reading)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if ok, err := copies.EligiblePair(ctx, tx, pair); err != nil || !ok {
			return err
		}
		if reading {
			later = true
			return nil
		}
		answered = true
		return s.newEditor(ctx, tx, p, "").chooseCopy(c, keep)
	})
	if errors.Is(err, errLeftToPerson) {
		return false, s.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE copy_pairs SET untried = 0 WHERE id = ?", pair)
			return err
		})
	}
	if err == nil && answered {
		s.wake()
	}
	return later, err
}

// chooseCopy answers as a person would, and gives errLeftToPerson where that
// would take the paper from somebody, show somebody more than the document they
// could see, drop a scan a person stood by, or leave the kept scan reading
// otherwise than a person had set on either.
func (e *editor) chooseCopy(c copyPair, keep string) error {
	kept, dropped := c.neu, c.old
	if keep == "old" {
		kept, dropped = c.old, c.neu
	}
	if may, err := copies.OwnerMayAnswer(e.ctx, e.tx, c.id); err != nil {
		return err
	} else if !may {
		return errLeftToPerson
	}
	var stoodBy bool
	// An answer undone, "keep both", or a scan that was dropped and is live again.
	// The pair tells of the other scan too, the history of a pair that has gone.
	if err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM copy_pairs WHERE answer = 'both' AND ?1 IN (old_id, new_id))
		OR EXISTS (SELECT 1 FROM history h WHERE h.document_id = ?1 AND (
		h.field = ?2 AND (h.undone_at IS NOT NULL OR h.new ->> '$.answer' <> h.new ->> '$.this')
		OR h.field = ?3 AND h.undone_at IS NOT NULL))`, dropped, fieldCopy, fieldTrash).Scan(&stoodBy); err != nil {
		return err
	}
	if stoodBy {
		return errLeftToPerson
	}

	before, err := copies.Viewers(e.ctx, e.tx, kept)
	if err != nil {
		return err
	}
	others, err := copies.Viewers(e.ctx, e.tx, dropped)
	if err != nil {
		return err
	}
	fields, err := e.copyFields()
	if err != nil {
		return err
	}
	onKept, err := e.byHand(kept, fields)
	if err != nil {
		return err
	}
	onDropped, err := e.byHand(dropped, fields)
	if err != nil {
		return err
	}
	more, err := e.tellsMore(c.id, kept, keep, fields)
	if err != nil {
		return err
	}

	if _, err := e.answerCopy(c, keep, onDropped); err != nil {
		return err
	}
	now, err := copies.Viewers(e.ctx, e.tx, kept)
	if err != nil {
		return err
	}
	lacks := func(list []int64) func(int64) bool {
		return func(u int64) bool { return !slices.Contains(list, u) }
	}
	if slices.ContainsFunc(slices.Concat(before, others), lacks(now)) ||
		(more || len(onKept) > 0) && slices.ContainsFunc(now, lacks(before)) {
		return errLeftToPerson
	}
	// The rules have yet to place a paper that waits for them, maybe out of sight of
	// those who read the other.
	var opens bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT k.awaiting_rules > d.awaiting_rules FROM documents k, documents d WHERE k.id = ? AND d.id = ?",
		kept, dropped).Scan(&opens); err != nil {
		return err
	}
	if opens {
		return errLeftToPerson
	}
	return e.stillByHand(kept, onKept, onDropped)
}

// tellsMore reports whether the scan to be kept, as it is before the answer, may
// tell who could not see it more than the other scan does: it was placed out of
// their sight, came by email, bears a mark of its own, or a person typed on it. A
// last line that the other cuts off is printed, and part of the document.
func (e *editor) tellsMore(pair, kept int64, keep string, fields []string) (more bool, err error) {
	// What was typed and since taken back is still read in the history.
	err = e.tx.QueryRowContext(e.ctx, `SELECT d.awaiting_rules = 0 OR d.source = 'email'
		OR EXISTS (SELECT 1 FROM json_each(cp.look, '$.' || ?1 || '.only') WHERE value <> 'last_line')
		OR EXISTS (SELECT 1 FROM history WHERE document_id = d.id
			AND (user_id IS NOT NULL OR user_gone = 1 OR via_claude = 1) AND field IN (SELECT value FROM json_each(?2)))
		FROM documents d, copy_pairs cp WHERE d.id = ?3 AND cp.id = ?4`, keep, marshal(fields).String, kept, pair).Scan(&more)
	return more, err
}

// byHand is what a person had set on the paper, by field. One they emptied is
// there without a value.
func (e *editor) byHand(doc int64, fields []string) (map[string]sql.NullString, error) {
	out := map[string]sql.NullString{}
	for _, f := range fields {
		if set, err := e.marked(doc, f); err != nil {
			return nil, err
		} else if !set {
			continue
		}
		v, err := e.value(doc, f)
		if err != nil {
			return nil, err
		}
		out[f] = v
	}
	return out, nil
}

// takeMarks marks as set by hand, and as no guess, each detail of the kept scan
// that reads what a person had set on the other, so that no later filing changes it.
func (e *editor) takeMarks(kept int64, onDropped map[string]sql.NullString, rec *copyDoc) error {
	if len(onDropped) == 0 {
		return nil
	}
	d, err := e.load(kept, authz.Live)
	if err != nil {
		return err
	}
	for f, was := range onDropped {
		v, err := e.value(kept, f)
		if err != nil {
			return err
		}
		if set, err := e.marked(kept, f); err != nil {
			return err
		} else if set || !sameValue(v, raw(was)) {
			continue
		}
		key := attributes.KeyOfHistoryField(f)
		guessed, err := GuessRow(e.ctx, e.tx, kept, key)
		if err != nil {
			return err
		}
		if err := SetGuessRow(e.ctx, e.tx, kept, key, false); err != nil {
			return err
		}
		if err := e.mark(d, f, true); err != nil {
			return err
		}
		rec.Fields = append(rec.Fields, copyField{Field: f, Was: raw(v), Became: raw(v), Guess: &guessed})
	}
	return e.finish(d)
}

// stillByHand holds the kept scan to what a person had set on either.
func (e *editor) stillByHand(kept int64, onKept, onDropped map[string]sql.NullString) error {
	for f, was := range onDropped {
		v, err := e.value(kept, f)
		if err != nil {
			return err
		}
		// Of a note the other may say more, unless it was emptied.
		if !sameValue(v, raw(was)) && (f != "note" || !filled(was) || !holdsValue(f, v, was)) {
			return errLeftToPerson
		}
	}
	for f, was := range onKept {
		v, err := e.value(kept, f)
		if err != nil {
			return err
		}
		if !sameValue(v, raw(was)) {
			return errLeftToPerson
		}
		set, err := e.marked(kept, f)
		if err != nil {
			return err
		}
		if set {
			continue
		}
		// The same value taken from the other scan loses the mark that a person chose it.
		d, err := e.load(kept, authz.Live)
		if err != nil {
			return err
		}
		if err := e.mark(d, f, true); err != nil {
			return err
		}
		if err := e.finish(d); err != nil {
			return err
		}
	}
	return nil
}
