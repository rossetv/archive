package ingest

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/rossetv/archive/internal/stamps"
)

// hashing is held by whoever hashes a file: a small one can be built to take
// hundreds of megabytes of memory, which many at once would use up.
var hashing = make(chan struct{}, 1)

// FillStamps gives every stored PDF without a current second hash one, oldest
// first. What a stop or a file that cannot be read leaves is done at the next call.
func (s *Service) FillStamps(ctx context.Context) {
	if err := s.fillStamps(ctx); err != nil && ctx.Err() == nil {
		slog.Error("ingest: could not fill in the second hashes", "err", err)
	}
}

func (s *Service) fillStamps(ctx context.Context) error {
	// A dropped scan's row holds its hash too, which can be old where the paper's own is not.
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, sha256 FROM documents d
		WHERE mime = 'application/pdf' AND (stamp_sha IS NULL OR substr(stamp_sha, 1, length(?1)) <> ?1
			OR EXISTS (SELECT 1 FROM dropped_scans s WHERE s.dropped_id = d.id AND s.sha256 = d.sha256
				AND substr(s.stamp_sha, 1, length(?1)) <> ?1))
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
		sum := s.Stamp(ctx, d.sha)
		if sum == "" {
			continue
		}
		err := s.DB.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE documents SET stamp_sha = ? WHERE id = ?`, sum, d.id); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE dropped_scans SET stamp_sha = NULLIF(?, ?) WHERE dropped_id = ? AND sha256 = ?`,
				sum, stamps.None, d.id, d.sha)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Stamp is the second hash of a stored PDF, stamps.None where it can have none,
// or empty where the file could not be read or ctx ended while others were
// hashed, so that a later start tries again.
func (s *Service) Stamp(ctx context.Context, sha string) string {
	select {
	case hashing <- struct{}{}:
	default:
		select {
		case hashing <- struct{}{}:
		case <-ctx.Done():
			return ""
		}
	}
	defer func() { <-hashing }()
	sum, err := s.readStamp(sha)
	if err == nil {
		return sum
	}
	slog.Warn("ingest: could not read a file for its second hash", "sha256", sha, "err", err)
	if errors.Is(err, fs.ErrNotExist) && s.filesThere(sha) {
		return stamps.None
	}
	return ""
}

func (s *Service) readStamp(sha string) (string, error) {
	f, err := s.Files.Open(sha)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	return stamps.Hash(f, info.Size())
}

// filesThere tells a missing file from a disk that is not mounted, on which the
// folder of all files is missing too.
func (s *Service) filesThere(sha string) bool {
	path, err := s.Files.Path(sha)
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Dir(filepath.Dir(path)))
	return err == nil
}
