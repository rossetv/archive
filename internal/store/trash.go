package store

import (
	"context"
	"database/sql"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/search"
)

// moveToTrash trashes one live document p may see, as the caller's own act.
func (e *editor) moveToTrash(id int64) error {
	if _, err := e.load(id, authz.Live); err != nil {
		return err
	}
	var by any
	if e.p.UserID != 0 {
		by = e.p.UserID
	}
	_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET trashed_at = ?, trashed_by = ?, trashed_via_claude = ?, updated_at = ? WHERE id = ?",
		e.now, by, e.p.ViaClaude, e.now, id)
	return err
}

// MoveToTrash puts a live document in the Trash; Restore brings it back.
func (s *Store) MoveToTrash(ctx context.Context, p authz.Principal, id int64) error {
	if err := need(p, authz.Trash); err != nil {
		return err
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error { return s.newEditor(ctx, tx, p, "").moveToTrash(id) })
}

// untrash takes a document out of the Trash, makes the jobs that waited for
// that due and uses up its history's record of the trashing, so that undoing
// that cannot reverse a later one.
func (e *editor) untrash(id int64) error {
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET trashed_at = NULL, trashed_by = NULL, trashed_via_claude = 0, updated_at = ? WHERE id = ?",
		e.now, id); err != nil {
		return err
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET undone_at = ? WHERE document_id = ? AND field = ? AND undone_at IS NULL",
		e.now, id, fieldTrash); err != nil {
		return err
	}
	return jobs.Unpark(e.ctx, e.tx, id)
}

func (s *Store) wake() {
	if s.Wake != nil {
		s.Wake()
	}
}

// Restore takes a document out of the Trash.
func (s *Store) Restore(ctx context.Context, p authz.Principal, id int64) error {
	if err := need(p, authz.Restore); err != nil {
		return err
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		e := s.newEditor(ctx, tx, p, "")
		d, err := e.load(id, authz.InTrash)
		if err != nil {
			return err
		}
		return e.restore(d, fieldTrash, sql.NullString{})
	})
	if err == nil {
		s.wake()
	}
	return err
}

// deleteForever removes a trashed document and its search rows and
// embeddings. Its blobs stay for the orphan sweep.
func (e *editor) deleteForever(id int64) error {
	if _, err := e.load(id, authz.InTrash); err != nil {
		return err
	}
	if err := search.Remove(e.ctx, e.tx, id); err != nil {
		return err
	}
	_, err := e.tx.ExecContext(e.ctx, "DELETE FROM documents WHERE id = ?", id)
	return err
}

// DeleteForever deletes a trashed document for good. stepUp says the caller
// verified and consumed a step-up grant for delete_forever:<id>.
func (s *Store) DeleteForever(ctx context.Context, p authz.Principal, id int64, stepUp bool) error {
	if err := need(p, authz.EmptyTrash); err != nil {
		return err
	}
	if p.ViaClaude || !stepUp {
		return ErrForbidden
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error { return s.newEditor(ctx, tx, p, "").deleteForever(id) })
}

// EmptyTrash deletes for good every trashed document p may see and returns
// how many. stepUp says the caller verified and consumed a step-up grant for
// empty_trash.
func (s *Store) EmptyTrash(ctx context.Context, p authz.Principal, stepUp bool) (int, error) {
	if err := need(p, authz.EmptyTrash); err != nil {
		return 0, err
	}
	if p.ViaClaude || !stepUp {
		return 0, ErrForbidden
	}
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		vis, args := authz.Visible(p, "d", authz.InTrash)
		//nolint:gosec // vis is built by authz.Visible
		rs, err := tx.QueryContext(ctx, "SELECT d.id FROM documents d WHERE "+vis+" ORDER BY d.id", args...)
		if err != nil {
			return err
		}
		var ids []int64
		for rs.Next() {
			var id int64
			if err := rs.Scan(&id); err != nil {
				_ = rs.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rs.Close(); err != nil {
			return err
		}
		e := s.newEditor(ctx, tx, p, "")
		for _, id := range ids {
			if err := e.deleteForever(id); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}
