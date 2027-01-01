package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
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
	// Left says that the dropped scan holds something a person set that the kept one
	// does not.
	Left bool `json:"left,omitempty"`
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
	Entries []int64   `json:"entries"`
	Dropped int64     `json:"dropped,omitempty"`
	Docs    []copyDoc `json:"docs"`
}

type copyDoc struct {
	Doc    int64       `json:"doc"`
	Before paperState  `json:"before"`
	After  paperState  `json:"after"`
	Fields []copyField `json:"fields,omitempty"`
	Extra  *copyExtras `json:"extra,omitempty"` // as they were before, where the answer filed the paper
}

// copyField is a field an answer wrote: its value before and after, as history
// records them, and whether a person had set it.
type copyField struct {
	Field  string          `json:"field"`
	Was    json.RawMessage `json:"was,omitempty"`
	Became json.RawMessage `json:"became,omitempty"`
	Mark   bool            `json:"mark,omitempty"`
	// Guess is whether Archive had guessed the detail, nil where the answer left
	// that alone. GuessOnly says it changed neither the value nor the mark.
	Guess     *bool `json:"guess,omitempty"`
	GuessOnly bool  `json:"guess_only,omitempty"`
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
			trash_from = NULL, updated_at = ? WHERE id = ?`, e.now, u.Dropped); err != nil {
			return 0, err
		}
		if _, err := e.tx.ExecContext(e.ctx, "DELETE FROM dropped_scans WHERE dropped_id = ?", u.Dropped); err != nil {
			return 0, err
		}
		if err := jobs.Unpark(e.ctx, e.tx, u.Dropped); err != nil {
			return 0, err
		}
		if err := copies.Reopen(e.ctx, e.tx, u.Dropped); err != nil {
			return 0, err
		}
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE copy_pairs SET state = 'open', answer = NULL, answered_at = NULL, undo = NULL WHERE id = ?", pair); err != nil {
		return 0, err
	}
	for _, d := range u.Docs {
		if err := e.undoPaper(d, slices.Max(u.Entries)); err != nil {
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

// undoPaper puts back what an answer changed on one paper. What was changed
// since stays. entry is the last history entry the answer wrote.
func (e *editor) undoPaper(rec copyDoc, entry int64) error {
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
	for _, f := range rec.Fields {
		var err error
		if f.Field == "collection" {
			err = e.undoCollection(rec.Doc, entry, f)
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
	restate := e.undoState
	if rec.Before.Held {
		restate = e.holdAgain
	}
	if err := restate(rec, entry); err != nil {
		return err
	}
	if err := e.askForCollection(rec.Doc); err != nil {
		return err
	}
	return Reindex(e.ctx, e.tx, []int64{rec.Doc})
}

// holdAgain makes a paper that waited wait again. It does not while a job reads
// or files it, nor once it was filed since, unless this answer had filed it: what
// the answer gave it is gone, and the AI wrote only what it saw otherwise, so left
// as filed it would lack the rest.
func (e *editor) holdAgain(rec copyDoc, entry int64) error {
	now, err := e.paperState(rec.Doc)
	if err != nil || now.Held {
		return err
	}
	var running, reading bool
	if err := e.tx.QueryRowContext(e.ctx, `SELECT
		EXISTS (SELECT 1 FROM jobs WHERE document_id = ?1 AND state = 'running' AND kind IN ('extract', 'ocr', 'classify')),
		EXISTS (SELECT 1 FROM jobs WHERE document_id = ?1 AND state = 'queued' AND kind IN ('extract', 'ocr'))`, rec.Doc).
		Scan(&running, &reading); err != nil || running {
		return err
	}
	if rec.Extra == nil {
		if filed, err := copies.FiledSince(e.ctx, e.tx, rec.Doc, entry); err != nil || filed {
			return err
		}
	}
	// Ended, not deleted: filing it later carries on what the job holds.
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE jobs SET state = 'done', updated_at = ? WHERE document_id = ? AND state = 'queued' AND kind = 'classify'",
		e.now, rec.Doc); err != nil {
		return err
	}
	to := rec.Before
	if reading { // still to be read again, which keeps it waiting
		to = now
		to.Held = true
	}
	return e.setPaperState(rec.Doc, to)
}

// undoState gives a paper that did not wait the state back that the answer took
// from it, unless it is being read again or was since. What it asked then stays
// answered if a person has since accepted just that, or what it was about was set.
func (e *editor) undoState(rec copyDoc, entry int64) error {
	to := rec.Before
	if to == rec.After {
		return nil
	}
	doubts, err := to.doubts()
	if err != nil {
		return err
	}
	pages, err := e.asksPages(rec.Doc, to.Reason)
	if err != nil {
		return err
	}
	about := []string{to.Step}
	if to.Doubt && !pages { // no detail answers for unread pages
		for _, d := range doubts {
			about = append(about, attributes.HistoryField(d.Field))
		}
	}
	// One reason can stand for several doubts.
	same := !to.Doubt || to.Doubts == rec.After.Doubts
	var reread, answered bool
	if err := e.tx.QueryRowContext(e.ctx, `SELECT
		EXISTS (SELECT 1 FROM documents WHERE id = ?1 AND status = 'processing')
			OR EXISTS (SELECT 1 FROM history WHERE document_id = ?1 AND id > ?2 AND field IN ('reread', 'reclassify')),
		EXISTS (SELECT 1 FROM history WHERE document_id = ?1 AND id > ?2 AND undone_at IS NULL
			AND (field IN (SELECT value FROM json_each(?3)) OR field = 'confirmed' AND ?4 AND old ->> '$.reason' = ?5))`,
		rec.Doc, entry, marshal(about).String, same, to.Reason).Scan(&reread, &answered); err != nil || reread {
		return err
	}
	// What still waits for the rules is asked for its collection after this.
	if (answered || to.Step == "collection") && to.Status == "needs_look" {
		to = paperState{Status: "ready", Doubts: to.Doubts}
	}
	return e.setPaperState(rec.Doc, to)
}

// undoCollection moves the paper back to where it was. If a detail was edited
// since in another collection, or what the dropped scan asked was accepted, the
// paper stays there, where the rules leave it too: it or its history can tell what
// the dropped scan held.
func (e *editor) undoCollection(doc, entry int64, f copyField) error {
	var was, became nameRef
	if err := errors.Join(json.Unmarshal(f.Was, &was), json.Unmarshal(f.Became, &became)); err != nil {
		return err
	}
	if was.ID == became.ID && was.Waiting == became.Waiting {
		return e.undoField(doc, f)
	}
	fields, err := e.copyFields()
	if err != nil {
		return err
	}
	fields = slices.DeleteFunc(fields, func(f string) bool { return f == "collection" })
	unread, err := e.unread(doc)
	if err != nil {
		return err
	}
	// An edit taken back counts: its entry is still there to read. A detail that
	// Archive filled in where there was none does not: it was read off this scan.
	var tells bool
	if err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history h WHERE h.document_id = ? AND h.id > ?
		AND (h.field IN (SELECT value FROM json_each(?)) AND NOT (`+copies.ByAI+` AND COALESCE(h.old, '[]') IN ('[]', '""'))
			OR h.field = 'confirmed' AND h.old ->> '$.reason' <> ?))`,
		doc, entry, marshal(fields).String, unread).Scan(&tells); err != nil {
		return err
	}
	if !tells {
		return e.undoField(doc, f)
	}
	cur, err := e.value(doc, "collection")
	if err != nil || !sameValue(cur, f.Became) {
		return err
	}
	if was.ID != became.ID {
		e.stayed = doc
	}
	if became.Waiting {
		return nil
	}
	d, err := e.load(doc, authz.Live)
	if err != nil {
		return err
	}
	if err := e.mark(d, "collection", true); err != nil {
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
	// A value changed since keeps what is recorded of it now.
	same := sameValue(cur, f.Became)
	putGuess := func() error {
		if !same || f.Guess == nil {
			return nil
		}
		return SetGuessRow(e.ctx, e.tx, doc, attributes.KeyOfHistoryField(f.Field), *f.Guess)
	}
	// Saving the value again would take off a mark a person has made since.
	if f.GuessOnly {
		return putGuess()
	}
	if !same {
		// A list changed since still loses what the answer added, and nothing else does.
		if _, list, err := e.listField(f.Field); err != nil || !list {
			return err
		}
		if f, err = e.listBefore(doc, f, cur); err != nil {
			return err
		}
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
	if err := e.finish(d); err != nil {
		return err
	}
	return putGuess()
}

// listBefore is f for a list that was changed since the answer: what to put back is
// the list as it is now, cur, without what the answer added and with what it took off.
func (e *editor) listBefore(doc int64, f copyField, cur sql.NullString) (copyField, error) {
	var now, was, became []nameRef
	for _, side := range []struct {
		from json.RawMessage
		into *[]nameRef
	}{{raw(cur), &now}, {f.Was, &was}, {f.Became, &became}} {
		if side.from == nil { // an added attribute records an empty list as nothing
			continue
		}
		if err := json.Unmarshal(side.from, side.into); err != nil {
			return f, invalid("bad history entry")
		}
	}
	has := func(list []nameRef, t nameRef) bool {
		return slices.ContainsFunc(list, func(x nameRef) bool {
			a, b := current(x), current(t)
			return a.ID == b.ID && a.Name == b.Name
		})
	}
	now = slices.DeleteFunc(now, func(t nameRef) bool { return has(became, t) && !has(was, t) })
	for _, t := range was {
		if !has(became, t) && !has(now, t) {
			now = append(now, current(t))
		}
	}
	// Back to what it was, the list was chosen by whoever chose it then.
	if len(now) != len(was) || slices.ContainsFunc(was, func(t nameRef) bool { return !has(now, t) }) {
		marked, err := e.marked(doc, f.Field)
		if err != nil {
			return f, err
		}
		f.Mark = marked
	}
	f.Was = json.RawMessage(marshal(now).String)
	return f, nil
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
			ids[i] = current(r).ID
		}
		slices.Sort(ids)
		return marshal(ids).String
	}
	var one nameRef
	if json.Unmarshal(v, &one) == nil && one.ID != 0 {
		return marshal(current(one).ID).String
	}
	return string(v)
}

// current is the value that renames and merges since have made of r.
func current(r nameRef) nameRef {
	for r.Now != nil {
		r = *r.Now
	}
	return r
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
