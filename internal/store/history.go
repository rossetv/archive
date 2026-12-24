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
	gone        bool // the collection it would return to no longer exists
}

// docLog is a document's history, newest first, with what Undo asks of the
// document.
type docLog struct {
	status, step string
	trashed      sql.NullInt64
	entries      []logged
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func readLog(ctx context.Context, q querier, doc int64) (docLog, error) {
	var d docLog
	if err := q.QueryRowContext(ctx, "SELECT status, step, trashed_at FROM documents WHERE id = ?", doc).Scan(&d.status, &d.step, &d.trashed); err != nil {
		return d, err
	}
	rs, err := q.QueryContext(ctx, `SELECT h.id, h.at, h.field, h.old, h.new, h.via_claude, h.undone_at,
		h.user_id, COALESCE(NULLIF(u.name, ''), u.email, ''),
		h.field = 'collection' AND h.old IS NOT NULL AND NOT EXISTS (SELECT 1 FROM collections c
			WHERE c.id = CASE WHEN json_valid(h.old) THEN json_extract(h.old, '$.id') END)
		FROM history h LEFT JOIN users u ON u.id = h.user_id
		WHERE h.document_id = ? AND h.field <> ? ORDER BY h.at DESC, h.id DESC`, doc, fieldSettled)
	if err != nil {
		return d, err
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var h logged
		if err := rs.Scan(&h.id, &h.at, &h.field, &h.old, &h.new, &h.via, &h.undone, &h.uid, &h.who, &h.gone); err != nil {
			return d, err
		}
		d.entries = append(d.entries, h)
	}
	return d, rs.Err()
}

// refuse is why p may not undo h now, or nil. Undo and the history's can_undo
// both go by it, so that what is offered is what is accepted.
func (d docLog) refuse(p authz.Principal, h logged) error {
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
	_, list := ListFields[h.field]
	// A confirmation kept without what the document was waiting for stays.
	if !trash && !known && !list && (h.field != "confirmed" || !h.old.Valid) {
		return invalid("this entry cannot be undone")
	}
	if !p.Has(perm) {
		return ErrForbidden
	}
	if h.undone.Valid {
		return invalid("already undone")
	}
	// A trashing before the latest one has nothing left to take back.
	if trash && h.at < d.trashed.Int64 || slices.ContainsFunc(d.entries, func(o logged) bool {
		return o.field == h.field && o.id > h.id && !o.undone.Valid
	}) {
		return invalid("a later change replaced this one")
	}
	if h.field == "collection" && h.old.Valid {
		var to nameRef
		if err := json.Unmarshal([]byte(h.old.String), &to); err != nil {
			return invalid("bad history entry")
		}
		if to.ID == 0 || !p.AllCollections && !slices.Contains(p.Collections, to.ID) {
			return invalid("unknown collection")
		}
		if h.gone {
			return invalid("unknown value")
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
	}
	if slices.ContainsFunc(d.entries, func(o logged) bool {
		return o.id > h.id && (o.field == "reread" || o.field == "reclassify" || !o.undone.Valid && slices.Contains(answers, o.field))
	}) {
		return invalid("a later change replaced this one")
	}
	if !canReopen(d.status, d.step) {
		return invalid("this document has moved on since")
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
	which := authz.Live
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
		return 0, invalid("this entry cannot be undone")
	}
	if err := log.refuse(e.p, log.entries[i]); err != nil {
		return 0, err
	}
	old := log.entries[i].old
	switch l, list := ListFields[field]; {
	case field == "confirmed":
		err = e.unconfirm(d, old.String)
	case list:
		if old, err = e.ownList(l, doc, old, log.entries[i].new); err == nil {
			err = e.revert(d, hid, field, old)
		}
	default:
		err = e.revert(d, hid, field, old)
	}
	if err != nil {
		return 0, err
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET undone_at = ? WHERE id = ?", e.now, hid); err != nil {
		return 0, err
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
func (l ListField) kind() string { return strings.TrimSuffix(l.Field, "s") }

// revert puts back the value a change to a field replaced, along with what
// that change settled.
func (e *editor) revert(d *docState, hid int64, field string, old sql.NullString) error {
	set, err := e.setBefore(d.id, field, hid)
	if err != nil {
		return err
	}
	if err := e.restore(d, field, old); err != nil {
		return err
	}
	if !set {
		if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET set_by_person = set_by_person & ~? WHERE id = ?", int64(markOf(field)), d.id); err != nil {
			return err
		}
	}
	return e.reopen(d.id, field, hid)
}

// ReasonProviderDown is why a document waits while its job retries a provider
// that did not answer.
const ReasonProviderDown = "AI provider unavailable, will retry"

// unconfirm puts back to needs-a-look a document a person accepted as it was.
func (e *editor) unconfirm(d *docState, old string) error {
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
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = 'needs_look', step = ?, reason = ?, ai_blocked = ? WHERE id = ?",
		was.Step, was.Reason, was.Blocked, d.id); err != nil {
		return err
	}
	// Set on its own: the change of status above would clear it.
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET doubt = ? WHERE id = ?", was.Doubt, d.id); err != nil {
		return err
	}
	return e.finish(d)
}

// setBefore reports whether field was marked as set by a person before the
// entry, so that undoing it can leave the mark as it was: as the entry recorded
// it, else from the entries before it. Unrecorded, the collection and the Trash
// are reported as set: an upload can choose a collection without a
// history entry, and the Trash has no mark.
func (e *editor) setBefore(doc int64, field string, hid int64) (bool, error) {
	var was sql.NullBool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT was_set FROM history WHERE id = ?", hid).Scan(&was); err != nil || was.Valid {
		return was.Bool, err
	}
	if field == "collection" || field == fieldTrash {
		return true, nil
	}
	var set bool
	// A list change in Settings is an entry too, but chose nothing for the document.
	err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND field = ? AND id < ?
		AND undone_at IS NULL AND (user_id IS NOT NULL OR via_claude = 1) AND instr(coalesce(old, ''), '"by_list":true') = 0)`, doc, field, hid).Scan(&set)
	return set, err
}

// A document that has since only asked for its collection can still be
// reopened: that question comes back once the reopened one is answered.
const reopenable = "(status = 'ready' OR status = 'needs_look' AND step = 'collection')"

// canReopen is reopenable for a document already read.
func canReopen(status, step string) bool {
	return status == "ready" || status == "needs_look" && step == "collection"
}

// reopen puts a document back to needs-a-look when undoing the very entry that
// settled it brings back what was wrong: a missing date or sender, or the value
// the AI doubted.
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
		missing := specs[field].col + " IS NULL"
		if l, ok := ListFields[field]; ok {
			missing = "NOT EXISTS (SELECT 1 FROM " + l.Join + " WHERE document_id = documents.id)"
		}
		_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = 'needs_look', step = ?, reason = ? WHERE id = ? AND "+missing+" AND "+reopenable, //nolint:gosec // names come from fixed maps
			field, "The "+field+" is missing", doc)
		return err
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
	_, err = e.tx.ExecContext(e.ctx, "UPDATE documents SET doubt = 1 WHERE id = ?", doc)
	return err
}

// settleAgain ends the needs-a-look that Claude's undo, the entry hid, brought
// back, now that the value which had settled it is in place again. The doubt of
// a reading made since that value was given stands. A missing date or sender is
// the undo's own doing, so there only a reading after the undo counts.
func (e *editor) settleAgain(doc int64, field string, hid int64) error {
	var yes bool
	if err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM documents d WHERE d.id = ? AND d.status = 'needs_look' AND (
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
	return e.markReady(doc)
}

// restore puts the old value of a history entry back.
func (e *editor) restore(d *docState, field string, old sql.NullString) error {
	switch l, isList := ListFields[field]; {
	case field == fieldTrash:
		return e.untrash(d.id)
	case isList:
		var list []nameRef
		if err := json.Unmarshal([]byte(old.String), &list); err != nil {
			return invalid("bad history entry")
		}
		list, err := e.followList(l, d.id, list)
		if err != nil {
			return err
		}
		out := make([]nameRef, 0, len(list))
		for _, t := range list {
			r, err := e.again(l.Table, t)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(out, func(x nameRef) bool { return x.ID == r.ID }) {
				out = append(out, r)
			}
		}
		if err := e.setList(d, l, out); err != nil {
			return err
		}
	case field == "title" || field == "note":
		var v string
		if err := json.Unmarshal([]byte(old.String), &v); err != nil {
			return invalid("bad history entry")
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
				r, err := e.resolve("collections", api.SetRef{ID: t.ID})
				if err != nil {
					return err
				}
				arg, waiting = r.ID, t.Waiting
			} else {
				to, err := e.follow(specs[field].table, t)
				if err != nil {
					return err
				}
				// Following must not leave the document as it already is.
				if cur := d.ids[field]; cur.Valid && to.ID == cur.Int64 {
					to = t
				}
				r, err := e.again(specs[field].table, to)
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
		WHERE id = ? AND status IN ('ready', 'needs_look') AND step <> 'retry'`, d.id)
	return err
}

