package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/copies"
	"github.com/rossetv/archive/internal/jobs"
)

// copyNote is the new side of an answer's history entry: This says which of the
// pair's two papers it is on.
type copyNote struct {
	Pair   int64  `json:"pair"`
	Answer string `json:"answer"`
	This   string `json:"this"`
	// Filed says that this scan took over what was filed on the other.
	Filed bool `json:"filed,omitempty"`
}

func readCopyNote(v sql.NullString) (n copyNote) {
	_ = json.Unmarshal([]byte(v.String), &n)
	return n
}

// words tells of the answer in the history of the paper the entry is on.
func (n copyNote) words() string {
	switch {
	case n.Answer == "both":
		return "Kept both scans"
	case n.Answer != n.This:
		return "Moved to Trash: the other scan was kept"
	case n.This == "new":
		return "Kept this scan instead of the old one"
	}
	return "Kept this scan instead of the new one"
}

// copyUndo is what an answer changed, kept with its pair until it is undone.
type copyUndo struct {
	Entries []int64    `json:"entries"`
	Dropped int64      `json:"dropped,omitempty"`
	Pairs   []gonePair `json:"pairs,omitempty"` // other questions the drop ended
	Docs    []copyDoc  `json:"docs"`
}

type gonePair struct {
	ID    int64  `json:"id"`
	State string `json:"state"`
}

type copyDoc struct {
	Doc    int64       `json:"doc"`
	Before paperState  `json:"before"`
	After  paperState  `json:"after"`
	Fields []copyField `json:"fields,omitempty"`
	Extra  *copyExtras `json:"extra,omitempty"` // as they were before
}

// copyField is a field an answer wrote: its value before and after, as history
// records them, and whether a person had set it.
type copyField struct {
	Field  string          `json:"field"`
	Was    json.RawMessage `json:"was,omitempty"`
	Became json.RawMessage `json:"became,omitempty"`
	Mark   bool            `json:"mark,omitempty"`
}

func copyBusy(ctx context.Context, q querier, doc int64) (running, queued bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM jobs WHERE document_id = ?1 AND state = 'running' AND kind IN ('extract', 'ocr', 'classify')),
		EXISTS (SELECT 1 FROM jobs WHERE document_id = ?1 AND state = 'queued' AND kind IN ('extract', 'ocr', 'classify'))`, doc).
		Scan(&running, &queued)
	return running, queued, err
}

// copyMoved is why the answer of the entry hid can no longer be undone, nil
// while it can.
func copyMoved(ctx context.Context, q querier, hid int64, note sql.NullString) (error, error) {
	var old, neu int64
	var undo sql.NullString
	var oldTrashed, newTrashed bool
	err := q.QueryRowContext(ctx, `SELECT cp.old_id, cp.new_id, cp.undo, o.trashed_at IS NOT NULL, n.trashed_at IS NOT NULL
		FROM copy_pairs cp JOIN documents o ON o.id = cp.old_id JOIN documents n ON n.id = cp.new_id WHERE cp.id = ?`, readCopyNote(note).Pair).
		Scan(&old, &neu, &undo, &oldTrashed, &newTrashed)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !undo.Valid {
		return refusedMovedOn, nil
	}
	if err != nil {
		return nil, err
	}
	var u copyUndo
	if err := json.Unmarshal([]byte(undo.String), &u); err != nil {
		return nil, err
	}
	// An answer given since to the same question has an entry of its own.
	if !slices.Contains(u.Entries, hid) {
		return refusedReplaced, nil
	}
	if oldTrashed != (u.Dropped == old) || newTrashed != (u.Dropped == neu) {
		return refusedMovedOn, nil
	}
	var later bool
	// In words that do not tell of the later answer: its other scan may be hidden.
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE field = ? AND document_id IN (?, ?) AND undone_at IS NULL
		AND id > ? AND new ->> '$.pair' <> ?)`, fieldCopy, old, neu, slices.Max(u.Entries), readCopyNote(note).Pair).Scan(&later)
	if err != nil || !later {
		return nil, err
	}
	return refusedMovedOn, nil
}

