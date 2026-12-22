package store

import (
	"context"
	"database/sql"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// Confirm settles a document waiting for a person by accepting it as it is.
// One that was never read is refused: there is nothing to accept.
func (s *Store) Confirm(ctx context.Context, p authz.Principal, id int64) (api.DocumentResponse, error) {
	if err := need(p, authz.Edit); err != nil {
		return api.DocumentResponse{}, err
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		e := s.newEditor(ctx, tx, p, "")
		d, err := e.load(id, authz.Live)
		if err != nil {
			return err
		}
		if d.status != "needs_look" {
			return invalid("this document does not need a look")
		}
		var hasText bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pages WHERE document_id = ? AND TRIM(text) <> '')", id).Scan(&hasText); err != nil {
			return err
		}
		if !hasText {
			return invalid("this document has no text yet, so read it again instead")
		}
		if err := e.markReady(id); err != nil {
			return err
		}
		if err := e.log(id, "confirmed", nil, nil); err != nil {
			return err
		}
		return e.finish(d)
	})
	if err != nil {
		return api.DocumentResponse{}, err
	}
	return s.Get(ctx, p, id)
}
