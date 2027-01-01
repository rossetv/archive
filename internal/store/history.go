package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
)

// fieldTrash is the history field of a move to the Trash.
const fieldTrash = "trash"

// logged is one entry of a document's history.
type logged struct {
	id, at      int64
	field, who  string
	old, new    sql.NullString
	undone, uid sql.NullInt64
	via         bool
	gone        bool   // the collection it would return to no longer exists
	note        string // why Archive, or an answer on another document, made it
}

// docLog is a document's history, newest first, with what Undo asks of the
// document.
type docLog struct {
	status, step string
	doubt        bool
	pages        bool // it asks about its unread pages
	trashed      sql.NullInt64
	entries      []logged
	attrs        attributes.Set
	// why an answer about two scans cannot be undone, by entry
	copyMoved map[int64]error
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func readLog(ctx context.Context, q querier, doc int64) (docLog, error) {
	var d docLog
	var reason, missed string
	err := q.QueryRowContext(ctx, "SELECT status, step, doubt, trashed_at, reason, missed_pages FROM documents WHERE id = ?", doc).
		Scan(&d.status, &d.step, &d.doubt, &d.trashed, &reason, &missed)
	if err != nil {
		return d, err
	}
	if d.pages, err = AsksPages(missed, reason); err != nil {
		return d, err
	}
	if d.attrs, err = attributes.Load(ctx, q); err != nil {
		return d, err
	}
	rs, err := q.QueryContext(ctx, `SELECT h.id, h.at, h.field, h.old, h.new, h.via_claude, h.undone_at,
		h.user_id, COALESCE(NULLIF(u.name, ''), u.email, ''),
		h.field = 'collection' AND h.old IS NOT NULL AND NOT EXISTS (SELECT 1 FROM collections c
			WHERE c.id = CASE WHEN json_valid(h.old) THEN json_extract(h.old, '$.id') END), COALESCE(h.note, '')
		FROM history h LEFT JOIN users u ON u.id = h.user_id
		WHERE h.document_id = ? AND h.field <> ? ORDER BY h.at DESC, h.id DESC`, doc, fieldSettled)
	if err != nil {
		return d, err
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var h logged
		if err := rs.Scan(&h.id, &h.at, &h.field, &h.old, &h.new, &h.via, &h.undone, &h.uid, &h.who, &h.gone, &h.note); err != nil {
			return d, err
		}
		d.entries = append(d.entries, h)
	}
	if err := errors.Join(rs.Err(), rs.Close()); err != nil {
		return d, err
	}
	d.copyMoved = map[int64]error{}
	for _, h := range d.entries {
		if h.field == fieldCopy {
			if d.copyMoved[h.id], err = copyMoved(ctx, q, h.id, h.new); err != nil {
				return d, err
			}
		}
	}
	return d, nil
}

// refusal is why an entry cannot be undone: in the short words a batch undo gives
// of a paper it left, and in a sentence for whoever asked to undo the one.
type refusal struct{ short, sentence string }

func (r *refusal) Error() string { return ErrInvalid.Error() + ": " + r.short }

// Unwrap makes a refusal an ErrInvalid.
func (r *refusal) Unwrap() error { return ErrInvalid }

// Text is what a person is told.
func (r *refusal) Text() string { return r.sentence }

var (
	refusedNever    = &refusal{"this entry cannot be undone", "This can’t be undone."}
	refusedUndone   = &refusal{"already undone", "This has been undone already."}
	refusedReplaced = &refusal{"a later change replaced this one", "This was changed again later."}
	refusedMovedOn  = &refusal{"this document has moved on since", "This paper has moved on since, so this can’t be undone."}
	refusedFolder   = &refusal{"unknown collection", "You can’t put it in the folder it was in."}
	refusedGone     = &refusal{"unknown value", "The folder it was in is gone."}
)

// refuse is why p may not undo h now, or nil. Undo and the history's can_undo
// both go by it, so that what is offered is what is accepted.
func (d docLog) refuse(p authz.Principal, h logged) error {
	// An answer is undone on both papers, in Trash or out of it.
	if h.field == fieldCopy {
		switch {
		case !mayAnswerAny(p):
			return ErrForbidden
		case h.undone.Valid:
			return refusedUndone
		}
		return d.copyMoved[h.id]
	}
	trash := h.field == fieldTrash
	// The Trash entry wants the document in the Trash, every other one out of it.
	if d.trashed.Valid != trash {
		return ErrNotFound
	}
	perm := authz.Edit
	if trash {
		perm = authz.Restore
	}
	_, known := specs[h.field]
	a, attribute := d.attrs.ByKey(attributes.KeyOfHistoryField(h.field))
	// A confirmation kept without what the document was waiting for stays.
	if !trash && !known && !attribute && (h.field != "confirmed" || !h.old.Valid) {
		return refusedNever
	}
	if !p.Has(perm) {
		return ErrForbidden
	}
	if h.undone.Valid {
		return refusedUndone
	}
	if attribute {
		if err := usable(a); err != nil {
			return err
		}
		// One put back as new does not take on what it held before.
		if h.at < a.MadeAt {
			return invalid("“%s” was put back since, so this change cannot be undone", a.Name)
		}
	}
	// A trashing before the latest one has nothing left to take back.
	if trash && h.at < d.trashed.Int64 || slices.ContainsFunc(d.entries, func(o logged) bool {
		return o.field == h.field && o.id > h.id && !o.undone.Valid
	}) {
		return refusedReplaced
	}
	if _, ok := readNoDateNote(h.field, h.new); ok && !d.asksAgain() {
		return refusedMovedOn
	}
	if h.field == "collection" && h.old.Valid {
		var to nameRef
		if err := json.Unmarshal([]byte(h.old.String), &to); err != nil {
			return invalid("bad history entry")
		}
		if to.ID == 0 || !p.AllCollections && !slices.Contains(p.Collections, to.ID) {
			return refusedFolder
		}
		if h.gone {
			return refusedGone
		}
	}
	if h.field == "confirmed" {
		return d.refuseUnconfirm(h)
	}
	return nil
}

// refuseUnconfirm is refuse for an acceptance, which stays once the document
// has been read again, corrected or has moved on.
func (d docLog) refuseUnconfirm(h logged) error {
	var was confirmation
	if err := json.Unmarshal([]byte(h.old.String), &was); err != nil {
		return invalid("bad history entry")
	}
	// What a later correction could have answered: the doubt, or the missing field.
	answers := []string{was.Step}
	if was.Doubt {
		answers = []string{"title", "date", "sender", "type"}
		for _, a := range d.attrs {
			if added(a) {
				answers = append(answers, a.Key)
			}
		}
	}
	if slices.ContainsFunc(d.entries, func(o logged) bool {
		return o.id > h.id && (o.field == "reread" || o.field == "reclassify" || !o.undone.Valid && slices.Contains(answers, o.field))
	}) {
		return refusedReplaced
	}
	if !canReopen(d.status, d.step) {
		return refusedMovedOn
	}
	return nil
}

// undoRow reverses one history entry and returns its document.
func (e *editor) undoRow(hid int64) (int64, error) {
	var (
		doc   int64
		field string
	)
	err := e.tx.QueryRowContext(e.ctx, "SELECT document_id, field FROM history WHERE id = ?", hid).Scan(&doc, &field)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if field == fieldCopy {
		return e.undoCopy(hid, doc)
	}
	which := authz.Live
	if e.trashed {
		which = authz.InTrash
	}
	if field == fieldTrash {
		which = authz.InTrash
		if !canSeeTrash(e.p) {
			return 0, ErrNotFound
		}
	}
	// Scope comes first: an entry of a document out of scope answers like a missing one.
	d, err := e.load(doc, which)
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
	// History hides the entry of an attribute that is off, so the refusal would
	// be the one thing to name it.
	if a, ok := log.attrs.ByKey(attributes.KeyOfHistoryField(field)); ok && !a.On() {
		if heard, err := e.hears(a); err != nil {
			return 0, err
		} else if !heard {
			return 0, ErrNotFound
		}
	}
	// refuse would want the document out of the Trash first.
	if e.trashed {
		log.trashed = sql.NullInt64{}
	}
	if err := log.refuse(e.p, log.entries[i]); err != nil {
		return 0, err
	}
	old := log.entries[i].old
	a, attribute := log.attrs.ByKey(attributes.KeyOfHistoryField(field))
	account := attribute && a.Kind == attributes.ID
	var left nameRef // the account the document leaves
	e.made, e.undid = sql.NullString{}, sql.NullBool{}
	if account {
		if left, err = e.account(doc, a); err != nil {
			return 0, err
		}
	}
	l, list, err := e.listField(field)
	if err != nil {
		return 0, err
	}
	switch {
	case field == "confirmed":
		err = e.unconfirm(d, hid, old.String)
	case list:
		if old, err = e.ownList(l, doc, old, log.entries[i].new); err == nil {
			err = e.revert(d, hid, field, old, gained(log.entries[i].old, old))
		}
	default:
		err = e.revert(d, hid, field, old, false)
	}
	if err != nil {
		return 0, err
	}
	if err := e.unnameGuesses(doc, hid); err != nil {
		return 0, err
	}
	if account {
		if err := e.unjoin(a, hid, left.ID); err != nil {
			return 0, err
		}
		if err := e.finish(d); err != nil {
			return 0, err
		}
	}
	// The entry says of an account made again that it was made, for dropMade.
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET undone_at = ?, old = COALESCE(?, old) WHERE id = ?", e.now, e.made, hid); err != nil {
		return 0, err
	}
	// An undo that is itself recorded leads back to the account.
	if account && !e.recording {
		// Usually one and the same.
		for _, id := range []int64{left.ID, accountOf(log.entries[i].new).ID} {
			if err := e.dropMade(a, id); err != nil {
				return 0, err
			}
		}
	}
	// Claude's undo is written down, where it is, by undoEntry.
	if field == fieldTrash && !e.p.ViaClaude {
		return doc, e.log(doc, fieldRestored, nil, nil)
	}
	return doc, nil
}

