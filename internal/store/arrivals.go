package store

import (
	"context"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
)

// Arrivals returns the live documents p may see that are still processing and
// those that need a look, newest first.
func (s *Store) Arrivals(ctx context.Context, p authz.Principal) (api.ArrivalsResponse, error) {
	out := api.ArrivalsResponse{Processing: []api.DocumentRow{}, NeedsLook: []api.DocumentRow{}}
	if !p.Has(authz.View) {
		return out, ErrForbidden
	}
	for status, dst := range map[string]*[]api.DocumentRow{"processing": &out.Processing, "needs_look": &out.NeedsLook} {
		where, args := query.Where(p, query.Filter{Which: authz.Live, Statuses: []string{status}}, "d", query.FacetNone)
		rows, err := s.queryRows(ctx, p, "SELECT "+rowSelect+rowFrom+" WHERE "+where+
			" ORDER BY d.created_at DESC, d.id DESC LIMIT ?", append(args, arrivalsMax), false)
		if err != nil {
			return out, err
		}
		*dst = append(*dst, apiRows(rows)...)
	}
	return out, nil
}

// ArrivalCounts returns how many live documents p may see are still processing
// and how many need a look: the true totals, not the length of the capped lists.
func (s *Store) ArrivalCounts(ctx context.Context, p authz.Principal) (processing, needsLook int, err error) {
	if !p.Has(authz.View) {
		return 0, 0, ErrForbidden
	}
	for status, dst := range map[string]*int{"processing": &processing, "needs_look": &needsLook} {
		where, args := query.Where(p, query.Filter{Which: authz.Live, Statuses: []string{status}}, "d", query.FacetNone)
		if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*)"+rowFrom+" WHERE "+where, args...).Scan(dst); err != nil {
			return 0, 0, err
		}
	}
	return processing, needsLook, nil
}
