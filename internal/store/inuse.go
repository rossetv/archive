package store

import (
	"context"
	"database/sql"
)

// FileInUse reports whether a document or a held message still has the file.
func FileInUse(ctx context.Context, q *sql.DB, sha string) (bool, error) {
	var in bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE sha256 = ?)
		OR EXISTS (SELECT 1 FROM held_mail WHERE blob_sha256 = ?)`, sha, sha).Scan(&in)
	return in, err
}