// undoCopy reverses an answer from the entry hid on doc, on both papers.
func (e *editor) undoCopy(hid, doc int64) (int64, error) {
	seen, args := CopyEntryVisible(e.p, "h")
	live, liveArgs := authz.Visible(e.p, "d", authz.Live)
	trash, trashArgs := authz.Visible(e.p, "d", authz.InTrash)
	var note sql.NullString
	//nolint:gosec // the conditions are built by authz.Visible
	err := e.tx.QueryRowContext(e.ctx, "SELECT h.new FROM history h JOIN documents d ON d.id = h.document_id WHERE h.id = ? AND ("+
		live+" OR "+trash+") AND "+seen, append(append(append([]any{hid}, liveArgs...), trashArgs...), args...)...).Scan(&note)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	log, err := readLog(e.ctx, e.tx, doc)
	if err != nil {
		return 0, err
	}
	i := slices.IndexFunc(log.entries, func(h logged) bool { return h.id == hid })
	if i < 0 {
		return 0, refusedNever
	}
	if err := log.refuse(e.p, log.entries[i]); err != nil {
		return 0, err
	}
	pair := readCopyNote(note).Pair
	var stored string
	if err := e.tx.QueryRowContext(e.ctx, "SELECT undo FROM copy_pairs WHERE id = ?", pair).Scan(&stored); err != nil {
		return 0, err
	}
	var u copyUndo
	if err := json.Unmarshal([]byte(stored), &u); err != nil {
		return 0, err
	}
	// Not through the way out of Trash by hand, which would count as keeping both.
	if u.Dropped != 0 {
		if _, err := e.tx.ExecContext(e.ctx, `UPDATE documents SET trashed_at = NULL, trashed_by = NULL, trashed_via_claude = 0,
			agreed_at = NULL, agreed_by = NULL, updated_at = ? WHERE id = ?`, e.now, u.Dropped); err != nil {
			return 0, err
		}
		if err := jobs.Unpark(e.ctx, e.tx, u.Dropped); err != nil {
			return 0, err
		}
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE copy_pairs SET state = 'open', answer = NULL, answered_at = NULL, undo = NULL WHERE id = ?", pair); err != nil {
		return 0, err
	}
	for _, g := range u.Pairs {
		if err := e.reopenPair(g); err != nil {
			return 0, err
		}
	}
	for _, d := range u.Docs {
		if err := e.undoPaper(d, u.Dropped, slices.Max(u.Entries)); err != nil {
			return 0, err
		}
	}
	for _, id := range u.Entries {
		if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET undone_at = ? WHERE id = ?", e.now, id); err != nil {
			return 0, err
		}
	}
	return doc, nil
}

