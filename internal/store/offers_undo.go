package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/authz"
)

// OffersUndo reports whether a document's history would offer p the undo of any
// of these entries. The caller keeps to entries of documents p may see.
func (s *Store) OffersUndo(ctx context.Context, p authz.Principal, entries []int64) (bool, error) {
	for _, id := range entries {
		var doc int64
		err := s.db.R.QueryRowContext(ctx, "SELECT document_id FROM history WHERE id = ?", id).Scan(&doc)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, err
		}
		log, err := readLog(ctx, s.db.R, doc)
		if err != nil {
			return false, err
		}
		i := slices.IndexFunc(log.entries, func(h logged) bool { return h.id == id })
		if i >= 0 && log.refuse(p, log.entries[i]) == nil {
			return true, nil
		}
	}
	return false, nil
}
