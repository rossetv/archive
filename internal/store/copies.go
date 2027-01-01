package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/copies"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/stamps"
)

// fieldCopy is the history of an answer to which of two scans to keep.
const fieldCopy = "copy"

// reasonCopyClaude tells Claude, which cannot answer, not to wait for the paper.
const reasonCopyClaude = "It waits for a person to answer a question about it in Archive"

var (
	refusedCopyGone     = &refusal{"the question has gone", "This question has gone."}
	refusedCopyAnswered = &refusal{"the question is answered", "This question has been answered already."}
	refusedCopyReading  = &refusal{"still being read", "Archive is still reading one of them. Try again when it has finished."}
)

// What "keep the new scan" does with what is kept about a paper: every column of
// documents and every table with a key to it is in one of these.
var (
	copyTaken = []string{
		"documents.title", "documents.doc_date", "documents.sender_id", "documents.type_id", "documents.note",
		"documents.collection_id", "documents.awaiting_rules", "documents.set_by_person",
		"documents.status", "documents.step", "documents.reason", "documents.doubts", "documents.doubt",
		"documents.ai_blocked", "documents.held",
		"document_tags", "document_people", "document_values", "document_details", "document_by_hand", "document_guessed",
		"attribute_fills", "held_questions",
	}
	// These tell of the paper's own file, arrival or work, or stay with it.
	copyStays = []string{
		"documents.id", "documents.owner_id", "documents.filename", "documents.mime", "documents.sha256",
		"documents.stamp_sha", "documents.size", "documents.pages", "documents.source", "documents.source_detail",
		"documents.received_at_address", "documents.ingest_key", "documents.verified_from", "documents.mail_proven",
		"documents.created_at", "documents.updated_at", "documents.trashed_at", "documents.trashed_by", "documents.trashed_via_claude",
		"documents.trash_from", "documents.missed_pages", "documents.text_cut",
		"documents.unread_retried", "documents.ai_pictures", "documents.ai_pictures_since", "documents.engine_ms",
		"pages", "embeddings", "history", "jobs", "reread", "reread_pages", "date_answers", "fts", "fts_extra",
		"copy_prints", "copy_pairs", "passages", "unlocked_papers",
	}
	// These are queues of work to do on a paper, or name it in passing.
	copyNotApplicable = []string{"fts_stale", "reprocess_documents", "date_order_due", "copy_check_due", "attribute_moves",
		"rule_offers.papers"}
)

// The lists are read by the test that holds them to the schema.
var _ = [...][]string{copyTaken, copyStays, copyNotApplicable}

// copyState is how a paper stands, for one reader, with the question of which of
// two scans to keep.
type copyState struct {
	held  bool // it waits unfiled
	asked bool // the reader is to see it as needing a look for the question
	sees  bool // an open question hangs on it and the reader sees the other scan
}

// copyStates gives the state of those of the papers that wait or have a question
// for p. The papers themselves are ones p sees.
func copyStates(ctx context.Context, q db.Queryer, p authz.Principal, ids []int64) (map[int64]copyState, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	may, mayArgs := query.MayAnswer(p, "cp")
	other, otherArgs := authz.Visible(p, "co", authz.Live)
	const open = "SELECT 1 FROM copy_pairs cp WHERE cp.asks_id = d.id AND cp.state IN ('finding', 'open') AND cp.state = 'open' AND "
	args := append(append(append([]any{}, mayArgs...), otherArgs...), string(list))
	//nolint:gosec // may and other are built by query.MayAnswer and authz.Visible
	rows, err := q.QueryContext(ctx, "SELECT d.id, "+query.Held("d")+", EXISTS ("+open+may+"), EXISTS ("+open+
		"EXISTS (SELECT 1 FROM documents co WHERE co.id = IIF(cp.old_id = d.id, cp.new_id, cp.old_id) AND "+other+")) "+
		"FROM documents d WHERE d.id IN (SELECT value FROM json_each(?))", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]copyState{}
	for rows.Next() {
		var id int64
		var c copyState
		if err := rows.Scan(&id, &c.held, &c.asked, &c.sees); err != nil {
			return nil, err
		}
		// Claude answers none, but is told of a paper it sees both scans of.
		if p.ViaClaude {
			c.asked = c.held && c.sees
		}
		if c.held || c.asked {
			out[id] = c
		}
	}
	return out, rows.Err()
}

// showCopies rewrites the rows of papers that wait, or have a question, to what
// p is to see of them.
func (s *Store) showCopies(ctx context.Context, p authz.Principal, rows []docRow) error {
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	states, err := copyStates(ctx, s.db.R, p, ids)
	if err != nil {
		return err
	}
	for i := range rows {
		r := &rows[i]
		c, ok := states[r.ID]
		switch {
		case !ok:
		case c.asked:
			r.under = r.Cause
			r.Status, r.Cause, r.CanRetry, r.Retried, r.Queued, r.Step = statusNeeds, "copy", false, false, false, nil
			if p.ViaClaude {
				r.Reason = reasonCopyClaude
			}
		default:
			// Exactly a paper that is read and waits its turn to be filed: nothing here may
			// tell of a question.
			step := slices.Index(stepNames, "text")
			r.Status, r.Queued, r.Step = "processing", true, &step
			r.Reason, r.Fix, r.Cause, r.CanRetry, r.Retried = "", "", "", false, false
			r.Waits = c.sees
		}
	}
	return nil
}