// ownList is the list to restore from an entry: what the document carries now
// without the values the entry gave it and with those it took off. The rest is
// left alone, since an undo in Settings can have put a value there meanwhile
// without an entry of its own.
func (e *editor) ownList(l ListField, doc int64, old, new sql.NullString) (sql.NullString, error) {
	var was []nameRef
	var became []notedRef
	// An added attribute records an empty list as nothing.
	if !old.Valid {
		old = sql.NullString{String: "[]", Valid: true}
	}
	if !new.Valid {
		new = sql.NullString{String: "[]", Valid: true}
	}
	if json.Unmarshal([]byte(old.String), &was) != nil {
		return old, nil
	}
	// A change in Settings marks the value it took off.
	settings := slices.ContainsFunc(was, func(t nameRef) bool { return t.ByList })
	if err := json.Unmarshal([]byte(new.String), &became); err != nil {
		if !settings {
			return old, nil
		}
		return old, invalid("bad history entry")
	}
	list, err := e.list(l, doc)
	if err != nil {
		return old, err
	}
	for _, t := range became {
		if t.Kept || slices.ContainsFunc(was, func(o nameRef) bool { return o.ID == t.ID && o.Name == t.Name }) {
			continue
		}
		i, err := e.indexOf(l, list, t)
		if err != nil {
			return old, err
		}
		if i >= 0 {
			list = slices.Delete(list, i, i+1)
		}
	}
	for _, t := range was {
		if t.ByList || !settings && !slices.ContainsFunc(became, func(n notedRef) bool { return n.ID == t.ID && n.Name == t.Name }) {
			list = append(list, t)
		}
	}
	out, err := json.Marshal(list)
	return sql.NullString{String: string(out), Valid: true}, err
}

