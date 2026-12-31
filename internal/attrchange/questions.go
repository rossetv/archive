package attrchange

// A question in Review about an attribute that is off waits with it: it is
// taken out of the document and kept in held_questions until the attribute is
// on again.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/pipeline"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/store"
)

const (
	stepRetry  = "retry" // the AI was unsure of what it read
	stepSender = "sender"
	stepDate   = "date"

	unsure = "The details may be wrong"
)

// waiting is what a document waits for.
type waiting struct {
	id           int64
	status, step string
	reason       string
	doubt        bool
	doubts       []classify.Doubt
	pages        bool // it asks about its unread pages, whatever else it asks
}

// questions makes every document's questions match the attributes that are on.
func (s *Service) questions(ctx context.Context, tx *sql.Tx, set attributes.Set) error {
	if err := s.bringBack(ctx, tx, set); err != nil {
		return err
	}
	return s.hold(ctx, tx, set)
}

func about(set attributes.Set, field string) bool {
	return field == "title" || field == "date" || set.On(field)
}

func parse(stored string) ([]classify.Doubt, error) {
	var out []classify.Doubt
	if stored == "" {
		return nil, nil
	}
	return out, json.Unmarshal([]byte(stored), &out)
}

func (s *Service) hold(ctx context.Context, tx *sql.Tx, set attributes.Set) error {
	// A held paper is left alone: with nothing more to ask it would be filed.
	//nolint:gosec // the predicate is query.Held
	rows, err := tx.QueryContext(ctx, `SELECT d.id, d.status, d.step, d.reason, d.doubt, d.doubts, d.missed_pages FROM documents d
		WHERE d.status = 'needs_look' AND (d.doubt = 1 OR d.step IN ('sender', 'date')) AND NOT `+query.Held("d"))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var all []waiting
	for rows.Next() {
		var w waiting
		var stored, missed string
		if err := rows.Scan(&w.id, &w.status, &w.step, &w.reason, &w.doubt, &stored, &missed); err != nil {
			return err
		}
		if w.pages, err = store.AsksPages(missed, w.reason); err != nil {
			return err
		}
		if w.doubts, err = parse(stored); err != nil {
			return err
		}
		all = append(all, w)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, w := range all {
		var kept, hidden []classify.Doubt
		for _, d := range w.doubts {
			if about(set, d.Field) {
				kept = append(kept, d)
			} else {
				hidden = append(hidden, d)
			}
		}
		noSender := w.step == stepSender && !set.On("sender")
		asked := w.doubts
		if noSender && !asks(asked, "sender") {
			why := w.reason
			if store.ReasonOfAnother(why, "sender", w.doubts) {
				why = ""
			}
			asked = append(slices.Clone(asked), classify.Doubt{Field: "sender", Why: why})
			hidden = append(hidden, asked[len(asked)-1])
		}
		if len(hidden) == 0 {
			continue
		}
		was := w
		if w.pages { // accepted by then, they are not to come back with the question
			was.reason = reasonFor(w.step, "", asked)
		}
		if err := s.keep(ctx, tx, was, asked); err != nil {
			return err
		}
		next := w
		next.doubts = kept
		if noSender {
			next.step, next.doubt = stepRetry, true
		}
		// A missing date or sender holds the document by itself, as unread pages do.
		switch {
		case w.pages:
			next.doubt = len(kept) > 0
		case next.step == stepRetry && ofNoQuestion(w.reason, asked):
			next.doubt = true
		case len(kept) == 0 && next.step == stepRetry:
			next.status, next.step, next.reason, next.doubt = "ready", "", "", false
		default:
			next.reason = reasonFor(next.step, w.reason, kept)
		}
		if err := s.put(ctx, tx, next); err != nil {
			return err
		}
	}
	return nil
}

// ofNoQuestion reports whether a document waits for something none of its
// questions names, such as a page hard to read.
func ofNoQuestion(reason string, doubts []classify.Doubt) bool {
	return reason != "" && reason != unsure && !store.ReasonOfAnother(reason, "", doubts)
}

// reasonFor is why a document still waits once some of its questions are held:
// what was stored may be about one of those.
func reasonFor(step, stored string, left []classify.Doubt) string {
	why := func(field string) string {
		for _, d := range left {
			if d.Field == field {
				return d.Why
			}
		}
		return ""
	}
	switch step {
	case stepDate:
		// The fixed sentence about a date that was read says nothing of the rest.
		if stored == "The date on this document could not be used" {
			return stored
		}
		return cmp.Or(why("date"), "The date is missing")
	case stepSender:
		return cmp.Or(why("sender"), "The sender is missing")
	}
	if len(left) == 0 {
		return unsure
	}
	return cmp.Or(pipeline.StoredReason(left[0].Why), unsure)
}

func asks(doubts []classify.Doubt, field string) bool {
	return slices.ContainsFunc(doubts, func(d classify.Doubt) bool { return d.Field == field })
}

// keep remembers all the document asks, in its order: those it no longer shows
// are the held ones. The step and reason kept are from before any was held.
func (s *Service) keep(ctx context.Context, tx *sql.Tx, w waiting, all []classify.Doubt) error {
	var stored string
	err := tx.QueryRowContext(ctx, `SELECT doubts FROM held_questions WHERE document_id = ?`, w.id).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	held, err := parse(stored)
	if err != nil {
		return err
	}
	for _, d := range all {
		if !asks(held, d.Field) {
			held = append(held, d)
		}
	}
	b, err := json.Marshal(held)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO held_questions (document_id, step, reason, doubts, doubt, held_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (document_id) DO UPDATE SET doubts = excluded.doubts`, w.id, w.step, w.reason, string(b), w.doubt, s.now().Unix())
	return err
}

func (s *Service) put(ctx context.Context, tx *sql.Tx, w waiting) error {
	stored := ""
	if len(w.doubts) > 0 {
		b, err := json.Marshal(w.doubts)
		if err != nil {
			return err
		}
		stored = string(b)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET status = ?, step = ?, reason = ?, doubts = ?, updated_at = ? WHERE id = ?`,
		w.status, w.step, w.reason, stored, s.now().Unix(), w.id); err != nil {
		return err
	}
	// Set on its own: a change of status or reason clears it.
	_, err := tx.ExecContext(ctx, `UPDATE documents SET doubt = ? WHERE id = ?`, w.doubt, w.id)
	return err
}

type held struct {
	waiting // the document now
	was     struct {
		step, reason, doubts string
		doubt                bool
	}
	filed bool // read again since
}

func (s *Service) bringBack(ctx context.Context, tx *sql.Tx, set attributes.Set) error {
	rows, err := tx.QueryContext(ctx, `SELECT d.id, d.status, d.step, d.reason, d.doubt, d.doubts, h.step, h.reason, h.doubts, h.doubt, d.missed_pages,
		d.status = 'processing' OR EXISTS (SELECT 1 FROM history r WHERE r.document_id = d.id AND r.field IN ('reread', 'reclassify') AND r.at >= h.held_at)
		FROM held_questions h JOIN documents d ON d.id = h.document_id`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var all []held
	for rows.Next() {
		var h held
		var stored, missed string
		if err := rows.Scan(&h.id, &h.status, &h.step, &h.reason, &h.doubt, &stored, &h.was.step, &h.was.reason, &h.was.doubts, &h.was.doubt, &missed, &h.filed); err != nil {
			return err
		}
		if h.pages, err = store.AsksPages(missed, h.reason); err != nil {
			return err
		}
		if h.doubts, err = parse(stored); err != nil {
			return err
		}
		all = append(all, h)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, h := range all {
		if err := s.bringBackOne(ctx, tx, set, h); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) bringBackOne(ctx context.Context, tx *sql.Tx, set attributes.Set, h held) error {
	forget := func() error {
		_, err := tx.ExecContext(ctx, `DELETE FROM held_questions WHERE document_id = ?`, h.id)
		return err
	}
	// A new reading has asked its own questions.
	if h.filed {
		return forget()
	}
	doubts, err := parse(h.was.doubts)
	if err != nil {
		return err
	}
	// Settled since, the document has answered all it was still showing.
	if h.status == "ready" {
		doubts = slices.DeleteFunc(doubts, func(d classify.Doubt) bool { return asks(h.doubts, d.Field) })
	}
	// It asks again in the order it did: what it shows now and what comes back.
	var next, back []classify.Doubt
	still := false
	for _, d := range doubts {
		switch {
		case h.status != "ready" && asks(h.doubts, d.Field):
			next = append(next, d)
		case !about(set, d.Field):
			still = true
		default:
			byHand, err := setByHand(ctx, tx, set, d.Field, h.id)
			if err != nil {
				return err
			}
			if !byHand {
				next, back = append(next, d), append(back, d)
			}
		}
	}
	// A document now waiting for something else keeps what is held for later.
	asking := h.status == "needs_look" && (h.doubt || h.pages || h.step == stepSender || h.step == stepDate)
	if len(back) > 0 && h.status != "ready" && !asking {
		return nil
	}
	if len(back) > 0 {
		accepted, err := acceptedAs(ctx, tx, h.id, h.was.reason)
		if err != nil {
			return err
		}
		now := h.waiting
		now.doubts = next
		switch {
		case h.pages:
			now.doubt = true
		case now.status == "ready":
			now.status, now.step, now.doubt = "needs_look", stepRetry, true
			// With nothing of it answered in between, it waits as it did.
			if len(h.doubts) == 0 && !still && h.was.step == stepRetry && !accepted {
				now.reason, now.doubt = h.was.reason, h.was.doubt
			} else {
				now.reason = cmp.Or(pipeline.StoredReason(back[0].Why), unsure)
			}
		case !still && h.was.step != stepSender && !accepted:
			now.reason = h.was.reason
		}
		if h.was.step == stepSender && asks(back, "sender") && now.step != stepDate && !h.pages {
			now.step, now.reason, now.doubt = stepSender, h.was.reason, false
		}
		if err := s.put(ctx, tx, now); err != nil {
			return err
		}
	}
	if !still {
		return forget()
	}
	b, err := json.Marshal(doubts)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE held_questions SET doubts = ? WHERE document_id = ?`, string(b), h.id)
	return err
}

// acceptedAs reports whether a person accepted the document, or put it right,
// when it waited for reason, and has not had it read again since.
func acceptedAs(ctx context.Context, tx *sql.Tx, doc int64, reason string) (yes bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history h WHERE h.document_id = ?1 AND h.undone_at IS NULL
		AND (h.field = 'confirmed' AND h.old ->> '$.reason' = ?2
			OR EXISTS (SELECT 1 FROM history s WHERE s.document_id = ?1 AND s.field = 'settled' AND s.new = h.id AND s.old ->> '$' = ?2))
		AND NOT EXISTS (SELECT 1 FROM history r WHERE r.document_id = ?1 AND r.field IN ('reread', 'reclassify') AND r.id > h.id))`, doc, reason).Scan(&yes)
	return yes, err
}

// setByHand reports whether a person has set the doubted attribute, which
// answers the question.
func setByHand(ctx context.Context, tx *sql.Tx, set attributes.Set, field string, doc int64) (bool, error) {
	a, ok := set.ByKey(field)
	if !ok {
		return false, nil
	}
	marked, mark := handMark(a, "?")
	var yes bool
	err := tx.QueryRowContext(ctx, "SELECT "+marked, doc, mark).Scan(&yes) //nolint:gosec // conditions are fixed text
	return yes, err
}

// handMark is a condition true where a person has set a on the document id, with
// its one argument, which follows those of id.
func handMark(a attributes.Attribute, id string) (string, any) {
	if bit := bitOf(a); bit != 0 {
		return "EXISTS (SELECT 1 FROM documents m WHERE m.id = " + id + " AND m.set_by_person & ? <> 0)", int64(bit)
	}
	return "EXISTS (SELECT 1 FROM document_by_hand m WHERE m.document_id = " + id + " AND m.attribute_id = ?)", a.ID
}

// bitOf is the bit of documents.set_by_person for one of the first five, else 0.
func bitOf(a attributes.Attribute) classify.Field {
	switch a.Builtin {
	case "sender":
		return classify.FieldSender
	case "type":
		return classify.FieldType
	case "person":
		return classify.FieldPerson
	case "tag":
		return classify.FieldTags
	case "note":
		return classify.FieldNote
	}
	return 0
}