// heldFrom reports whether the paper waits, and whether p sees the other scan of
// a question about it.
func heldFrom(ctx context.Context, q db.Queryer, p authz.Principal, doc int64) (held, sees bool, err error) {
	states, err := copyStates(ctx, q, p, []int64{doc})
	return states[doc].held, states[doc].sees, err
}

// CopyEntryVisible is the condition for a history entry (table alias h) that p
// may be shown: any but an answer about a scan p may not see. Where the other
// scan is gone for good, the answer stays for who gave it, or sees every
// collection and the Trash.
func CopyEntryVisible(p authz.Principal, h string) (string, []any) {
	other, args := authz.Visible(p, "co", authz.Live)
	if canSeeTrash(p) {
		trash, trashArgs := authz.Visible(p, "co", authz.InTrash)
		other, args = other+" OR "+trash, append(args, trashArgs...)
	}
	pair := h + ".new ->> '$.pair'"
	gone := "1"
	if !p.AllCollections || !canSeeTrash(p) {
		gone = h + ".user_id = ?"
		args = append(args, p.UserID)
	}
	return "(" + h + ".field <> '" + fieldCopy + "' OR EXISTS (SELECT 1 FROM copy_pairs cp JOIN documents co ON co.id = IIF(cp.old_id = " +
		h + ".document_id, cp.new_id, cp.old_id) WHERE cp.id = " + pair + " AND (" + other + ")) OR " +
		"NOT EXISTS (SELECT 1 FROM copy_pairs cp WHERE cp.id = " + pair + ") AND " + gone + ")", args
}

