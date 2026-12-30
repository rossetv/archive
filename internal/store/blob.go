package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/rossetv/archive/internal/authz"
)

// Blob returns the stored file of a document p may see, by the rule Get follows,
// without loading the rest of it.
func (s *Store) Blob(ctx context.Context, p authz.Principal, id int64) (sha, mime string, err error) {
	if !p.Has(authz.View) {
		return "", "", ErrNotFound
	}
	where, args := visible(p)
	//nolint:gosec // the condition is built by authz.Visible
	err = s.db.R.QueryRowContext(ctx, "SELECT d.sha256, d.mime FROM documents d WHERE "+where+" AND d.id = ?", append(args, id)...).Scan(&sha, &mime)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return sha, mime, err
}