// follow returns what a recorded value was renamed or merged into, if that
// value is the caller's to choose, else the value as recorded.
func (e *editor) follow(table string, t nameRef) (nameRef, error) {
	if t.Now == nil {
		return t, nil
	}
	var name string
	err := e.tx.QueryRowContext(e.ctx, "SELECT name FROM "+table+" WHERE id = ?", t.Now.ID).Scan(&name) //nolint:gosec // tables come from a fixed map
	if errors.Is(err, sql.ErrNoRows) || err == nil && name != t.Now.Name {
		return t, nil
	}
	if err != nil {
		return nameRef{}, err
	}
	ok, err := e.pickable(table, t.Now.ID)
	if err != nil || !ok {
		return t, err
	}
	return *t.Now, nil
}

// followList follows each value of a recorded list, unless that would leave the
// document with the values it already has.
func (e *editor) followList(l ListField, doc int64, list []nameRef) ([]nameRef, error) {
	cur, err := e.list(l, doc)
	if err != nil {
		return nil, err
	}
	out := make([]nameRef, len(list))
	ids := map[int64]bool{}
	for i, t := range list {
		if out[i], err = e.follow(l.Table, t); err != nil {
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
	Waiting bool      `json:"waiting,omitempty"`
	Now     *notedRef `json:"now,omitempty"`
	ByList  bool      `json:"by_list,omitempty"`
	Batch   string    `json:"batch,omitempty"`
	// Only on the new side: undoing the entry leaves the value on the document.
	Kept bool `json:"kept,omitempty"`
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
		if done[doc] || json.Unmarshal([]byte(old.String), &was) != nil || json.Unmarshal([]byte(new.String), &became) != nil {
			continue
		}
		i := slices.IndexFunc(became, named)
		if i < 0 || slices.ContainsFunc(was, named) {
			continue
		}
		gave := nameRef{ID: became[i].ID, Name: became[i].Name}
		renamed, known := since[gave]
		if !known {
			l, now := ListFields[field], nameRef{ID: gave.ID}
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
	return rewriteRefs(ctx, tx, "old", field, key, "", func(v *notedRef) {
		cur := *v
		if v.Now != nil {
			cur = *v.Now
		}
		if cur.ID == fromID && cur.Name == from {
			// The note it replaces stays inside it.
			v.Now = &notedRef{ID: toID, Name: to, Batch: batch, Now: v.Now}
		}
	})
}

// Unrenamed removes the notes Renamed made under batch.
func Unrenamed(ctx context.Context, tx *sql.Tx, field, batch string) error {
	key, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	return rewriteRefs(ctx, tx, "old", field, `"batch":`+string(key), "", func(v *notedRef) {
		if v.Now != nil && v.Now.Batch == batch {
			v.Now = v.Now.Now
		}
	})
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
	return errors.Join(rewriteRefs(ctx, tx, "old", field, key, batch, move), rewriteRefs(ctx, tx, "new", field, key, batch, move))
}

// refKey is how a reference to the value begins in a history entry.
func refKey(id int64, name string) (string, error) {
	b, err := json.Marshal(notedRef{ID: id, Name: name})
	return strings.TrimSuffix(string(b), "}"), err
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
		var v any
		var list []notedRef
		var one notedRef
		if _, ok := ListFields[field]; ok {
			if err := json.Unmarshal([]byte(old), &list); err != nil {
				continue // an unreadable entry cannot be undone anyway
			}
			for i := range list {
				change(&list[i])
			}
			v = list
		} else {
			if err := json.Unmarshal([]byte(old), &one); err != nil {
				continue
			}
			change(&one)
			v = one
		}
		out, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if string(out) != old {
			changed = append(changed, [2]any{id, string(out)})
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
// name, else by the recorded name as an edit would: a reused id must not point
// at some other value. A value a list change took off comes back spelt exactly,
// not as a look-alike.
func (e *editor) again(table string, t nameRef) (nameRef, error) {
	var name string
	err := e.tx.QueryRowContext(e.ctx, "SELECT name FROM "+table+" WHERE id = ?", t.ID).Scan(&name) //nolint:gosec // tables come from a fixed map
	if err == nil && name == t.Name {
		return nameRef{ID: t.ID, Name: name}, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nameRef{}, err
	}
	if t.ByList {
		return e.sameOrNew(table, t.Name)
	}
	return e.upsert(table, t.Name)
}

// sameOrNew finds the value spelt so, capitals aside, or makes it.
func (e *editor) sameOrNew(table, name string) (nameRef, error) {
	id, err := db.Named(e.ctx, e.tx, table, name, 0)
	if err == nil {
		var out nameRef
		if out, err = e.refFor(table, sql.NullInt64{Int64: id, Valid: true}); err != nil || db.SameName(out.Name, name) {
			return out, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nameRef{}, err
	}
	r, err := e.tx.ExecContext(e.ctx, "INSERT INTO "+table+" (name) VALUES (?)", name) //nolint:gosec // tables come from a fixed map
	if err != nil {
		return nameRef{}, err
	}
	id, err = r.LastInsertId()
	return nameRef{ID: id, Name: name}, err
}

// Undo reverses one edit from a document's history and returns the document, or
// the zero response when the caller can no longer see it.
func (s *Store) Undo(ctx context.Context, p authz.Principal, historyID int64) (api.DocumentResponse, error) {
	if !p.Has(authz.View) {
		return api.DocumentResponse{}, ErrNotFound
	}
	var doc int64
	err := s.db.Write(ctx, func(tx *sql.Tx) (err error) {
		doc, err = s.newEditor(ctx, tx, p, "").undoRow(historyID)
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
	return out, err
}