// keptScan is the scan an answer kept in place of doc, 0 where none was, or p
// may not see it. A paper put back by hand since counts as kept too.
func (s *Store) keptScan(ctx context.Context, p authz.Principal, doc int64) (int64, error) {
	live, args := authz.Visible(p, "d", authz.Live)
	var id int64
	//nolint:gosec // the condition is built by authz.Visible
	err := s.db.R.QueryRowContext(ctx, `SELECT d.id FROM copy_pairs cp JOIN documents d ON d.id = IIF(cp.answer = 'new', cp.new_id, cp.old_id)
		WHERE (cp.answer = 'new' AND cp.old_id = ? OR cp.answer = 'old' AND cp.new_id = ?) AND `+live, append([]any{doc, doc}, args...)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// secondCopy is the oldest open question about the paper, on either side of it,
// that p may answer.
func (s *Store) secondCopy(ctx context.Context, p authz.Principal, doc int64) (*api.SecondCopy, error) {
	may, args := query.MayAnswer(p, "cp")
	var old, neu int64
	var out api.SecondCopy
	//nolint:gosec // may is built by query.MayAnswer
	err := s.db.R.QueryRowContext(ctx, `SELECT cp.old_id, cp.new_id, cp.asks_id, COALESCE(cp.look ->> '$.judged', 0)
		FROM copy_pairs cp WHERE (cp.old_id = ? OR cp.new_id = ?) AND cp.state = 'open' AND `+may+`
		AND NOT EXISTS (SELECT 1 FROM documents t WHERE t.id IN (cp.old_id, cp.new_id) AND t.trashed_at IS NOT NULL)
		ORDER BY cp.created_at, cp.id LIMIT 1`, append([]any{doc, doc}, args...)...).Scan(&old, &neu, &out.Asks, &out.Judged)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	oldFiled, err := paperFiled(ctx, s.db.R, old)
	if err != nil {
		return nil, err
	}
	newFiled, err := paperFiled(ctx, s.db.R, neu)
	out.Twice = oldFiled && newFiled
	return &out, err
}

// paperFiled is copies.Filed of a paper that does not wait.
func paperFiled(ctx context.Context, q db.Queryer, doc int64) (bool, error) {
	var held bool
	if err := q.QueryRowContext(ctx, "SELECT held FROM documents WHERE id = ?", doc).Scan(&held); err != nil || held {
		return false, err
	}
	return copies.Filed(ctx, q, doc)
}

// copyQuestion is the question a review of the paper asks before its others, nil
// when p is to be asked none.
func (s *Store) copyQuestion(ctx context.Context, p authz.Principal, doc int64) (*api.CopyQuestion, error) {
	pair, err := copies.Asked(ctx, s.db.R, p, doc)
	if err != nil || pair == nil {
		return nil, err
	}
	out := &api.CopyQuestion{ID: pair.ID}
	if pair.Look != nil {
		out.Look = *pair.Look
	}
	var titles [2]string
	for i, side := range []struct {
		id   int64
		into *api.CopyScan
	}{{pair.Old, &out.Old}, {pair.New, &out.New}} {
		var mime string
		var created int64
		if err := s.db.R.QueryRowContext(ctx, "SELECT title, pages, mime, created_at FROM documents WHERE id = ?", side.id).
			Scan(&titles[i], &side.into.Pages, &mime, &created); err != nil {
			return nil, err
		}
		side.into.ID, side.into.AddedAt, side.into.Photo = side.id, stamp(created), strings.HasPrefix(mime, "image/")
		if side.into.Filed, err = paperFiled(ctx, s.db.R, side.id); err != nil {
			return nil, err
		}
	}
	out.Twice = out.Old.Filed && out.New.Filed
	switch {
	case out.Old.Filed:
		out.Title = titles[0]
	case out.New.Filed || pair.Asks == pair.New:
		out.Title = titles[1]
	default:
		out.Title = titles[0]
	}
	return out, nil
}

// copyPair is the row of a question.
type copyPair struct {
	id, old, neu, asks int64
	state              string
}

// AnswerCopy answers which of two scans to keep: "new", "old" or "both". A scan
// that is not kept goes to Trash, and the whole answer can be undone.
func (s *Store) AnswerCopy(ctx context.Context, p authz.Principal, pair int64, answer string) (api.CopyAnswerResponse, error) {
	var out api.CopyAnswerResponse
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		out = api.CopyAnswerResponse{}
		may, err := copies.MayAnswer(ctx, tx, p, pair)
		if err != nil {
			return err
		}
		if !may {
			return ErrNotFound
		}
		if answer != "new" && answer != "old" && answer != "both" {
			return invalid(`answer with "new", "old" or "both"`)
		}
		c := copyPair{id: pair}
		var reading, trashed bool
		if err := tx.QueryRowContext(ctx, `SELECT cp.old_id, cp.new_id, cp.asks_id, cp.state,
			o.trashed_at IS NOT NULL OR n.trashed_at IS NOT NULL,
			o.status = 'processing' OR n.status = 'processing'
			FROM copy_pairs cp JOIN documents o ON o.id = cp.old_id JOIN documents n ON n.id = cp.new_id WHERE cp.id = ?`, pair).
			Scan(&c.old, &c.neu, &c.asks, &c.state, &trashed, &reading); err != nil {
			return err
		}
		switch {
		case c.state == "answered":
			return refusedCopyAnswered
		case c.state != "open" || trashed:
			return refusedCopyGone
		}
		if ok, err := copies.EligiblePair(ctx, tx, pair); err != nil {
			return err
		} else if !ok {
			return refusedCopyGone
		}
		if answer == "new" && reading {
			return refusedCopyReading
		}
		out, err = s.newEditor(ctx, tx, p, "").answerCopy(c, answer)
		return err
	})
	if err != nil {
		return api.CopyAnswerResponse{}, err
	}
	s.wake()
	return out, nil
}

func (e *editor) answerCopy(c copyPair, answer string) (api.CopyAnswerResponse, error) {
	var none api.CopyAnswerResponse
	kept, dropped := c.asks, int64(0)
	switch answer {
	case "new":
		kept, dropped = c.neu, c.old
	case "old":
		kept, dropped = c.old, c.neu
	}
	undo := copyUndo{Dropped: dropped}
	now := time.Unix(e.now, 0)

	// Every paper the answer can move: the two, and those that wait for the dropped one.
	touched := map[int64]bool{c.old: true, c.neu: true}
	if dropped != 0 {
		rows, err := e.tx.QueryContext(e.ctx, `SELECT asks_id FROM copy_pairs
			WHERE state IN ('finding', 'open') AND id <> ? AND (old_id = ? OR new_id = ?)`, c.id, dropped, dropped)
		if err != nil {
			return none, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var asks int64
			if err := rows.Scan(&asks); err != nil {
				return none, err
			}
			touched[asks] = true
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return none, err
		}
	}
	docs := map[int64]*copyDoc{}
	for _, id := range slices.Sorted(maps.Keys(touched)) {
		before, err := e.paperState(id)
		if err != nil {
			return none, err
		}
		docs[id] = &copyDoc{Doc: id, Before: before}
	}

	var err error
	filed := false // the kept scan took over what was filed on the other
	left := false  // something a person set on the dropped one is not on the kept one
	switch answer {
	case "new":
		filed, err = e.takeOver(c.old, c.neu, docs[c.neu])
	case "old":
		err = e.carryOver(c.neu, c.old, docs[c.old])
	}
	if err != nil {
		return none, err
	}
	if dropped != 0 {
		fields, err := e.copyFields()
		if err != nil {
			return none, err
		}
		if left, err = e.typed(dropped, kept, fields...); err != nil {
			return none, err
		}
	}

	if _, err := e.tx.ExecContext(e.ctx, "UPDATE copy_pairs SET state = 'answered', answer = ?, answered_at = ?, untried = 0 WHERE id = ?", answer, e.now, c.id); err != nil {
		return none, err
	}
	if dropped != 0 {
		if err := e.toTrash(dropped); err != nil {
			return none, err
		}
		if err := e.rememberDropped(dropped, kept); err != nil {
			return none, err
		}
		if err := copies.Left(e.ctx, e.tx, dropped, now); err != nil {
			return none, err
		}
	}
	if err := copies.Release(e.ctx, e.tx, kept, now); err != nil {
		return none, err
	}

	for _, id := range slices.Sorted(maps.Keys(docs)) {
		d := docs[id]
		after, err := e.paperState(id)
		if err != nil {
			return none, err
		}
		d.After = after
		undo.Docs = append(undo.Docs, *d)
	}

	entry := int64(0)
	for _, id := range []int64{c.old, c.neu} {
		side := "old"
		if id == c.neu {
			side = "new"
		}
		if err := e.logMarked(id, fieldCopy, nil, marshal(copyNote{Pair: c.id, Answer: answer, This: side, Filed: filed && id == kept, Left: left}).String, sql.NullBool{}); err != nil {
			return none, err
		}
		logged := e.wrote[len(e.wrote)-1]
		undo.Entries = append(undo.Entries, logged)
		if id == kept {
			entry = logged
		}
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE copy_pairs SET undo = ? WHERE id = ?", marshal(undo).String, c.id); err != nil {
		return none, err
	}
	out := api.CopyAnswerResponse{Entry: entry, Kept: kept, Dropped: dropped, Left: left}
	if dropped != 0 {
		out.GoesAt = stamp(now.Add(limits.TrashRetention).Unix())
	}
	return out, nil
}

