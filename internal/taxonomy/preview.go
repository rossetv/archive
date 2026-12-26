package taxonomy

import (
	"context"
	"database/sql"
	"errors"
	"strings"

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
	err := s.preview(ctx, p, kind, func(tx *sql.Tx, k kindInfo, known map[int64]store.Account) (err error) {
		if out.From, err = s.shown(ctx, tx, k, known, from); err != nil {
			return err
		}
		if into != 0 {
			if out.Into, err = s.shown(ctx, tx, k, known, into); err != nil {
				return err
			}
			if err := checkReach(ctx, tx, p, k, into); err != nil {
				return err
			}
		}
		if err := checkReach(ctx, tx, p, k, from); err != nil {
			return err
		}
		out.Documents, err = countSeen(ctx, tx, p, k, from)
		return err
	})
	return out, err
}

// PreviewRename is Preview for a rename, and reports whether it merges: the
// name is then another value's, given as Into.
func (s *Service) PreviewRename(ctx context.Context, p authz.Principal, kind string, id int64, written string) (out Preview, merges bool, err error) {
	name, nameErr := cleanName(written)
	err = s.preview(ctx, p, kind, func(tx *sql.Tx, k kindInfo, known map[int64]store.Account) (err error) {
		// Only an account may be left without a name of its own.
		if nameErr != nil && (!k.account() || strings.TrimSpace(written) != "") {
			return nameErr
		}
		if out.From, err = s.shown(ctx, tx, k, known, id); err != nil {
			return err
		}
		if err := checkReach(ctx, tx, p, k, id); err != nil {
			return err
		}
		if k.account() || written == out.From {
			return nil
		}
		other, err := asWritten(ctx, tx, k, written, id)
		if errors.Is(err, sql.ErrNoRows) {
			other, err = db.Named(ctx, tx, k.source.Values, name, id)
		}
		if errors.Is(err, sql.ErrNoRows) {
			if db.SameName(out.From, name) {
				return nil
			}
			return reachAlias(ctx, tx, p, k, name, id)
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
		out.Documents, err = countSeen(ctx, tx, p, k, id)
		return err
	})
	return out, merges, err
}

// countSeen is how many documents p can see use the value. A change may touch
// others, in a Trash p cannot see, which p is not to be told of.
func countSeen(ctx context.Context, tx *sql.Tx, p authz.Principal, k kindInfo, id int64) (n int, err error) {
	seen, args := seenScope(p, "d")
	err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM ("+usage(k, seen)+") WHERE vid = ?", append(args, id)...).Scan(&n) //nolint:gosec // table names come from a fixed map
	return n, err
}

func (s *Service) preview(ctx context.Context, p authz.Principal, kind string, read func(*sql.Tx, kindInfo, map[int64]store.Account) error) error {
	k, err := lookup(ctx, s.DB.R, kind)
	if err != nil {
		return err
	}
	if !p.Admin() {
		return ErrForbidden
	}
	known, err := s.accounts(ctx, p, k)
	if err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error { return read(tx, k, known) })
}