// gained reports whether the list is has a value that was does not.
func gained(was, is sql.NullString) bool {
	var before, now []nameRef
	_ = json.Unmarshal([]byte(was.String), &before)
	_ = json.Unmarshal([]byte(is.String), &now)
	return slices.ContainsFunc(now, func(v nameRef) bool {
		return !slices.ContainsFunc(before, func(b nameRef) bool { return b.ID == v.ID })
	})
}

// indexOf is where list has the value an entry recorded, or -1. Its name may have
// changed since, and so may its id, which another value can then have.
func (e *editor) indexOf(l ListField, list []nameRef, t notedRef) (int, error) {
	at := slices.IndexFunc(list, func(c nameRef) bool { return c.ID == t.ID })
	if at >= 0 {
		if same, err := led(e.ctx, e.tx, l, t.Name, list[at]); same || err != nil {
			return at, err
		}
	}
	for i, c := range list {
		if same, err := led(e.ctx, e.tx, l, t.Name, c); same || err != nil {
			return i, err
		}
	}
	// A rename from before changes were recorded left no trace of the name.
	var known bool
	err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM value_changes WHERE kind = ? AND old_name = ?)`, l.kind(), t.Name).Scan(&known)
	if known || err != nil {
		return -1, err
	}
	return at, nil
}

// led says whether v has the name still, or renames in Settings, or undoing
// them, led it from that name to its own.
func led(ctx context.Context, tx *sql.Tx, l ListField, name string, v nameRef) (bool, error) {
	if db.SameName(v.Name, name) {
		return true, nil
	}
	var renamed bool
	err := tx.QueryRowContext(ctx, `WITH RECURSIVE had(name) AS (SELECT ? UNION
		SELECT IIF(c.old_name = had.name, c.new_name, c.old_name) FROM had JOIN value_changes c
		ON c.old_name = had.name OR c.new_name = had.name AND c.undone_at IS NOT NULL
		WHERE c.kind = ? AND c.action = 'rename' AND c.old_id = ?)
		SELECT EXISTS (SELECT 1 FROM had WHERE name = ?)`, name, l.kind(), v.ID, v.Name).Scan(&renamed)
	return renamed, err
}

// kind is what value_changes calls the field.
func (l ListField) kind() string { return attributes.KeyOfHistoryField(l.Field) }

// revert puts back the value a change to a field replaced, along with what
// that change settled. With more, the detail keeps a value of another change, and
// what is on record of that.
func (e *editor) revert(d *docState, hid int64, field string, old sql.NullString, more bool) error {
	set, guess, err := e.before(d.id, field, hid)
	if err != nil {
		return err
	}
	key := attributes.KeyOfHistoryField(field)
	had, err := GuessRow(e.ctx, e.tx, d.id, key)
	if err != nil {
		return err
	}
	e.undid = sql.NullBool{Bool: had, Valid: e.recording}
	if err := SetGuessRow(e.ctx, e.tx, d.id, key, guess || more && had); err != nil {
		return err
	}
	merge, marked, err := e.merge(hid)
	if err != nil {
		return err
	}
	// A merge marks only what was marked on the merged attribute, so any other mark
	// is from somebody confirming the value since.
	since := merge != "" && !marked
	if merge == "" && more {
		// Archive marks nothing, and a later edit that Claude undid can be in force again.
		if err := e.tx.QueryRowContext(e.ctx, `SELECT h.user_id IS NULL AND h.via_claude = 0 OR EXISTS (SELECT 1 FROM history o
			WHERE o.document_id = h.document_id AND o.field = h.field AND o.id > h.id AND `+stands+`
				AND NOT EXISTS (SELECT 1 FROM attribute_changes c WHERE c.batch = o.batch)) FROM history h WHERE h.id = ?`, hid).Scan(&since); err != nil {
			return err
		}
	}
	confirmed := false
	if since && !set {
		if confirmed, err = e.marked(d.id, field); err != nil {
			return err
		}
	}
	if err := e.restore(d, field, old); err != nil {
		return err
	}
	if confirmed {
		// It speaks for what is left, not for a detail left empty.
		a, _, err := e.attr(field)
		if err != nil {
			return err
		}
		if err := e.tx.QueryRowContext(e.ctx, "SELECT ? IN ("+carriers(a)+")", d.id).Scan(&set); err != nil { //nolint:gosec // conditions are fixed text
			return err
		}
	}
	if !set {
		a, ok, err := e.attr(field)
		if err != nil {
			return err
		}
		if ok && added(a) {
			err = e.hand(d.id, a.ID, false)
		} else {
			_, err = e.tx.ExecContext(e.ctx, "UPDATE documents SET set_by_person = set_by_person & ~? WHERE id = ?", int64(markOf(field)), d.id)
		}
		if err != nil {
			return err
		}
	}
	// The undo of the whole merge has nothing left to take back here, but where
	// this undo can be undone.
	if merge != "" && !e.recording {
		if _, err := e.tx.ExecContext(e.ctx, "DELETE FROM attribute_moves WHERE batch = ? AND document_id = ?", merge, d.id); err != nil {
			return err
		}
	}
	return e.reopen(d.id, field, hid)
}

// merge is the batch of the merge of attributes that wrote the entry hid, "" for
// none, and whether the merged attribute is marked on the document.
func (e *editor) merge(hid int64) (batch string, marked bool, err error) {
	err = e.tx.QueryRowContext(e.ctx, `SELECT h.batch, `+handMarked("h.document_id", "a.key")+` FROM history h
		JOIN attribute_changes c ON c.batch = h.batch AND c.action = 'merge' JOIN attributes a ON a.id = c.attribute_id
		WHERE h.id = ?`, hid).Scan(&batch, &marked)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return batch, marked, err
}

// ReasonProviderDown is why a document waits while its job retries a provider
// that did not answer.
const ReasonProviderDown = "AI provider unavailable, will retry"

// unconfirm puts back to needs-a-look a document a person accepted as it was.
func (e *editor) unconfirm(d *docState, hid int64, old string) error {
	var was confirmation
	if err := json.Unmarshal([]byte(old), &was); err != nil {
		return invalid("bad history entry")
	}
	if was.Reason == ReasonProviderDown {
		var queued bool
		if err := e.tx.QueryRowContext(e.ctx, "SELECT EXISTS (SELECT 1 FROM jobs WHERE document_id = ? AND state IN ('queued', 'running'))", d.id).Scan(&queued); err != nil {
			return err
		}
		if !queued {
			was.Reason = "The AI provider was unavailable"
		}
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = 'needs_look', step = ?, reason = ?, ai_blocked = ? WHERE id = ? AND held = 0",
		was.Step, was.Reason, was.Blocked, d.id); err != nil {
		return err
	}
	// Set on its own: the change of status above would clear it.
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET doubt = ? WHERE id = ?", was.Doubt, d.id); err != nil {
		return err
	}
	_, guess, err := e.before(d.id, "confirmed", hid)
	if err != nil {
		return err
	}
	// Only settling the order the date is printed in, which leaves a note, ended
	// that it is a guess or made it one.
	var settled bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT note IS NOT NULL FROM history WHERE id = ?", hid).Scan(&settled); err != nil {
		return err
	}
	if guess || settled {
		if err := SetGuessRow(e.ctx, e.tx, d.id, "date", guess); err != nil {
			return err
		}
	}
	if err := e.remark(d.id, hid, false); err != nil {
		return err
	}
	return e.finish(d)
}

// before reports whether field was marked as set by a person before the entry, and
// whether it was on record as guessed, so that undoing it can leave both as they
// were: as the entry recorded it, else the mark from the entries before it.
// Unrecorded, the collection and the Trash are reported as set: an upload can
// choose a collection without a history entry, and the Trash has no mark.
func (e *editor) before(doc int64, field string, hid int64) (set, guess bool, err error) {
	var was sql.NullBool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT was_set, was_guess IS 1 FROM history WHERE id = ?", hid).Scan(&was, &guess); err != nil || was.Valid {
		return was.Bool, guess, err
	}
	if field == "collection" || field == fieldTrash {
		return true, guess, nil
	}
	// A list change in Settings is an entry too, and so are a merge of attributes,
	// Claude's undo and, with a note, what an answer about another document filed, but
	// they chose nothing for the document.
	err = e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND field = ? AND id < ?
		AND undone_at IS NULL AND note IS NULL AND (user_id IS NOT NULL OR via_claude = 1) AND instr(coalesce(old, ''), '"by_list":true') = 0
		AND NOT EXISTS (SELECT 1 FROM attribute_changes c WHERE c.batch = history.batch AND c.action = 'merge')
		AND NOT EXISTS (SELECT 1 FROM history o, history u WHERE u.id = history.id AND `+undid+`))`, doc, field, hid).Scan(&set)
	return set, guess, err
}

