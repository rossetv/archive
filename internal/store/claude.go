package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
)

// fieldRestored is the history of a document taken out of the Trash. It has no
// undo: moving the document to the Trash again is one.
const fieldRestored = "restored"

// RestoreRecorded is Restore that also writes the history entry by which what
// Claude restored is shown and counted.
func (s *Store) RestoreRecorded(ctx context.Context, p authz.Principal, id int64) error {
	if err := need(p, authz.Restore); err != nil {
		return err
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		e := s.newEditor(ctx, tx, p, "")
		d, err := e.load(id, authz.InTrash)
		if err != nil {
			return err
		}
		if err := e.restore(d, fieldTrash, sql.NullString{}); err != nil {
			return err
		}
		return e.log(id, fieldRestored, nil, nil)
	})
	if err == nil {
		s.wake()
	}
	return err
}

// EditAsOne is Edit with every entry it writes under one batch, so that the
// call reads and is undone as one change. It returns that batch.
func (s *Store) EditAsOne(ctx context.Context, p authz.Principal, id int64, r api.PatchRequest) (api.DocumentResponse, string, error) {
	if err := need(p, authz.Edit); err != nil {
		return api.DocumentResponse{}, "", err
	}
	batch := NewBatch()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := s.newEditor(ctx, tx, p, batch).edit(id, r)
		return err
	})
	if err != nil {
		return api.DocumentResponse{}, "", err
	}
	d, err := s.Get(ctx, p, id)
	return d, batch, err
}

// UndoAsOne is Undo that returns the batch under which the undo of what someone
// else did is recorded when Claude makes it.
func (s *Store) UndoAsOne(ctx context.Context, p authz.Principal, historyID int64) (api.DocumentResponse, string, error) {
	if !p.Has(authz.View) {
		return api.DocumentResponse{}, "", ErrNotFound
	}
	var doc int64
	batch := NewBatch()
	err := s.db.Write(ctx, func(tx *sql.Tx) (err error) {
		e := s.newEditor(ctx, tx, p, batch)
		record, err := e.records([]int64{historyID})
		if err != nil {
			return err
		}
		doc, err = e.undoEntry(historyID, record)
		return err
	})
	if err != nil {
		return api.DocumentResponse{}, "", err
	}
	s.wake()
	out, err := s.Get(ctx, p, doc)
	// The undo may have hidden the document from its caller; it has still applied.
	if errors.Is(err, ErrNotFound) {
		return api.DocumentResponse{}, batch, nil
	}
	return out, batch, err
}

// takenBackFree is how long Claude may take its own trashing back freely.
const takenBackFree = 24 * time.Hour

// ReadByOthers reports whether someone other than p can view the collection's documents.
func (s *Store) ReadByOthers(ctx context.Context, p authz.Principal, collection int64) (bool, error) {
	return readByOthers(ctx, s.db.R, p, collection)
}

