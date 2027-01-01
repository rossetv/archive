package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

// DroppedScan names the scan Archive kept in place of id, a paper of p's own that
// it put in the Trash, and nothing where there is none that p may see. It serves
// whoever added the paper and can't see the Trash.
func (s *Store) DroppedScan(ctx context.Context, p authz.Principal, id int64) (api.KeptScan, error) {
	var none api.KeptScan
	if !p.Has(authz.View) {
		return none, nil
	}
	var own bool
	if err := s.db.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM documents WHERE id = ? AND owner_id = ?)", id, p.UserID).Scan(&own); err != nil || !own {
		return none, err
	}
	_, kept, err := DroppedByArchive(ctx, s.db, p, id)
	return api.KeptScan{Kept: kept}, err
}

// DroppedByArchive reports whether id is in the Trash because Archive kept
// another scan of it, and names that scan, 0 where p may not see it.
func DroppedByArchive(ctx context.Context, d *db.DB, p authz.Principal, id int64) (dropped bool, kept int64, err error) {
	var m trashMarks
	err = d.R.QueryRowContext(ctx, "SELECT "+trashColumns+" FROM documents d"+trashJoins+
		" WHERE d.id = ? AND d.trashed_at IS NOT NULL", id).Scan(m.dest()...)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !m.byArchive {
		return false, 0, nil
	}
	if err != nil || !p.Has(authz.View) {
		return err == nil, 0, err
	}
	kept, err = (&Store{db: d}).keptScan(ctx, p, id)
	return true, kept, err
}
