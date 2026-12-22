package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
)

// Blob returns the stored file of a document p may see, by the rule Get follows,
// without loading the rest of it.
func (s *Store) Blob(ctx context.Context, p authz.Principal, id int64) (sha, mime string, err error) {
	if !p.Has(authz.View) {
		return "", "", ErrNotFound
	}
	for _, which := range []authz.Which{authz.Live, authz.InTrash} {
		if which == authz.InTrash && !canSeeTrash(p) {
			break
		}
		where, args := query.Where(p, query.Filter{Which: which}, "d", query.FacetNone)
		err = s.db.R.QueryRowContext(ctx, "SELECT d.sha256, d.mime FROM documents d WHERE "+where+" AND d.id = ?", append(args, id)...).Scan(&sha, &mime)
		if !errors.Is(err, sql.ErrNoRows) {
			return sha, mime, err
		}
	}
	return "", "", ErrNotFound
}
