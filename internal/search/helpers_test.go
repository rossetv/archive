package search_test

import (
	"context"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

// find is one page of hits, best first, as the app puts Rank and Lines together.
func find(ctx context.Context, r search.DBTX, p authz.Principal, f query.Filter, limit, offset int) ([]search.Hit, error) {
	ids, err := search.Rank(ctx, r, p, f)
	if err != nil {
		return nil, err
	}
	ids = ids[min(offset, len(ids)):]
	ids = ids[:min(limit, len(ids))]
	found, err := search.Lines(ctx, r, f.Q, ids)
	if err != nil {
		return nil, err
	}
	var hits []search.Hit
	for _, id := range ids {
		h, ok := found[id]
		if !ok {
			h = search.Hit{DocID: id, Ranges: [][2]int{}}
		}
		// One row shows both lines, so a test reads what is marked in either.
		if h.More != nil {
			shift := utf8.RuneCountInString(h.Text + " · ")
			h.Text += " · " + h.More.Text
			for _, r := range h.More.Ranges {
				h.Ranges = append(h.Ranges, [2]int{r[0] + shift, r[1] + shift})
			}
		}
		hits = append(hits, h)
	}
	return hits, nil
}