// rememberDropped keeps the files of the scan that goes, so that adding one of
// them again leads to the kept one.
func (e *editor) rememberDropped(dropped, kept int64) error {
	_, err := e.tx.ExecContext(e.ctx, `INSERT OR REPLACE INTO dropped_scans (dropped_id, kept_id, sha256, stamp_sha)
		SELECT id, ?1, sha256, NULLIF(stamp_sha, ?2) FROM documents WHERE id = ?3
		UNION ALL SELECT document_id, ?1, locked_sha, NULL FROM unlocked_papers WHERE document_id = ?3`, kept, stamps.None, dropped)
	return err
}

// copyFields are the history fields of everything a person or the AI files on a paper.
func (e *editor) copyFields() ([]string, error) {
	set, err := e.attrs()
	if err != nil {
		return nil, err
	}
	out := []string{"title", "date", "sender", "type", "person", "tags", "note"}
	for _, a := range set {
		if added(a) {
			out = append(out, attributes.HistoryField(a.Key))
		}
	}
	// Last: once an undo has moved the paper, whoever undoes it may not see it.
	return append(out, "collection"), nil
}

// value is what the paper holds in a field, as history records it.
func (e *editor) value(doc int64, field string) (sql.NullString, error) {
	v, err := e.held(doc, field)
	s, ok := v.(string)
	return sql.NullString{String: s, Valid: ok}, err
}

func filled(v sql.NullString) bool {
	return v.Valid && v.String != `""` && v.String != `[]` && v.String != "null"
}

// takeOver files on the new scan what is filed on the old one, and reports
// whether that one was filed. A field a person set on the new one stays, tags are
// joined and both notes are kept.
//
// The new one goes to the old one's collection only if the old one was filed, or
// a person chose it and the new one is not filed itself. Else it stays where it
// is, and takes what a person set on the old one only if nobody would read that
// who could not.
func (e *editor) takeOver(old, neu int64, rec *copyDoc) (filed bool, err error) {
	filed, err = paperFiled(e.ctx, e.tx, old)
	if err != nil {
		return false, err
	}
	moves := filed
	if chosen, err := e.marked(old, "collection"); err != nil {
		return false, err
	} else if chosen && !filed {
		settled, err := paperFiled(e.ctx, e.tx, neu)
		if err != nil {
			return false, err
		}
		moves = !settled
	}
	fields, err := e.copyFields()
	if err != nil {
		return false, err
	}
	if !moves {
		if all, err := copies.SeenWith(e.ctx, e.tx, neu, old); err != nil {
			return false, err
		} else if !all {
			return false, nil
		}
		fields = slices.DeleteFunc(fields, func(f string) bool { return f == "collection" })
	}
	return filed, e.takeFields(old, neu, rec, fields, filed)
}