// undid is the SQL condition that the entry u is Claude's undo of the entry o.
const undid = "o.document_id = u.document_id AND o.field = u.field AND o.id < u.id AND u.via_claude = 1 AND o.undone_at = u.at"

// A document that has since only asked for its collection can still be
// reopened: that question comes back once the reopened one is answered.
const reopenable = "(status = 'ready' OR status = 'needs_look' AND step = 'collection')"

// canReopen is reopenable for a document already read.
func canReopen(status, step string) bool {
	return status == "ready" || status == "needs_look" && step == "collection"
}

// reopen puts a document back to needs-a-look when undoing the very entry that
// settled it brings back what was wrong: a missing date or sender, or the value
// the AI doubted. The question asks again about what its answer left as it was.
func (e *editor) reopen(doc int64, field string, hid int64) error {
	var (
		doubt sql.NullString
		at    int64
	)
	err := e.tx.QueryRowContext(e.ctx, "SELECT old, at FROM history WHERE document_id = ? AND field = ? AND new = ?", doc, fieldSettled, hid).Scan(&doubt, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return e.settleAgain(doc, field, hid)
	}
	if err != nil {
		return err
	}
	if !doubt.Valid {
		if field == "date" {
			if asked, err := e.askDateAgain(doc, hid); asked || err != nil {
				return err
			}
		}
		missing := specs[field].col + " IS NULL"
		if l, ok := ListFields[field]; ok {
			missing = "NOT EXISTS (SELECT 1 FROM " + l.Join + " WHERE document_id = documents.id)"
		} else if specs[field].col == "" {
			return nil // no document waits for an added attribute to be there
		}
		res, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = 'needs_look', step = ?, reason = ? WHERE id = ? AND "+missing+" AND "+reopenable, //nolint:gosec // names come from fixed maps
			field, "The "+field+" is missing", doc)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		return e.askAgain(doc, hid)
	}
	var reason string
	if err := json.Unmarshal([]byte(doubt.String), &reason); err != nil {
		return invalid("bad history entry")
	}
	// A later reading judged the document again, and its verdict stands. So does
	// another correction made in the same edit, while it has not been undone.
	res, err := e.tx.ExecContext(e.ctx, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = ? WHERE id = ? AND `+reopenable+`
		AND NOT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND field IN ('reread', 'reclassify') AND id > ?)
		AND NOT EXISTS (SELECT 1 FROM history s JOIN history h ON h.id = s.new AND h.undone_at IS NULL
			WHERE s.document_id = ? AND s.field = ? AND s.at = ? AND s.old = ? AND h.id <> ?)`,
		reason, doc, doc, hid, doc, fieldSettled, at, doubt.String, hid)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	// Set on its own: the change of status above would clear it.
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET doubt = 1 WHERE id = ?", doc); err != nil {
		return err
	}
	return e.askAgain(doc, hid)
}

// askAgain is the end of reopen: the mark that the answer hid put goes. What a
// correction through Claude left as guesses is asked about again, so is none.
func (e *editor) askAgain(doc, hid int64) error {
	var viaClaude bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT via_claude FROM history WHERE id = ?", hid).Scan(&viaClaude); err != nil {
		return err
	}
	if viaClaude {
		asked, err := UnconfirmedAsked(e.ctx, e.tx, doc)
		if err != nil {
			return err
		}
		if err := SetUnsure(e.ctx, e.tx, doc, Unsure{Sure: asked}); err != nil {
			return err
		}
	}
	return e.remark(doc, hid, false)
}

// settleAgain ends the needs-a-look that Claude's undo, the entry hid, brought
// back, now that the value which had settled it is in place again. The doubt of
// a reading made since that value was given stands. A missing date or sender is
// the undo's own doing, so there only a reading after the undo counts.
func (e *editor) settleAgain(doc int64, field string, hid int64) error {
	var yes bool
	if err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM documents d WHERE d.id = ? AND d.status = 'needs_look' AND d.held = 0 AND (
		? = 'collection' AND d.step = 'collection' AND d.awaiting_rules = 0
		OR EXISTS (SELECT 1 FROM history h
			JOIN history o ON o.document_id = h.document_id AND o.field = h.field AND o.id < h.id AND o.undone_at = h.at
			JOIN history s ON s.document_id = h.document_id AND s.field = ? AND s.new = o.id
			WHERE h.id = ? AND h.via_claude = 1 AND IIF(s.old IS NULL, d.step = h.field, d.doubt = 1 AND d.reason = s.old ->> '$')
				AND NOT EXISTS (SELECT 1 FROM history r WHERE r.document_id = d.id AND r.field IN ('reread', 'reclassify')
					AND r.id > IIF(s.old IS NULL, h.id, o.id)))))`,
		doc, field, fieldSettled, hid).Scan(&yes); err != nil || !yes {
		return err
	}
	var answer sql.NullInt64
	if err := e.tx.QueryRowContext(e.ctx, `SELECT MAX(o.id) FROM history h JOIN history o ON o.document_id = h.document_id
		AND o.field = h.field AND o.id < h.id AND o.undone_at = h.at WHERE h.id = ? AND h.via_claude = 1`, hid).Scan(&answer); err != nil {
		return err
	}
	if answer.Valid {
		if put, _, err := e.dateNote(doc, answer.Int64); err != nil {
			return err
		} else if put != 0 {
			if waits, err := e.unaskDate(doc, put); err != nil {
				return err
			} else if waits {
				return e.remark(doc, answer.Int64, true)
			}
		}
	}
	var viaClaude bool
	if answer.Valid {
		if err := e.tx.QueryRowContext(e.ctx, "SELECT via_claude FROM history WHERE id = ?", answer.Int64).Scan(&viaClaude); err != nil {
			return err
		}
	}
	if err := e.corrected(doc, viaClaude); err != nil {
		return err
	}
	if answer.Valid {
		if err := e.remark(doc, answer.Int64, true); err != nil {
			return err
		}
	}
	return e.nameGuesses(doc)
}

