package store

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
)

// noDateNote is what the history keeps where Archive found that a document has
// no date: the question it did not ask, so that Undo can.
type noDateNote struct {
	Name   string          `json:"name"` // noDateMark
	Reason string          `json:"reason,omitempty"`
	Doubt  *classify.Doubt `json:"doubt,omitempty"`
	// Was is what the document waited for when Undo put the question.
	Was *waited `json:"was,omitempty"`
}

type waited struct {
	Step   string `json:"step"`
	Reason string `json:"reason"`
	Doubts string `json:"doubts"`
	Doubt  bool   `json:"doubt"`
}

// IsNoDateNote is a condition true of a history entry that holds a NoDateNote.
const IsNoDateNote = `new ->> '$.name' = '` + noDateMark + `'`

// NoDateNote is the history value of Archive finding that a document has no
// date. q is the question it did not ask, or nil.
func NoDateNote(q *classify.DateQuestion) (string, error) {
	n := noDateNote{Name: noDateMark}
	if q != nil {
		n.Reason, n.Doubt = q.Reason, q.Doubt
	}
	b, err := json.Marshal(n)
	return string(b), err
}

// readNoDateNote is false for a value that is no such note, as when a person
// said that there is no date.
func readNoDateNote(field string, v sql.NullString) (n noDateNote, ok bool) {
	return n, field == "date" && strings.HasPrefix(v.String, "{") && json.Unmarshal([]byte(v.String), &n) == nil && n.Name == noDateMark
}

// words tells of the note in the history.
func (n noDateNote) words() string {
	why, seen := n.Reason, []string(nil)
	if n.Doubt != nil {
		why = cmp.Or(n.Doubt.Why, why)
		for _, o := range n.Doubt.Others {
			seen = append(seen, o.Value)
		}
	}
	out := "Marked as having no date"
	if why = strings.TrimRight(why, ". "); why != "" && why != classify.DateMissing {
		out += ". " + why
	}
	if len(seen) > 0 {
		out += ". Seen on the paper: " + joined(longDates(seen))
	}
	return out
}

// asksAgain reports whether undoing a noDateNote can put its question: the
// document waits for nothing, or for an answer about what was read. Unread pages
// are asked about first: an answer to the date would settle them unseen.
func (d docLog) asksAgain() bool {
	return canReopen(d.status, d.step) || d.status == "needs_look" && !d.pages && (d.doubt || d.step == "sender")
}

// AsksPages reports whether reason is that of a paper which asks about its pages
// left to read, the stored list missed.
func AsksPages(missed, reason string) (bool, error) {
	var pages []int
	if err := json.Unmarshal([]byte(missed), &pages); err != nil {
		return false, err
	}
	return len(pages) > 0 && reason == UnreadReason(pages), nil
}

// dateNote is the noDateNote that the entry hid holds, else the one whose question
// hid answered, with the id of its entry, 0 for none. A reading since makes the
// question another.
func (e *editor) dateNote(doc, hid int64) (id int64, n noDateNote, err error) {
	var note sql.NullString
	err = e.tx.QueryRowContext(e.ctx, `SELECT h.id, h.new FROM history h WHERE h.document_id = ?2 AND h.field = 'date' AND `+IsNoDateNote+`
		AND (h.id = ?1 OR h.id < ?1 AND h.undone_at <= (SELECT a.at FROM history a WHERE a.id = ?1 AND a.field = 'date')
			AND NOT EXISTS (SELECT 1 FROM history r
				WHERE r.document_id = h.document_id AND r.field IN ('reread', 'reclassify') AND r.at >= h.undone_at))
		ORDER BY h.id DESC LIMIT 1`, hid, doc).Scan(&id, &note)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, n, nil
	}
	if err != nil {
		return 0, n, err
	}
	n, ok := readNoDateNote("date", note)
	if !ok {
		return 0, n, nil
	}
	return id, n, nil
}

// askDateAgain puts the question that the entry hid kept from being asked, or
// answered, and reports whether it did.
func (e *editor) askDateAgain(doc, hid int64) (bool, error) {
	id, n, err := e.dateNote(doc, hid)
	if err != nil || id == 0 {
		return false, err
	}
	if id != hid {
		var d docLog
		var dated bool
		var reason, missed string
		if err := e.tx.QueryRowContext(e.ctx, "SELECT status, step, doubt, doc_date IS NOT NULL, reason, missed_pages FROM documents WHERE id = ?", doc).
			Scan(&d.status, &d.step, &d.doubt, &dated, &reason, &missed); err != nil {
			return false, err
		}
		if d.pages, err = AsksPages(missed, reason); err != nil {
			return false, err
		}
		if dated || !d.asksAgain() {
			return false, nil
		}
	}
	if err := e.askDate(doc, id, n); err != nil {
		return false, err
	}
	return true, e.remark(doc, hid, false)
}