func (e *editor) takeFields(old, neu int64, rec *copyDoc, fields []string, filed bool) error {
	d, err := e.load(neu, authz.Live)
	if err != nil {
		return err
	}
	kept := map[string]bool{} // fields a person had set on the new one
	for _, field := range fields {
		mine, err := e.marked(neu, field)
		if err != nil {
			return err
		}
		theirs, err := e.marked(old, field)
		if err != nil {
			return err
		}
		was, err := e.value(neu, field)
		if err != nil {
			return err
		}
		var row *string // what was said of a guess before it was replaced
		from, err := e.value(old, field)
		if err != nil {
			return err
		}
		mark, take := mine, false
		switch {
		// Elsewhere, what was written on the old one would reach other readers.
		case field == "collection":
			mark, take = theirs, true
		case mine:
			kept[field] = true
		case theirs || filed && filled(from):
			mark, take = theirs, true
		}
		switch {
		case take:
			// A guess goes with its value, and stays a guess.
			if row, err = e.takeGuess(old, neu, attributes.KeyOfHistoryField(field)); err == nil {
				err = e.copyValue(d, old, field)
			}
		case mine && field == "tags":
			err = e.joinTags(d, old)
		case mine && field == "note":
			err = e.joinNotes(d, old)
		}
		if err != nil {
			return err
		}
		if err := e.mark(d, field, mark); err != nil {
			return err
		}
		became, err := e.value(neu, field)
		if err != nil {
			return err
		}
		changed := was != became || mine != mark
		if changed || row != nil {
			rec.Fields = append(rec.Fields, copyField{Field: field, Was: raw(was), Became: raw(became), Mark: mine, Row: row, RowOnly: !changed})
		}
	}
	if filed {
		if rec.Extra, err = e.extras(neu); err != nil {
			return err
		}
		from, err := e.extras(old)
		if err != nil {
			return err
		}
		if err := e.setExtras(neu, *from); err != nil {
			return err
		}
		if err := e.takeStatus(old, neu, kept); err != nil {
			return err
		}
	}
	if err := e.finish(d); err != nil || !filed {
		return err
	}
	var indexed bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT EXISTS (SELECT 1 FROM embeddings WHERE document_id = ?)", neu).Scan(&indexed); err != nil || indexed {
		return err
	}
	_, err = jobs.NewQueue(nil).Enqueue(e.ctx, e.tx, neu, embedKind, nil)
	return err
}

// takeGuess gives neu what old's paper says of the detail key being unsure, and
// returns what neu said before, nil where that is the same.
func (e *editor) takeGuess(old, neu int64, key string) (*string, error) {
	theirs, err := e.guessState(old, key)
	if err != nil {
		return nil, err
	}
	had, err := e.guessState(neu, key)
	if err != nil || had == theirs {
		return nil, err
	}
	return &had, e.setGuessState(neu, key, theirs)
}

// guessState is "guessed", "empty" or "" for a detail nothing is recorded of.
func (e *editor) guessState(doc int64, key string) (state string, err error) {
	err = e.tx.QueryRowContext(e.ctx, "SELECT state FROM document_guessed WHERE document_id = ? AND key = ?", doc, key).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return state, err
}

func (e *editor) setGuessState(doc int64, key, state string) error {
	u := Unsure{Sure: []string{key}}
	switch state {
	case "guessed":
		u = Unsure{Guessed: []string{key}}
	case "empty":
		u = Unsure{Empty: []string{key}}
	}
	return SetUnsure(e.ctx, e.tx, doc, u)
}

// copyValue puts the old paper's value of a field on d.
func (e *editor) copyValue(d *docState, old int64, field string) error {
	switch field {
	case "title", "date", "sender", "type", "note":
		col := specs[field].col
		_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET "+col+" = (SELECT "+col+" FROM documents WHERE id = ?) WHERE id = ?", old, d.id) //nolint:gosec // columns come from a fixed map
		return err
	case "collection":
		var to nameRef
		if err := e.tx.QueryRowContext(e.ctx, "SELECT collection_id, awaiting_rules FROM documents WHERE id = ?", old).Scan(&to.ID, &to.Waiting); err != nil {
			return err
		}
		return e.putCollection(d.id, to)
	case "tags", "person":
		list, err := e.list(ListFields[field], old)
		if err != nil {
			return err
		}
		return e.setList(d, ListFields[field], list)
	}
	a, _, err := e.attr(field)
	if err != nil {
		return err
	}
	for _, q := range []struct{ table, columns string }{
		{"document_values", "attribute_id, value_id, one, printed"},
		{"document_details", "attribute_id, text, amount, currency"},
	} {
		if _, err := e.tx.ExecContext(e.ctx, "DELETE FROM "+q.table+" WHERE document_id = ? AND attribute_id = ?", d.id, a.ID); err != nil { //nolint:gosec // fixed names
			return err
		}
		if _, err := e.tx.ExecContext(e.ctx, "INSERT INTO "+q.table+" (document_id, "+q.columns+") SELECT ?, "+q.columns+" FROM "+q.table+ //nolint:gosec // fixed names
			" WHERE document_id = ? AND attribute_id = ?", d.id, old, a.ID); err != nil {
			return err
		}
	}
	return nil
}

