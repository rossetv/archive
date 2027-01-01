package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// DroppedScan reports whether id is a paper of p's own that Archive put in the
// Trash keeping another scan, and then that scan, 0 where p may not see it. It
// serves whoever added the paper and can't see the Trash.
func (s *Store) DroppedScan(ctx context.Context, p authz.Principal, id int64) (api.KeptScan, error) {
	var none api.KeptScan
	if !p.Has(authz.View) {
		return none, nil
	}
	var m trashMarks
	err := s.db.R.QueryRowContext(ctx, "SELECT "+trashColumns+" FROM documents d"+trashJoins+
		" WHERE d.id = ? AND d.owner_id = ? AND d.trashed_at IS NOT NULL", id, p.UserID).Scan(m.dest()...)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !m.byArchive {
		return none, nil
	}
	if err != nil {
		return none, err
	}
	kept, err := s.keptScan(ctx, p, id)
	return api.KeptScan{Dropped: true, Kept: kept}, err
}
