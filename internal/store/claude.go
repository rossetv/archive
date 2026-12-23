package store

import (
	"context"
	"database/sql"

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