// putCollection files the paper in a collection, shared through it or still
// waiting for the rules as it says.
func (e *editor) putCollection(doc int64, to nameRef) error {
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET collection_id = ? WHERE id = ?", to.ID, doc); err != nil {
		return err
	}
	// Set on its own: the move above would end the wait.
	_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET awaiting_rules = ? WHERE id = ?", to.Waiting, doc)
	return err
}

// mark sets whether a person set the field on d; finish saves the built-in ones.
func (e *editor) mark(d *docState, field string, set bool) error {
	a, ok, err := e.attr(field)
	if err != nil {
		return err
	}
	if ok && added(a) {
		return e.hand(d.id, a.ID, set)
	}
	if set {
		d.bits |= markOf(field)
	} else {
		d.bits &^= markOf(field)
	}
	return nil
}

// joinTags adds the other paper's tags to those of d.
func (e *editor) joinTags(d *docState, other int64) error {
	l := ListFields["tags"]
	list, err := e.list(l, d.id)
	if err != nil {
		return err
	}
	more, err := e.list(l, other)
	if err != nil {
		return err
	}
	for _, t := range more {
		if !slices.ContainsFunc(list, func(x nameRef) bool { return x.ID == t.ID }) {
			list = append(list, t)
		}
	}
	return e.setList(d, l, list)
}

// joinNotes puts the note of d after the old paper's, cutting neither.
func (e *editor) joinNotes(d *docState, old int64) error {
	var first, second string
	if err := e.tx.QueryRowContext(e.ctx, "SELECT o.note, n.note FROM documents o, documents n WHERE o.id = ? AND n.id = ?", old, d.id).
		Scan(&first, &second); err != nil {
		return err
	}
	return e.setColumn(d, "note", appended(first, second))
}

// appended is the two notes as one, which says once what both begin with.
func appended(first, second string) string {
	switch {
	case noteHolds(second, first):
		return second
	case noteHolds(first, second):
		return first
	}
	return first + "\n\n" + second
}

// noteHolds reports whether a paragraph of the note begins with all of part, as after
// a join or once more was written behind it. Found further in, or as half a word
// or figure, it may say something else there.
func noteHolds(note, part string) bool {
	return part == "" || regexp.MustCompile(`(?:^|\n\n)`+regexp.QuoteMeta(part)+`[.,;]?(?:\s|$)`).MatchString(note)
}

// typed reports whether a person set one of the fields on the scan from to
// something that the scan to does not hold.
func (e *editor) typed(from, to int64, fields ...string) (bool, error) {
	for _, field := range fields {
		if set, err := e.marked(from, field); err != nil {
			return false, err
		} else if !set {
			continue
		}
		theirs, err := e.value(from, field)
		if err != nil {
			return false, err
		}
		kept, err := e.value(to, field)
		if err != nil {
			return false, err
		}
		if filled(theirs) && !holdsValue(field, kept, theirs) {
			return true, nil
		}
	}
	return false, nil
}

// holdsValue reports whether what one paper holds in a field has in it what
// another does: all values of a list, all of a note, else the same value.
func holdsValue(field string, kept, theirs sql.NullString) bool {
	if field == "note" {
		var note, part string
		return json.Unmarshal([]byte(kept.String), &note) == nil && json.Unmarshal([]byte(theirs.String), &part) == nil && noteHolds(note, part)
	}
	var have, want []nameRef
	if json.Unmarshal([]byte(theirs.String), &want) != nil {
		return sameValue(kept, raw(theirs))
	}
	_ = json.Unmarshal([]byte(kept.String), &have) // none where nothing is held
	return !slices.ContainsFunc(want, func(w nameRef) bool {
		return !slices.ContainsFunc(have, func(h nameRef) bool { return h.ID == w.ID })
	})
}

// carryOver adds to the old scan, which is kept, the note and tags a person had
// put on the new one. They are left where that would show them to someone who
// could not see it.
func (e *editor) carryOver(neu, old int64, rec *copyDoc) error {
	if all, err := copies.SeenWith(e.ctx, e.tx, old, neu); err != nil || !all {
		return err
	}
	d, err := e.load(old, authz.Live)
	if err != nil {
		return err
	}
	for _, field := range []string{"tags", "note"} {
		if more, err := e.typed(neu, old, field); err != nil {
			return err
		} else if !more {
			continue
		}
		mine, err := e.marked(old, field)
		if err != nil {
			return err
		}
		was, err := e.value(old, field)
		if err != nil {
			return err
		}
		if field == "tags" {
			err = e.joinTags(d, neu)
		} else {
			var first, second string
			err = e.tx.QueryRowContext(e.ctx, "SELECT o.note, n.note FROM documents o, documents n WHERE o.id = ? AND n.id = ?", old, neu).Scan(&first, &second)
			if err == nil {
				err = e.setColumn(d, "note", appended(first, second))
			}
		}
		if err != nil {
			return err
		}
		became, err := e.value(old, field)
		if err != nil {
			return err
		}
		if err := e.mark(d, field, true); err != nil {
			return err
		}
		rec.Fields = append(rec.Fields, copyField{Field: field, Was: raw(was), Became: raw(became), Mark: mine})
	}
	if len(rec.Fields) == 0 {
		return nil
	}
	return e.finish(d)
}

