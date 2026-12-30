package store

import (
	"context"
	"errors"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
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

// Waiting is what needs a person among the live documents p may see, listed or not.
type Waiting struct {
	Total  int
	Causes map[string]int // by DocumentRow's cause
	// Retry are those reading again may help, newest first, as many as one
	// bulk change takes. Left out are a doubted one, which would only be asked
	// about again, and unread pages a person has already had read again.
	Retry []int64
}

// Waiting counts the documents p may see that need a look.
func (s *Store) Waiting(ctx context.Context, p authz.Principal) (Waiting, error) {
	out := Waiting{Causes: map[string]int{}}
	if !p.Has(authz.View) {
		return out, ErrForbidden
	}
	where, args := query.Where(p, query.Filter{Which: authz.Live, Statuses: []string{"needs_look"}}, "d", query.FacetNone)
	rows, err := s.db.R.QueryContext(ctx, "SELECT d.id, d.step, d.reason, d.ai_blocked, d.doubt, d.missed_pages <> '[]', d.unread_retried"+ //nolint:gosec // where is built by query.Where
		rowFrom+" WHERE "+where+" ORDER BY d.created_at DESC, d.id DESC", args...)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	var causes []string
	var retries []bool
	for rows.Next() {
		var id int64
		var step, reason string
		var blocked int
		var doubt, unread, retried bool
		if err := rows.Scan(&id, &step, &reason, &blocked, &doubt, &unread, &retried); err != nil {
			return out, err
		}
		name, again := cause(step, reason, blocked, doubt, unread)
		ids, causes = append(ids, id), append(causes, name)
		retries = append(retries, again && name != "doubt" && (name != "unread_pages" || !retried))
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	asked, err := copyStates(ctx, s.db.R, p, ids)
	if err != nil {
		return out, err
	}
	for i, id := range ids {
		name, again := causes[i], retries[i]
		if asked[id].asked {
			name, again = "copy", false
		}
		out.Total++
		out.Causes[name]++
		if again && len(out.Retry) < limits.WebBulkCap {
			out.Retry = append(out.Retry, id)
		}
	}
	return out, nil
}
