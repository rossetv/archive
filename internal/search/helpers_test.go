package search_test

import (
	"context"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

// find is one page of hits, best first, as the app puts Rank and Snippets together.
func find(ctx context.Context, r search.DBTX, p authz.Principal, f query.Filter, limit, offset int) ([]search.Hit, error) {
	ids, err := search.Rank(ctx, r, p, f)
	if err != nil {
		return nil, err
	}
	ids = ids[min(offset, len(ids)):]
	ids = ids[:min(limit, len(ids))]
	found, err := search.Snippets(ctx, r, f.Q, ids)
	if err != nil {
		return nil, err
	}
	var hits []search.Hit
	for _, id := range ids {
		h, ok := found[id]
		if !ok {
			h = search.Hit{DocID: id, Ranges: [][2]int{}}
		}
		hits = append(hits, h)
	}
	return hits, nil
}
