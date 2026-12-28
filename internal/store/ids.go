package store

import (
	"context"
	"fmt"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
)

// MatchingIDs returns the ids of the live documents p may see that match f, in
// the list's order and no more than one bulk change takes, and how many match
// in all.
func (s *Store) MatchingIDs(ctx context.Context, p authz.Principal, f query.Filter, sort query.Sort) (api.IDsResponse, error) {
	out := api.IDsResponse{IDs: []int64{}}
	if !p.Has(authz.View) {
		return out, ErrForbidden
	}
	f.Which = authz.Live
	f.Statuses = dbStatuses(f.Statuses)
	srt, err := query.ParseSort(string(sort), f.Q != "")
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	where, args := query.Where(p, f, "d", query.FacetNone, searchClause(p, f)...)
	if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	var ids []int64
	if srt == query.SortBest {
		var ranked []int64
		if s.Search != nil {
			if ranked, err = s.Search(ctx, p, f.Q, f); err != nil {
				return out, err
			}
		}
		// The ranking holds only matches.
		scope, scopeArgs := query.Where(p, f, "d", query.FacetNone)
		ids, err = s.rankedMatches(ctx, scope, scopeArgs, ranked)
	} else {
		ids, err = s.queryIDs(ctx, idsInOrder(where, "", srt, out.Total)+" LIMIT ?",
			append(args, limits.WebBulkCap))
	}
	if err != nil {
		return out, err
	}
	out.IDs = append(out.IDs, ids[:min(len(ids), limits.WebBulkCap)]...)
	return out, nil
}

func (s *Store) queryIDs(ctx context.Context, sqlText string, args []any) ([]int64, error) {
	rs, err := s.db.R.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rs.Close() }()
	var ids []int64
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rs.Err()
}