// takeStatus files the new scan as the old one was filed: ready, or waiting on
// the same open question, unless a person answered that on the new one. Pages
// of its own that could not be read are asked about along with that question,
// until a person accepts them. One that still waits for the rules, which no job
// will put to it, asks for its collection.
func (e *editor) takeStatus(old, neu int64, kept map[string]bool) error {
	was, err := e.paperState(old)
	if err != nil {
		return err
	}
	asks := was.Status == "needs_look" && (was.Doubt || (was.Step == "date" || was.Step == "sender" || was.Step == "collection") && !kept[was.Step])
	to := paperState{Status: "ready"}
	if asks {
		to = paperState{Status: was.Status, Step: was.Step, Reason: was.Reason, Doubts: was.Doubts, Doubt: was.Doubt}
	}
	unread, err := e.unreadState(neu)
	if err != nil {
		return err
	}
	if unread != nil {
		if asks {
			if unread.Doubts, err = to.asDoubts(); err != nil {
				return err
			}
			unread.Doubt = unread.Doubts != ""
		}
		to = *unread
	}
	if err := e.setPaperState(neu, to); err != nil {
		return err
	}
	if _, err := e.tx.ExecContext(e.ctx, "DELETE FROM jobs WHERE document_id = ? AND state = 'queued' AND kind IN ('extract', 'ocr', 'classify')", neu); err != nil {
		return err
	}
	return e.askForCollection(neu)
}

// asDoubts is what a paper in this state asks about its details, as stored
// doubts: a missing date or sender becomes one too.
func (s paperState) asDoubts() (string, error) {
	missing := s.Step == "date" || s.Step == "sender"
	if !missing && !s.Doubt {
		return "", nil // the doubts it still holds are answered
	}
	doubts, err := s.doubts()
	if err != nil {
		return "", err
	}
	if missing && !slices.ContainsFunc(doubts, func(d classify.Doubt) bool { return d.Field == s.Step }) {
		d := classify.Doubt{Field: s.Step}
		if !ReasonOfAnother(s.Reason, s.Step, doubts) {
			d.Why = s.Reason
		}
		doubts = slices.Insert(doubts, 0, d)
	}
	if len(doubts) == 0 {
		return "", nil
	}
	return marshal(doubts).String, nil
}

func (s paperState) doubts() (out []classify.Doubt, err error) {
	if s.Doubts != "" {
		err = json.Unmarshal([]byte(s.Doubts), &out)
	}
	return out, err
}

// unread names the pages of a paper that are left to read, "" for none.
func (e *editor) unread(doc int64) (string, error) {
	var list string
	if err := e.tx.QueryRowContext(e.ctx, "SELECT missed_pages FROM documents WHERE id = ?", doc).Scan(&list); err != nil {
		return "", err
	}
	var pages []int
	if err := json.Unmarshal([]byte(list), &pages); err != nil || len(pages) == 0 {
		return "", err
	}
	return UnreadReason(pages), nil
}

// asksPages reports whether reason is that of a paper which asks about its pages
// left to read.
func (e *editor) asksPages(doc int64, reason string) (bool, error) {
	unread, err := e.unread(doc)
	return unread != "" && reason == unread, err
}

// unreadState is how a paper with pages left to read is filed, nil when it has
// none or a person accepted it when asked about those pages. Being ready does not
// tell: a paper can be filed with nobody told of its pages. It is worded and
// marked as the pipeline files such a paper.
func (e *editor) unreadState(doc int64) (*paperState, error) {
	reason, err := e.unread(doc)
	if err != nil || reason == "" {
		return nil, err
	}
	var gaveUp, asks bool
	if err := e.tx.QueryRowContext(e.ctx, `SELECT d.ai_blocked = 2 OR COALESCE((SELECT j.payload ->> '$.gave_up' FROM jobs j
		WHERE j.document_id = d.id AND j.kind = 'classify' ORDER BY j.id DESC LIMIT 1), 0), d.reason = ?
		FROM documents d WHERE d.id = ?`, reason, doc).Scan(&gaveUp, &asks); err != nil {
		return nil, err
	}
	// Asking about them now, it is to be accepted anew.
	if !asks {
		if accepted, err := PagesAccepted(e.ctx, e.tx, doc, reason); err != nil || accepted {
			return nil, err
		}
	}
	out := &paperState{Status: "needs_look", Step: "retry", Reason: reason}
	if gaveUp {
		out.Blocked = 2 // saving the AI settings reads them again
	}
	return out, nil
}