// askDate puts the question of the note n of the entry hid, ahead of any other
// that the document waits on.
func (e *editor) askDate(doc, hid int64, n noDateNote) error {
	var status string
	var was waited
	if err := e.tx.QueryRowContext(e.ctx, "SELECT status, step, reason, doubts, doubt FROM documents WHERE id = ?", doc).
		Scan(&status, &was.Step, &was.Reason, &was.Doubts, &was.Doubt); err != nil {
		return err
	}
	reason := n.Reason
	var doubts []classify.Doubt
	if n.Doubt != nil {
		reason = cmp.Or(reason, n.Doubt.Why)
		doubts = append(doubts, *n.Doubt)
	}
	// The doubts a document keeps once it waits on none are answered.
	if status == "needs_look" && was.Step != "collection" {
		n.Was = &was
		if was.Doubts != "" {
			var others []classify.Doubt
			if err := json.Unmarshal([]byte(was.Doubts), &others); err != nil {
				return err
			}
			doubts = append(doubts, others...)
		}
	}
	stored := ""
	if len(doubts) > 0 {
		stored = marshal(doubts).String
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = 'needs_look', step = 'date', reason = ?, doubts = ?, doubt = 0 WHERE id = ? AND held = 0",
		cmp.Or(reason, classify.DateMissing), stored, doc); err != nil {
		return err
	}
	_, err := e.tx.ExecContext(e.ctx, "UPDATE history SET new = ? WHERE id = ?", marshal(n).String, hid)
	return err
}

// unaskDate takes back what askDate did for the entry hid, and reports whether
// the document then still waits for what it did before.
func (e *editor) unaskDate(doc, hid int64) (bool, error) {
	var field string
	var note sql.NullString
	if err := e.tx.QueryRowContext(e.ctx, "SELECT field, new FROM history WHERE id = ?", hid).Scan(&field, &note); err != nil {
		return false, err
	}
	n, ok := readNoDateNote(field, note)
	if !ok || n.Was == nil {
		return false, nil
	}
	was := *n.Was
	// Given back once: a later question about the date is not this one.
	n.Was = nil
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET new = ? WHERE id = ?", marshal(n).String, hid); err != nil {
		return false, err
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET step = ?, reason = ?, doubts = ? WHERE id = ?", was.Step, was.Reason, was.Doubts, doc); err != nil {
		return false, err
	}
	// Set on its own: the change of reason above would clear it.
	_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET doubt = ? WHERE id = ?", was.Doubt, doc)
	return true, err
}

// settleDate ends the wait of d for its date. What it waited for before Undo put
// that question comes back, unless it was answered since.
func (e *editor) settleDate(d *docState) error {
	var held bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT held FROM documents WHERE id = ?", d.id).Scan(&held); err != nil {
		return err
	}
	if held {
		return invalid("this document is not waiting on a date")
	}
	var hid int64
	var raw string
	err := e.tx.QueryRowContext(e.ctx, `SELECT h.id, h.new ->> '$.was' FROM history h WHERE h.document_id = ? AND h.field = 'date'
		AND h.undone_at IS NOT NULL AND `+IsNoDateNote+` AND h.new ->> '$.was' IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM history r WHERE r.document_id = h.document_id AND r.field IN ('reread', 'reclassify') AND r.at >= h.undone_at)
		ORDER BY h.id DESC LIMIT 1`, d.id).Scan(&hid, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return e.corrected(d.id, e.p.ViaClaude)
	}
	if err != nil {
		return err
	}
	var was waited
	if err := json.Unmarshal([]byte(raw), &was); err != nil {
		return err
	}
	if open, err := e.stillOpen(d, was); err != nil {
		return err
	} else if !open {
		return e.corrected(d.id, e.p.ViaClaude)
	}
	_, err = e.unaskDate(d.id, hid)
	return err
}

// stillOpen reports whether what d waited for has still to be answered. As with
// any document in doubt, correcting one of the details settles it.
func (e *editor) stillOpen(d *docState, was waited) (bool, error) {
	var doubts []classify.Doubt
	if was.Doubts != "" {
		if err := json.Unmarshal([]byte(was.Doubts), &doubts); err != nil {
			return false, err
		}
	}
	if was.Step == "sender" {
		doubts = append(doubts, classify.Doubt{Field: "sender"})
	}
	set, err := e.attrs()
	if err != nil {
		return false, err
	}
	open := len(doubts) == 0
	for _, q := range doubts {
		a, ok := set.ByKey(q.Field)
		marked := d.bits&markOf(attributes.HistoryField(q.Field)) != 0
		if ok && added(a) {
			if marked, err = e.marked(d.id, q.Field); err != nil {
				return false, err
			}
		}
		if marked {
			return false, nil
		}
		open = open || !ok || a.On()
	}
	return open, nil
}