// reopenPair asks again a question that went with the dropped scan, unless one
// of its papers has left since.
func (e *editor) reopenPair(g gonePair) error {
	var a, b int64
	err := e.tx.QueryRowContext(e.ctx, "SELECT old_id, new_id FROM copy_pairs WHERE id = ? AND state = 'gone'", g.ID).Scan(&a, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ok, err := copies.Eligible(e.ctx, e.tx, a, b)
	if err != nil || !ok {
		return err
	}
	_, err = e.tx.ExecContext(e.ctx, "UPDATE copy_pairs SET state = ? WHERE id = ?", g.State, g.ID)
	return err
}

// undoPaper puts back what an answer changed on one paper. What was changed
// since stays. dropped is the scan the answer dropped, 0 for none, and entry the
// last history entry it wrote.
func (e *editor) undoPaper(rec copyDoc, dropped, entry int64) error {
	var trashed bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT trashed_at IS NOT NULL FROM documents WHERE id = ?", rec.Doc).Scan(&trashed); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	// A paper that has since gone to Trash is left as it is.
	if trashed {
		return nil
	}
	now, err := e.paperState(rec.Doc)
	if err != nil {
		return err
	}
	for _, f := range rec.Fields {
		if f.Field == "collection" {
			err = e.undoCollection(rec.Doc, dropped, entry, f)
		} else {
			err = e.undoField(rec.Doc, f)
		}
		if err != nil {
			return err
		}
	}
	if rec.Extra != nil {
		if err := e.setExtras(rec.Doc, *rec.Extra); err != nil {
			return err
		}
	}
	if err := e.undoState(rec, now, entry); err != nil {
		return err
	}
	return Reindex(e.ctx, e.tx, []int64{rec.Doc})
}

// undoState puts back the state a paper had before the answer.
//
// One that waited waits again, whatever a person settled on it since, or no
// answer could file it any more. It does not while a job reads or files it, nor
// once the AI has filed it after an answer that filed nothing on it.
//
// Any other gets back a state the answer changed, unless it was read again since
// or its own question was answered.
func (e *editor) undoState(rec copyDoc, now paperState, entry int64) error {
	running, queued, err := copyBusy(e.ctx, e.tx, rec.Doc)
	if err != nil || running {
		return err
	}
	var stays bool
	if !rec.Before.Held {
		if queued || rec.Before == rec.After {
			return nil
		}
		b := rec.Before
		if err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND id > ? AND undone_at IS NULL
			AND (field IN ('reread', 'reclassify', ?) OR field = 'confirmed' AND ?
			OR ? AND field NOT IN ('created', 'settled', 'confirmed', 'copy', 'collection', 'tags', 'person', 'note', 'trash', 'restored')))`,
			rec.Doc, entry, b.Step, b.Step == rec.After.Step && b.Doubt == rec.After.Doubt, b.Doubt).Scan(&stays); err != nil || stays {
			return err
		}
		return e.setPaperState(rec.Doc, b)
	}
	if now.Held {
		return nil
	}
	if len(rec.Fields) == 0 {
		if err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND id > ?
			AND user_id IS NULL AND via_claude = 0 AND field NOT IN ('created', 'reread', 'reclassify', 'settled', 'copy'))`,
			rec.Doc, entry).Scan(&stays); err != nil || stays {
			return err
		}
	}
	// Ended, not deleted: filing it later carries on what the job holds.
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE jobs SET state = 'done', updated_at = ? WHERE document_id = ? AND state = 'queued' AND kind = 'classify'",
		e.now, rec.Doc); err != nil {
		return err
	}
	to := rec.Before
	if _, queued, err = copyBusy(e.ctx, e.tx, rec.Doc); err != nil {
		return err
	}
	if queued { // it is still to be read again, which keeps it waiting
		to = now
		to.Held = true
	}
	return e.setPaperState(rec.Doc, to)
}