// restore puts the old value of a history entry back.
func (e *editor) restore(d *docState, field string, old sql.NullString) error {
	if field == fieldTrash {
		return e.untrash(d.id)
	}
	a, attribute, err := e.attr(field)
	if err != nil {
		return err
	}
	switch l, isList := ListFields[field]; {
	case attribute && added(a):
		if err := e.restoreAdded(d, a, old); err != nil {
			return err
		}
	case isList:
		var list []nameRef
		if err := json.Unmarshal([]byte(old.String), &list); err != nil {
			return invalid("bad history entry")
		}
		if err := e.restoreList(d, a, l, list); err != nil {
			return err
		}
	case field == "title" || field == "note":
		var v string // a merge of attributes records an empty note as nothing
		if old.Valid {
			if err := json.Unmarshal([]byte(old.String), &v); err != nil {
				return invalid("bad history entry")
			}
		}
		if err := e.setColumn(d, field, v); err != nil {
			return err
		}
	case field == "date":
		if err := e.restoreDate(d, old); err != nil {
			return err
		}
	default:
		var arg any
		waiting := false
		if old.Valid {
			var t nameRef
			if err := json.Unmarshal([]byte(old.String), &t); err != nil {
				return invalid("bad history entry")
			}
			if field == "collection" {
				r, err := e.collection(t.ID)
				if err != nil {
					return err
				}
				arg, waiting = r.ID, t.Waiting
			} else {
				to, err := e.follow(a, t)
				if err != nil {
					return err
				}
				// Following must not leave the document as it already is.
				if cur := d.ids[field]; cur.Valid && to.ID == cur.Int64 {
					to = t
				}
				r, err := e.again(a, to)
				if err != nil {
					return err
				}
				arg = r.ID
			}
		}
		if err := e.setColumn(d, field, arg); err != nil {
			return err
		}
		if waiting {
			if err := e.waitAgain(d); err != nil {
				return err
			}
		}
	}
	return e.finish(d)
}