// PagesAccepted reports whether a person accepted the paper when asked about its
// unread pages in the words of reason, and has not had it read again since.
func PagesAccepted(ctx context.Context, q db.Queryer, doc int64, reason string) (yes bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history h WHERE h.document_id = ?1 AND h.field = 'confirmed' AND h.undone_at IS NULL
		AND h.old ->> '$.reason' = ?2 AND NOT EXISTS (SELECT 1 FROM history r WHERE r.document_id = ?1 AND r.field IN ('reread', 'reclassify') AND r.id > h.id))`,
		doc, reason).Scan(&yes)
	return yes, err
}

// UnreadReason names the pages that could not be read.
func UnreadReason(pages []int) string {
	const most = 8
	names := make([]string, 0, most+1)
	for _, n := range pages[:min(len(pages), most)] {
		names = append(names, strconv.Itoa(n))
	}
	if more := len(pages) - most; more > 0 {
		names = append(names, strconv.Itoa(more)+" more")
	}
	if len(names) == 1 {
		return "Page " + names[0] + " could not be read"
	}
	last := len(names) - 1
	return "Pages " + strings.Join(names[:last], ", ") + " and " + names[last] + " could not be read"
}

// paperState is the status a paper has, apart from what is filed on it.
type paperState struct {
	Status  string `json:"status"`
	Step    string `json:"step"`
	Reason  string `json:"reason"`
	Doubts  string `json:"doubts"`
	Doubt   bool   `json:"doubt"`
	Blocked int    `json:"blocked"`
	Held    bool   `json:"held"`
}

func (e *editor) paperState(doc int64) (paperState, error) {
	var s paperState
	err := e.tx.QueryRowContext(e.ctx, "SELECT status, step, reason, doubts, doubt, ai_blocked, held FROM documents WHERE id = ?", doc).
		Scan(&s.Status, &s.Step, &s.Reason, &s.Doubts, &s.Doubt, &s.Blocked, &s.Held)
	return s, err
}

func (e *editor) setPaperState(doc int64, s paperState) error {
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = ?, step = ?, reason = ?, doubts = ?, ai_blocked = ?, held = ?, updated_at = ? WHERE id = ?",
		s.Status, s.Step, s.Reason, s.Doubts, s.Blocked, s.Held, e.now, doc); err != nil {
		return err
	}
	// Set on its own: the change of status above would clear it.
	_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET doubt = ? WHERE id = ?", s.Doubt, doc)
	return err
}

// copyExtras is what a paper has pending about its added attributes.
type copyExtras struct {
	Fills    [][3]int64   `json:"fills,omitempty"` // attribute, tries, after
	Question *keptOpening `json:"question,omitempty"`
}

type keptOpening struct {
	Step   string `json:"step"`
	Reason string `json:"reason"`
	Doubts string `json:"doubts"`
	Doubt  bool   `json:"doubt"`
	At     int64  `json:"at"`
}

func (e *editor) extras(doc int64) (*copyExtras, error) {
	out := &copyExtras{}
	rows, err := e.tx.QueryContext(e.ctx, "SELECT attribute_id, tries, after FROM attribute_fills WHERE document_id = ?", doc)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var f [3]int64
		if err := rows.Scan(&f[0], &f[1], &f[2]); err != nil {
			return nil, err
		}
		out.Fills = append(out.Fills, f)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var q keptOpening
	err = e.tx.QueryRowContext(e.ctx, "SELECT step, reason, doubts, doubt, held_at FROM held_questions WHERE document_id = ?", doc).
		Scan(&q.Step, &q.Reason, &q.Doubts, &q.Doubt, &q.At)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return out, nil
	case err != nil:
		return nil, err
	}
	out.Question = &q
	return out, nil
}

func (e *editor) setExtras(doc int64, x copyExtras) error {
	for _, q := range []string{"DELETE FROM attribute_fills", "DELETE FROM held_questions"} {
		if _, err := e.tx.ExecContext(e.ctx, q+" WHERE document_id = ?", doc); err != nil {
			return err
		}
	}
	for _, f := range x.Fills {
		if _, err := e.tx.ExecContext(e.ctx, "INSERT INTO attribute_fills (attribute_id, document_id, tries, after) VALUES (?, ?, ?, ?)", f[0], doc, f[1], f[2]); err != nil {
			return err
		}
	}
	if q := x.Question; q != nil {
		_, err := e.tx.ExecContext(e.ctx, "INSERT INTO held_questions (document_id, step, reason, doubts, doubt, held_at) VALUES (?, ?, ?, ?, ?, ?)",
			doc, q.Step, q.Reason, q.Doubts, q.Doubt, q.At)
		return err
	}
	return nil
}

// raw is a history value as the undo of an answer holds it.
func raw(v sql.NullString) json.RawMessage {
	if !v.Valid {
		return nil
	}
	return json.RawMessage(v.String)
}

// mayAnswerAny reports whether p has what answering takes, whatever the pair.
func mayAnswerAny(p authz.Principal) bool {
	return !p.ViaClaude && p.Has(authz.View|authz.Edit|authz.Trash)
}