// undoCollection moves the paper back to where it was. It stays where the answer
// put it if it holds, or its history tells, what was edited since out of the
// dropped scan's details, and someone would then read that who does not see the
// dropped scan.
func (e *editor) undoCollection(doc, dropped, entry int64, f copyField) error {
	was, err := e.value(doc, "collection")
	if err != nil {
		return err
	}
	mark, err := e.marked(doc, "collection")
	if err != nil {
		return err
	}
	if err := e.undoField(doc, f); err != nil {
		return err
	}
	var edited bool
	if err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND id > ?
		AND field NOT IN ('copy', 'settled', 'collection'))`, doc, entry).Scan(&edited); err != nil || !edited {
		return err
	}
	if all, err := copies.SeenWith(e.ctx, e.tx, doc, dropped); err != nil || all {
		return err
	}
	var to nameRef
	if err := json.Unmarshal([]byte(was.String), &to); err != nil {
		return err
	}
	if err := e.putCollection(doc, to); err != nil {
		return err
	}
	d, err := e.load(doc, authz.Live)
	if err != nil {
		return err
	}
	if err := e.mark(d, "collection", mark); err != nil {
		return err
	}
	return e.finish(d)
}

func (e *editor) undoField(doc int64, f copyField) error {
	a, ok, err := e.attr(f.Field)
	if err != nil {
		return err
	}
	// The five ready-made fields are no attributes of their own to lose.
	if !ok && !slices.Contains([]string{"title", "date", "collection"}, f.Field) {
		return nil
	}
	cur, err := e.value(doc, f.Field)
	if err != nil {
		return err
	}
	if !sameValue(cur, f.Became) {
		return nil
	}
	d, err := e.load(doc, authz.Live)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if f.Field == "collection" {
		var to nameRef
		if err := json.Unmarshal(f.Was, &to); err != nil {
			return invalid("bad history entry")
		}
		// Written as it was: the paper may have been shared by rules that have not run yet.
		var there bool
		if err := e.tx.QueryRowContext(e.ctx, "SELECT EXISTS (SELECT 1 FROM collections WHERE id = ?)", to.ID).Scan(&there); err != nil || !there {
			return err
		}
		if err := e.putCollection(doc, to); err != nil {
			return err
		}
	} else if err := e.restore(d, f.Field, sql.NullString{String: string(f.Was), Valid: f.Was != nil}); err != nil {
		return err
	}
	if err := e.mark(d, f.Field, f.Mark); err != nil {
		return err
	}
	// restore marks an added attribute as a person's; this takes that back.
	if ok && added(a) && !f.Mark {
		if err := e.hand(doc, a.ID, false); err != nil {
			return err
		}
	}
	return e.finish(d)
}

// sameValue reports whether a field still holds what an answer wrote. A renamed
// or merged value counts as the same one.
func sameValue(cur sql.NullString, became json.RawMessage) bool {
	if !cur.Valid || became == nil {
		return !cur.Valid && became == nil
	}
	return valueKey([]byte(cur.String)) == valueKey(became)
}

// valueKey is a history value with each value of a list reduced to its id.
func valueKey(v []byte) string {
	var list []nameRef
	if json.Unmarshal(v, &list) == nil {
		ids := make([]int64, len(list))
		for i, r := range list {
			ids[i] = current(r)
		}
		slices.Sort(ids)
		return marshal(ids).String
	}
	var one struct {
		nameRef
		Amount   *int64 `json:"amount"`
		Currency string `json:"currency"`
	}
	if json.Unmarshal(v, &one) == nil && one.ID != 0 {
		return marshal(current(one.nameRef)).String
	}
	return string(v)
}

func current(r nameRef) int64 {
	for r.Now != nil {
		r = *r.Now
	}
	return r.ID
}

// rewriteCopies applies a rename of a value to what the undos of answers hold.
func rewriteCopies(ctx context.Context, tx *sql.Tx, field string, change func(*notedRef)) error {
	rows, err := tx.QueryContext(ctx, "SELECT id, undo FROM copy_pairs WHERE undo IS NOT NULL")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	changed := map[int64]string{}
	for rows.Next() {
		var id int64
		var stored string
		if err := rows.Scan(&id, &stored); err != nil {
			return err
		}
		var u copyUndo
		if json.Unmarshal([]byte(stored), &u) != nil {
			continue
		}
		touched := false
		for _, d := range u.Docs {
			for i := range d.Fields {
				if d.Fields[i].Field != field {
					continue
				}
				for _, side := range []*json.RawMessage{&d.Fields[i].Was, &d.Fields[i].Became} {
					if out, ok := changeRefs(string(*side), change); ok {
						*side, touched = json.RawMessage(out), true
					}
				}
			}
		}
		if touched {
			changed[id] = marshal(u).String
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for id, u := range changed {
		if _, err := tx.ExecContext(ctx, "UPDATE copy_pairs SET undo = ? WHERE id = ?", u, id); err != nil {
			return err
		}
	}
	return nil
}