// waitAgain hands a document's collection back to the rules, filing it at once
// when no plain-language rule is left to end the wait.
func (e *editor) waitAgain(d *docState) error {
	d.bits &^= classify.FieldCollection
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET awaiting_rules = 1 WHERE id = ?", d.id); err != nil {
		return err
	}
	if err := collections.ReleaseWaiting(e.ctx, e.tx, time.Unix(e.now, 0)); err != nil {
		return err
	}
	return e.askForCollection(d.id)
}

// askForCollection flags a waiting document that no job is going to file, so
// that it cannot stay unshared unnoticed.
func (e *editor) askForCollection(doc int64) error {
	_, err := e.tx.ExecContext(e.ctx, `UPDATE documents SET status = 'needs_look', step = 'collection', reason = 'Choose a collection'
		WHERE id = ? AND awaiting_rules = 1 AND status <> 'needs_look'
		AND NOT EXISTS (SELECT 1 FROM jobs WHERE document_id = documents.id AND kind IN ('extract', 'ocr', 'classify') AND state IN ('queued', 'running'))`, doc)
	return err
}

// restoreDate puts an earlier date back. One that cannot be true stays out:
// the document is flagged instead, as a new reading would.
func (e *editor) restoreDate(d *docState, old sql.NullString) error {
	if !old.Valid {
		return e.setColumn(d, "date", nil)
	}
	var v string
	if err := json.Unmarshal([]byte(old.String), &v); err != nil {
		return invalid("bad history entry")
	}
	if classify.PlausibleDate(v, time.Unix(e.now, 0)) {
		return e.setColumn(d, "date", v)
	}
	if err := e.setColumn(d, "date", nil); err != nil {
		return err
	}
	d.bits &^= classify.FieldDate
	// Unread pages outrank a bad date, and a running job sets its own status.
	_, err := e.tx.ExecContext(e.ctx, `UPDATE documents SET status = 'needs_look', step = 'date', reason = 'The date on this document could not be used'
		WHERE id = ? AND status IN ('ready', 'needs_look') AND step <> 'retry' AND held = 0`, d.id)
	return err
}

