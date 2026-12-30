package query_test

import (
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/query"
)

// The status counts go by what each person is shown, not by the column.
func TestTheStatusCountsAreWhatFilteringByTheStatusGives(t *testing.T) {
	d := copies(t)
	for who, p := range copyReaders {
		for _, loose := range []bool{false, true} {
			f := query.Filter{Loose: loose}
			if loose {
				f.Stands = make([]byte, 4*11)
			}
			shown := map[string]int{}
			for _, r := range facetRows(t, d, p, f, query.FacetStatus) {
				shown[r.Name] = r.Count
			}
			for _, status := range []string{"ready", "needs_look", "processing"} {
				g := f
				g.Statuses = []string{status}
				q, args, err := query.CountSQL(p, g)
				if err != nil {
					t.Fatal(err)
				}
				var want int
				if err := d.R.QueryRow(q, args...).Scan(&want); err != nil {
					t.Fatal(err)
				}
				if shown[status] != want {
					t.Errorf("%s, loose %v: %s counts %d, want %d", who, loose, status, shown[status], want)
				}
			}
		}
	}
}

// The library asks for these on every visit, so they must not open every row.
func TestTheStatusCountsAndArrivalsKeepTheirIndexes(t *testing.T) {
	d := copies(t)
	plan := func(q string, args ...any) string {
		rows, err := d.R.Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var id, parent, unused int
			var line string
			if err := rows.Scan(&id, &parent, &unused, &line); err != nil {
				t.Fatal(err)
			}
			out = append(out, line)
		}
		return strings.Join(out, " | ")
	}
	for who, p := range copyReaders {
		q, args, err := query.FacetSQL(p, query.Filter{}, query.FacetStatus)
		if err != nil {
			t.Fatal(err)
		}
		if got := plan(q, args...); !strings.Contains(got, "COVERING INDEX documents_facets") {
			t.Errorf("%s, counts: %s", who, got)
		}
		where, args := query.Where(p, query.Filter{Statuses: []string{"processing"}}, "d", query.FacetNone)
		if got := plan("SELECT d.id, d.title FROM documents d WHERE "+where+" ORDER BY d.created_at DESC, d.id DESC LIMIT 50", args...); !strings.Contains(got, "status=?") {
			t.Errorf("%s, arrivals: %s", who, got)
		}
	}
}
