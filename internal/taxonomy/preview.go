package taxonomy

import (
	"context"
	"database/sql"
	"errors"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
)

// Preview is what a merge or a delete would do. Into is empty for a delete.
type Preview struct {
	From, Into string
	Documents  int
}

// Preview reports, without changing anything, what merging from into into (0
// for a delete) would do, and refuses what the change itself would refuse.
func (s *Service) Preview(ctx context.Context, p authz.Principal, kind string, from, into int64) (Preview, error) {
	var out Preview
	err := s.preview(ctx, p, kind, func(tx *sql.Tx, k kindInfo) (err error) {
		if out.From, err = valueName(ctx, tx, k, from); err != nil {
			return err
		}
		if into != 0 {
			if out.Into, err = valueName(ctx, tx, k, into); err != nil {
				return err
			}
			if err := checkReach(ctx, tx, p, k, into); err != nil {
				return err
			}
		}
		if err := checkReach(ctx, tx, p, k, from); err != nil {
			return err
		}
		docs, err := affected(ctx, tx, k, from)
		out.Documents = len(docs)
		return err
	})
	return out, err
}

// PreviewRename is Preview for a rename, and reports whether it merges: the
// name is then another value's, given as Into.
func (s *Service) PreviewRename(ctx context.Context, p authz.Principal, kind string, id int64, written string) (out Preview, merges bool, err error) {
	name, err := cleanName(written)
	if err != nil {
		return out, false, err
	}
	err = s.preview(ctx, p, kind, func(tx *sql.Tx, k kindInfo) (err error) {
		if out.From, err = valueName(ctx, tx, k, id); err != nil {
			return err
		}
		if err := checkReach(ctx, tx, p, k, id); err != nil {
			return err
		}
		if written == out.From {
			return nil
		}
		other, err := asWritten(ctx, tx, k, written, id)
		if errors.Is(err, sql.ErrNoRows) {
			other, err = db.Named(ctx, tx, k.table, name, id)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		merges = true
		if out.Into, err = valueName(ctx, tx, k, other); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM ("+usage(k, "1")+") WHERE vid = ?)", other).Scan(&used); err != nil { //nolint:gosec // table names come from a fixed map
			return err
		}
		if used {
			if err := checkReach(ctx, tx, p, k, other); errors.Is(err, store.ErrNotFound) {
				return ErrNameUnusable
			} else if err != nil {
				return err
			}
		}
		docs, err := affected(ctx, tx, k, id)
		out.Documents = len(docs)
		return err
	})
	return out, merges, err
}

func (s *Service) preview(ctx context.Context, p authz.Principal, kind string, read func(*sql.Tx, kindInfo) error) error {
	k, err := lookup(kind)
	if err != nil {
		return err
	}
	if !p.Admin() {
		return ErrForbidden
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error { return read(tx, k) })
}