// follow returns what a recorded value was renamed or merged into, if that
// value is the caller's to choose, else the value as recorded.
func (e *editor) follow(a attributes.Attribute, t nameRef) (nameRef, error) {
	if t.Now == nil {
		return t, nil
	}
	now, err := e.refFor(a.Source().Values, sql.NullInt64{Int64: t.Now.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) || err == nil && now.Name != t.Now.Name {
		return t, nil
	}
	if err != nil {
		return nameRef{}, err
	}
	ok, err := e.pickable(a, t.Now.ID)
	if err != nil || !ok {
		return t, err
	}
	to := *t.Now
	to.Printed = t.Printed
	return to, nil
}

// followList follows each value of a recorded list, unless that would leave the
// document with the values it already has.
func (e *editor) followList(a attributes.Attribute, l ListField, doc int64, list []nameRef) ([]nameRef, error) {
	cur, err := e.list(l, doc)
	if err != nil {
		return nil, err
	}
	out := make([]nameRef, len(list))
	ids := map[int64]bool{}
	for i, t := range list {
		if out[i], err = e.follow(a, t); err != nil {
			return nil, err
		}
		ids[out[i].ID] = true
	}
	if len(ids) == len(cur) && !slices.ContainsFunc(cur, func(t nameRef) bool { return !ids[t.ID] }) {
		return list, nil
	}
	return out, nil
}

// notedRef is a nameRef as the functions below rewrite it: each note also says
// which change made it.
type notedRef struct {
	ID      int64     `json:"id"`
	Name    string    `json:"name"`
	Printed string    `json:"printed,omitempty"`
	Waiting bool      `json:"waiting,omitempty"`
	Now     *notedRef `json:"now,omitempty"`
	ByList  bool      `json:"by_list,omitempty"`
	Batch   string    `json:"batch,omitempty"`
	// Only on the new side: undoing the entry leaves the value on the document.
	Kept   bool     `json:"kept,omitempty"`
	Joined []string `json:"joined,omitempty"`
	Made   bool     `json:"made,omitempty"`
}

// Kept is for a removal undone on docs. A value typed again since has to
// outlast the undo of that typing too, so on each document the first standing
// edit to give the name again is noted, unless what it gave was renamed since.
func Kept(ctx context.Context, tx *sql.Tx, batch string, docs []int64, name string) error {
	ids, err := json.Marshal(docs)
	if err != nil {
		return err
	}
	rs, err := tx.QueryContext(ctx, `SELECT l.document_id, l.id, l.field, l.old, l.new FROM history h
		JOIN history l ON l.document_id = h.document_id AND l.field = h.field AND l.id > h.id AND l.undone_at IS NULL
		WHERE h.batch = ? AND h.document_id IN (SELECT value FROM json_each(?)) ORDER BY l.id`, batch, string(ids))
	if err != nil {
		return err
	}
	defer func() { _ = rs.Close() }()
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return err
	}
	named := func(v notedRef) bool { return db.SameName(v.Name, name) }
	done := map[int64]bool{}
	// Whether a value renamed since was given, by its id and name then: many entries
	// give the same one, and each answer reads every change.
	since := map[nameRef]bool{}
	var changed [][2]any
	for rs.Next() {
		var doc, id int64
		var field string
		var old, new sql.NullString
		if err := rs.Scan(&doc, &id, &field, &old, &new); err != nil {
			return err
		}
		var was, became []notedRef
		// An unreadable entry cannot be undone anyway.
		if done[doc] || old.Valid && json.Unmarshal([]byte(old.String), &was) != nil || json.Unmarshal([]byte(new.String), &became) != nil {
			continue
		}
		i := slices.IndexFunc(became, named)
		if i < 0 || slices.ContainsFunc(was, named) {
			continue
		}
		gave := nameRef{ID: became[i].ID, Name: became[i].Name}
		renamed, known := since[gave]
		if !known {
			a, ok := set.ByKey(attributes.KeyOfHistoryField(field))
			if !ok {
				continue
			}
			l, now := listOf(a), nameRef{ID: gave.ID}
			err := tx.QueryRowContext(ctx, "SELECT name FROM "+l.Table+" WHERE id = ?", now.ID).Scan(&now.Name) //nolint:gosec // tables come from a fixed map
			if err == nil && !db.SameName(now.Name, name) {
				renamed, err = led(ctx, tx, l, gave.Name, now)
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			since[gave] = renamed
		}
		if renamed {
			continue
		}
		done[doc], became[i].Kept = true, true
		out, err := json.Marshal(became)
		if err != nil {
			return err
		}
		changed = append(changed, [2]any{id, string(out)})
	}
	if err := errors.Join(rs.Err(), rs.Close()); err != nil || len(changed) == 0 {
		return err
	}
	rows, err := json.Marshal(changed)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE history SET new = j.value ->> 1 FROM json_each(?) j WHERE history.id = j.value ->> 0`, string(rows))
	return err
}

// Renamed notes on the history entries of field that the value one id and name
// held is now another, leaving what they recorded as it was. It matches on both,
// since ids are reused. The note carries batch, so that Unrenamed can take back
// exactly these.
func Renamed(ctx context.Context, tx *sql.Tx, field, batch string, fromID int64, from string, toID int64, to string) error {
	key, err := refKey(fromID, from)
	if err != nil {
		return err
	}
	change := func(v *notedRef) {
		cur := *v
		if v.Now != nil {
			cur = *v.Now
		}
		if cur.ID == fromID && cur.Name == from {
			// The note it replaces stays inside it.
			v.Now = &notedRef{ID: toID, Name: to, Batch: batch, Now: v.Now}
		}
	}
	return errors.Join(rewriteRefs(ctx, tx, "old", field, key, "", change), rewriteCopies(ctx, tx, field, change))
}

// Unrenamed removes the notes Renamed made under batch.
func Unrenamed(ctx context.Context, tx *sql.Tx, field, batch string) error {
	key, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	change := func(v *notedRef) {
		if v.Now != nil && v.Now.Batch == batch {
			v.Now = v.Now.Now
		}
	}
	return errors.Join(rewriteRefs(ctx, tx, "old", field, `"batch":`+string(key), "", change), rewriteCopies(ctx, tx, field, change))
}

// Revived points what the entries of field say of a value that was made again at
// its new id. Those since batch, which removed it, mean one made under the freed id.
func Revived(ctx context.Context, tx *sql.Tx, field, batch string, wasID int64, name string, id int64) error {
	key, err := refKey(wasID, name)
	if err != nil {
		return err
	}
	move := func(v *notedRef) {
		for ; v != nil; v = v.Now {
			if v.ID == wasID && v.Name == name {
				v.ID = id
			}
		}
	}
	return errors.Join(rewriteRefs(ctx, tx, "old", field, key, batch, move), rewriteRefs(ctx, tx, "new", field, key, batch, move),
		rewriteCopies(ctx, tx, field, move))
}

// refKey is how a reference to the value begins in a history entry.
func refKey(id int64, name string) (string, error) {
	b, err := json.Marshal(notedRef{ID: id, Name: name})
	return strings.TrimSuffix(string(b), "}"), err
}

// changeRefs applies change to the values a history value holds, and reports
// whether that altered it.
func changeRefs(value string, change func(*notedRef)) (string, bool) {
	var v any
	var list []notedRef
	var one notedRef
	if strings.HasPrefix(value, "[") {
		if json.Unmarshal([]byte(value), &list) != nil {
			return "", false // an unreadable entry cannot be undone anyway
		}
		for i := range list {
			change(&list[i])
		}
		v = list
	} else {
		if json.Unmarshal([]byte(value), &one) != nil {
			return "", false
		}
		change(&one)
		v = one
	}
	out, err := json.Marshal(v)
	return string(out), err == nil && string(out) != value
}

// rewriteRefs applies change to every value recorded in one side, old or new, of
// the entries of field where it contains key. Given a batch that left entries, it
// keeps to those and the earlier ones.
func rewriteRefs(ctx context.Context, tx *sql.Tx, side, field, key, batch string, change func(*notedRef)) error {
	rs, err := tx.QueryContext(ctx, "SELECT id, "+side+" FROM history WHERE field = ? AND instr("+side+ //nolint:gosec // side is one of two words
		", ?) > 0 AND id <= COALESCE((SELECT MAX(id) FROM history WHERE batch = ?), id)", field, key, batch)
	if err != nil {
		return err
	}
	defer func() { _ = rs.Close() }()
	var changed [][2]any
	for rs.Next() {
		var id int64
		var old string
		if err := rs.Scan(&id, &old); err != nil {
			return err
		}
		if out, ok := changeRefs(old, change); ok {
			changed = append(changed, [2]any{id, out})
		}
	}
	if err := errors.Join(rs.Err(), rs.Close()); err != nil || len(changed) == 0 {
		return err
	}
	rows, err := json.Marshal(changed)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE history SET "+side+" = j.value ->> 1 FROM json_each(?) j WHERE history.id = j.value ->> 0", string(rows)) //nolint:gosec // side is one of two words
	return err
}

// again finds a value by its stored id when that id still carries the recorded
// name, else by the recorded name: a reused id must not point at some other
// value. A value a list change took off comes back spelt exactly, not as a
// look-alike. A value's other names are not looked at: renames and merges are
// followed by what they noted on the entry, and another name would lead where
// none of them did, or back to the value being undone.
func (e *editor) again(a attributes.Attribute, t nameRef) (nameRef, error) {
	r, err := e.refFor(a.Source().Values, sql.NullInt64{Int64: t.ID, Valid: true})
	if err == nil && r.Name == t.Name {
		return r, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nameRef{}, err
	}
	if t.ByList {
		return e.sameOrNew(a, t.Name)
	}
	table := a.Source().Values
	id, err := db.Named(e.ctx, e.tx, table, t.Name, 0)
	if errors.Is(err, sql.ErrNoRows) {
		return e.sameOrNew(a, t.Name)
	}
	if err != nil {
		return nameRef{}, err
	}
	return e.refFor(table, sql.NullInt64{Int64: id, Valid: true})
}

// sameOrNew finds the value spelt so, capitals aside, or makes it.
func (e *editor) sameOrNew(a attributes.Attribute, name string) (nameRef, error) {
	table := a.Source().Values
	id, err := db.Named(e.ctx, e.tx, table, name, 0)
	if err == nil {
		var out nameRef
		if out, err = e.refFor(table, sql.NullInt64{Int64: id, Valid: true}); err != nil || db.SameName(out.Name, name) {
			return out, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nameRef{}, err
	}
	insert, args := "INSERT INTO "+table+" (name) VALUES (?)", []any{name} //nolint:gosec // table names are fixed
	if added(a) {
		insert, args = "INSERT INTO attribute_values (attribute_id, name) VALUES (?, ?)", []any{a.ID, name}
	}
	r, err := e.tx.ExecContext(e.ctx, insert, args...)
	if err != nil {
		return nameRef{}, err
	}
	id, err = r.LastInsertId()
	return nameRef{ID: id, Name: name}, err
}

// UndoIn is Undo in a transaction already open. It returns the document; the
// caller runs Committed after the commit.
func (s *Store) UndoIn(ctx context.Context, tx *sql.Tx, p authz.Principal, historyID int64) (int64, error) {
	if !p.Has(authz.View) {
		return 0, ErrNotFound
	}
	return s.newEditor(ctx, tx, p, "").undoRow(historyID)
}

// Committed sets to work what the undos of UndoIn or UndoBatchIn left to do.
func (s *Store) Committed() { s.wake() }

// Undo reverses one edit from a document's history and returns the document, or
// the zero response when the caller can no longer see it.
func (s *Store) Undo(ctx context.Context, p authz.Principal, historyID int64) (api.DocumentResponse, error) {
	if !p.Has(authz.View) {
		return api.DocumentResponse{}, ErrNotFound
	}
	var doc, stayed int64
	err := s.db.Write(ctx, func(tx *sql.Tx) (err error) {
		e := s.newEditor(ctx, tx, p, "")
		doc, err = e.undoRow(historyID)
		stayed = e.stayed
		return err
	})
	if err != nil {
		return api.DocumentResponse{}, err
	}
	s.wake()
	out, err := s.Get(ctx, p, doc)
	// The undo may have hidden the document from its caller; it has still applied.
	if errors.Is(err, ErrNotFound) {
		return api.DocumentResponse{}, nil
	}
	out.Stayed = err == nil && stayed == doc
	return out, err
}
