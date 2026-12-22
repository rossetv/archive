package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// fieldTrash is the history field of a bulk move to the Trash.
const fieldTrash = "trash"

// undoRow reverses one history entry and returns its document. It refuses an
// entry already undone, one a later live change to the same field replaced,
// and one whose value can no longer be restored.
func (e *editor) undoRow(hid int64) (int64, error) {
	var (
		doc         int64
		field       string
		oldV, newV  sql.NullString
		undone      sql.NullInt64
		which, perm = authz.Live, authz.Edit
	)
	err := e.tx.QueryRowContext(e.ctx, "SELECT document_id, field, old, new, undone_at FROM history WHERE id = ?", hid).
		Scan(&doc, &field, &oldV, &newV, &undone)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if field == fieldTrash {
		which, perm = authz.InTrash, authz.Restore
	}
	// Scope comes first: an entry of a document out of scope answers like a missing one.
	d, err := e.load(doc, which)
	if err != nil {
		return 0, err
	}
	_, known := specs[field]
	if field != fieldTrash && !known && field != "tags" {
		return 0, invalid("this entry cannot be undone")
	}
	if !e.p.Has(perm) {
		return 0, ErrForbidden
	}
	if undone.Valid {
		return 0, invalid("already undone")
	}
	var later int
	if err := e.tx.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM history WHERE document_id = ? AND field = ? AND id > ? AND undone_at IS NULL`,
		doc, field, hid).Scan(&later); err != nil {
		return 0, err
	}
	if later > 0 {
		return 0, invalid("a later change replaced this one")
	}
	if err := e.restore(d, field, oldV); err != nil {
		return 0, err
	}
	if err := e.reopen(doc, field, hid); err != nil {
		return 0, err
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET undone_at = ? WHERE id = ?", e.now, hid); err != nil {
		return 0, err
	}
	return doc, nil
}

// reopen puts a document back to needs-a-look when undoing the very entry that
// settled it brings back what was wrong: a missing date or sender, or the value
// the AI doubted.
func (e *editor) reopen(doc int64, field string, hid int64) error {
	var doubt sql.NullString
	err := e.tx.QueryRowContext(e.ctx, "SELECT old FROM history WHERE document_id = ? AND field = ? AND new = ?", doc, fieldSettled, hid).Scan(&doubt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !doubt.Valid {
		col := specs[field].col
		_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = 'needs_look', step = ?, reason = ? WHERE id = ? AND "+col+" IS NULL AND status = 'ready'", //nolint:gosec // columns come from a fixed map
			field, "The "+field+" is missing", doc)
		return err
	}
	var reason string
	if err := json.Unmarshal([]byte(doubt.String), &reason); err != nil {
		return invalid("bad history entry")
	}
	// A later reading judged the document again, and its verdict stands.
	res, err := e.tx.ExecContext(e.ctx, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = ? WHERE id = ? AND status = 'ready'
		AND NOT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND field IN ('reread', 'reclassify') AND id > ?)`, reason, doc, doc, hid)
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

// restore puts the old value of a history entry back.
func (e *editor) restore(d *docState, field string, old sql.NullString) error {
	switch field {
	case fieldTrash:
		return e.untrash(d.id)
	case "tags":
		var list []nameRef
		if err := json.Unmarshal([]byte(old.String), &list); err != nil {
			return invalid("bad history entry")
		}
		out := make([]nameRef, 0, len(list))
		for _, t := range list {
			r, err := e.again("tags", t)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(out, func(x nameRef) bool { return x.ID == r.ID }) {
				out = append(out, r)
			}
		}
		if err := e.setTags(d, out); err != nil {
			return err
		}
	case "title", "note":
		var v string
		if err := json.Unmarshal([]byte(old.String), &v); err != nil {
			return invalid("bad history entry")
		}
		if err := e.setColumn(d, field, v); err != nil {
			return err
		}
	case "date":
		var arg any
		if old.Valid {
			var v string
			if err := json.Unmarshal([]byte(old.String), &v); err != nil {
				return invalid("bad history entry")
			}
			arg = v
		}
		if err := e.setColumn(d, field, arg); err != nil {
			return err
		}
	default:
		var arg any
		if old.Valid {
			var t nameRef
			if err := json.Unmarshal([]byte(old.String), &t); err != nil {
				return invalid("bad history entry")
			}
			if field == "collection" {
				if !e.canSeeCollection(t.ID) {
					return invalid("unknown collection")
				}
				r, err := e.resolve("collections", api.SetRef{ID: t.ID})
				if err != nil {
					return err
				}
				arg = r.ID
			} else {
				r, err := e.again(specs[field].table, t)
				if err != nil {
					return err
				}
				arg = r.ID
			}
		}
		if err := e.setColumn(d, field, arg); err != nil {
			return err
		}
	}
	return e.finish(d)
}

// again finds a value by its stored id when that id still carries the recorded
// name, else by the recorded name as an edit would: a reused id must not point
// at some other value.
func (e *editor) again(table string, t nameRef) (nameRef, error) {
	var name string
	err := e.tx.QueryRowContext(e.ctx, "SELECT name FROM "+table+" WHERE id = ?", t.ID).Scan(&name) //nolint:gosec // tables come from a fixed map
	if err == nil && name == t.Name {
		return nameRef{ID: t.ID, Name: name}, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nameRef{}, err
	}
	return e.upsert(table, t.Name)
}

// Undo reverses one edit from a document's history and returns the document.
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
	return s.Get(ctx, p, doc)
}
