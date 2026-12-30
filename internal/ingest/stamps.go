package ingest

import (
	"context"
	"log/slog"

	"github.com/rossetv/archive/internal/stamps"
)

// FillStamps gives every stored PDF without a current second hash one, oldest
// first. What a stop leaves is done at the next call.
func (s *Service) FillStamps(ctx context.Context) {
	if err := s.fillStamps(ctx); err != nil && ctx.Err() == nil {
		slog.Error("ingest: could not fill in the second hashes", "err", err)
	}
}

func (s *Service) fillStamps(ctx context.Context) error {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, sha256 FROM documents
		WHERE mime = 'application/pdf' AND (stamp_sha IS NULL OR substr(stamp_sha, 1, length(?1)) <> ?1)
		ORDER BY created_at, id`, stamps.None)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	type due struct {
		id  int64
		sha string
	}
	var all []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.sha); err != nil {
			return err
		}
		all = append(all, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range all {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := s.DB.W.ExecContext(ctx, `UPDATE documents SET stamp_sha = ? WHERE id = ?`, s.stamp(d.sha), d.id); err != nil {
			return err
		}
	}
	return nil
}

// stamp is the second hash of a stored PDF, or stamps.None where it cannot be had.
func (s *Service) stamp(sha string) string {
	sum, err := func() (string, error) {
		f, err := s.Files.Open(sha)
		if err != nil {
			return stamps.None, err
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return stamps.None, err
		}
		return stamps.Hash(f, info.Size())
	}()
	if err != nil {
		slog.Warn("ingest: could not read a file for its second hash", "sha256", sha, "err", err)
	}
	return sum
}