func readByOthers(ctx context.Context, q querier, p authz.Principal, collection int64) (yes bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users u WHERE u.id <> ? AND u.disabled = 0
		AND EXISTS (SELECT 1 FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = u.id AND g.perms & ? <> 0)
		AND EXISTS (SELECT 1 FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = u.id
			AND (g.all_collections OR EXISTS (SELECT 1 FROM group_collections c WHERE c.group_id = g.id AND c.collection_id = ?))))`,
		p.UserID, int64(authz.View), collection).Scan(&yes)
	return yes, err
}

// SharesAgain reports whether undoing an entry of Claude's own for p counts as
// a move that shares: it brings the document where others read, and is not the
// taking back of a trashing of the last day with nobody's access changed since.
func (s *Store) SharesAgain(ctx context.Context, p authz.Principal, historyID int64) (bool, error) {
	return sharesAgain(ctx, s.db.R, p, historyID, s.Now())
}

func sharesAgain(ctx context.Context, q querier, p authz.Principal, historyID int64, now time.Time) (bool, error) {
	var field string
	var at, to int64
	var changed, there bool
	// The access log does not say which collections a change opened, so any counts.
	err := q.QueryRowContext(ctx, `SELECT h.field, h.at, EXISTS (SELECT 1 FROM security_log l WHERE l.at >= h.at AND l.kind = ?),
		CASE h.field WHEN 'collection' THEN COALESCE(h.old ->> 'id', 0) ELSE d.collection_id END,
		h.field = 'collection' AND d.collection_id IS h.old ->> 'id' AND d.awaiting_rules = 0
		FROM history h JOIN documents d ON d.id = h.document_id WHERE h.id = ? AND h.field IN ('trash', 'collection')`, seclog.UserChanged, historyID).
		Scan(&field, &at, &changed, &to, &there)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if there || field == fieldTrash && !changed && now.Sub(time.Unix(at, 0)) < takenBackFree {
		return false, nil
	}
	return readByOthers(ctx, q, p, to)
}

// records reports whether the undo of these entries, which are one change, is
// written down as a change of Claude's: when it did not make them for this
// person, or when a document then arrives where others read. Any other undo of
// its own just reads as undone.
func (e *editor) records(entries []int64) (bool, error) {
	if !e.p.ViaClaude {
		return false, nil
	}
	for _, hid := range entries {
		var own bool
		err := e.tx.QueryRowContext(e.ctx, "SELECT via_claude = 1 AND user_id IS ? FROM history WHERE id = ?", e.p.UserID, hid).Scan(&own)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil || !own {
			return err == nil, err
		}
		if yes, err := sharesAgain(e.ctx, e.tx, e.p, hid, time.Unix(e.now, 0)); err != nil || yes {
			return yes, err
		}
	}
	return false, nil
}

// undoEntry is undoRow that also writes the undo down where record is set.
func (e *editor) undoEntry(hid int64, record bool) (int64, error) {
	if !record {
		return e.undoRow(hid)
	}
	var doc int64
	var field string
	err := e.tx.QueryRowContext(e.ctx, "SELECT document_id, field FROM history WHERE id = ?", hid).Scan(&doc, &field)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	was, err := e.held(doc, field)
	if err != nil {
		return 0, err
	}
	marked, err := e.marked(doc, field)
	if err != nil {
		return 0, err
	}
	if _, err := e.undoRow(hid); err != nil {
		return 0, err
	}
	switch _, known := specs[field]; {
	case field == fieldTrash:
		e.recorded = true
		return doc, e.log(doc, fieldRestored, nil, nil)
	case !known && field != "tags":
		return doc, nil // an acceptance: the document waits for a look again
	}
	is, err := e.held(doc, field)
	if err != nil {
		return 0, err
	}
	e.recorded = true
	return doc, e.logMarked(doc, field, was, is, sql.NullBool{Bool: marked, Valid: true})
}

// held is what the document has in a field, as a history entry records it.
func (e *editor) held(doc int64, field string) (any, error) {
	sp, known := specs[field]
	switch {
	case field == "tags":
		list, err := e.tags(doc)
		return tagsJSON(list), err
	case !known:
		return nil, nil
	case sp.table == "":
		var v sql.NullString
		err := e.tx.QueryRowContext(e.ctx, "SELECT "+sp.col+" FROM documents WHERE id = ?", doc).Scan(&v) //nolint:gosec // columns come from a fixed map
		if err != nil || !v.Valid {
			return nil, err
		}
		return jsonString(v.String), nil
	}
	var id sql.NullInt64
	var waiting bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT "+sp.col+", awaiting_rules FROM documents WHERE id = ?", doc).Scan(&id, &waiting); err != nil { //nolint:gosec // columns come from a fixed map
		return nil, err
	}
	ref, err := e.refFor(sp.table, id)
	ref.Waiting = waiting && field == "collection"
	return ref.json(), err
}
