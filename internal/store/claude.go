package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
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
		doc, err = s.newEditor(ctx, tx, p, batch).undoEntry(historyID)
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

// undoEntry is undoRow that records, as a change of Claude's, its undo of what
// it did not do for this person. Its own change just reads as undone.
func (e *editor) undoEntry(hid int64) (int64, error) {
	var doc int64
	var field string
	var own bool
	err := e.tx.QueryRowContext(e.ctx, "SELECT document_id, field, via_claude = 1 AND user_id IS ? FROM history WHERE id = ?", e.p.UserID, hid).Scan(&doc, &field, &own)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if !e.p.ViaClaude || own {
		return e.undoRow(hid)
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
		return doc, e.log(doc, fieldRestored, nil, nil)
	case !known && field != "tags":
		return doc, nil // an acceptance: the document waits for a look again
	}
	is, err := e.held(doc, field)
	if err != nil {
		return 0, err
	}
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
