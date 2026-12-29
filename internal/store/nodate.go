package store

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/rossetv/archive/internal/classify"
)

const reasonNoDate = "The date is missing"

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
	if why = strings.TrimRight(why, ". "); why != "" && why != reasonNoDate {
		out += ". " + why
	}
	if len(seen) > 0 {
		out += ". Seen on the paper: " + joined(longDates(seen))
	}
	return out
}

// asksAgain reports whether undoing a noDateNote can put its question: the
// document waits for nothing, or for an answer about what was read.
func (d docLog) asksAgain() bool {
	return canReopen(d.status, d.step) || d.status == "needs_look" && (d.doubt || d.step == "sender")
}

// askDate puts the question of the note of the entry hid, ahead of any other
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
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = 'needs_look', step = 'date', reason = ?, doubts = ?, doubt = 0 WHERE id = ?",
		cmp.Or(reason, reasonNoDate), stored, doc); err != nil {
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
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET step = ?, reason = ?, doubts = ? WHERE id = ?", n.Was.Step, n.Was.Reason, n.Was.Doubts, doc); err != nil {
		return false, err
	}
	// Set on its own: the change of reason above would clear it.
	_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET doubt = ? WHERE id = ?", n.Was.Doubt, doc)
	return true, err
}
