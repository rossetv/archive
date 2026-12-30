package query

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/rossetv/archive/internal/alike"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

// FacetSQL returns a query of (id, name, count) rows for one facet, counting
// documents that match every other selection but not the facet's own, so the
// person sees what choosing another value would give (tags are the exception:
// see below). Only values with
// documents in scope appear. Year rows carry the year as id and name; status
// rows carry id 0 and the status as name.
func FacetSQL(p authz.Principal, f Filter, facet Facet, extra ...Clause) (string, []any, error) {
	// The names of a facet's values are joined on after counting, so the count
	// itself reads only an index.
	var names, value string
	from := "documents d"
	var valueArgs []any
	switch facet {
	case FacetSender:
		names, value = "senders", "d.sender_id"
	case FacetType:
		names, value = "types", "d.type_id"
	case FacetPerson:
		names, value = "people", "dp.person_id"
		from += " JOIN document_people dp ON dp.document_id = d.id"
	case FacetCollection:
		names, value = "collections", "d.collection_id"
		if !p.AllCollections {
			seen := Clause{SQL: value + " IN (" + marks(len(p.Collections)) + ")", Args: ids(p.Collections)}
			extra = append(slices.Clone(extra), seen)
		}
	case FacetTag:
		names, value = "tags", "dt.tag_id"
		from += " JOIN document_tags dt ON dt.document_id = d.id"
	case FacetStatus:
		value, valueArgs = statusSeen(p, "d")
	case FacetYear:
		value = "strftime('%Y', d.doc_date)"
	default:
		return "", nil, fmt.Errorf("query: no counts for facet %d", facet)
	}
	skip := facet
	if facet == FacetTag {
		// Tags combine with AND, so the selected tags stay in the filter and
		// the other tags are counted among documents that already carry them.
		skip = FacetNone
	}
	if facet == FacetYear {
		extra = append(slices.Clone(extra), Clause{SQL: "d.doc_date IS NOT NULL"})
	}
	count, args, err := countsOf(p, f, skip, from, value, valueArgs, extra)
	if err != nil {
		return "", nil, err
	}
	switch facet {
	case FacetStatus:
		return "SELECT 0 AS fid, g.v AS fname, g.n AS n FROM (" + count + ") g ORDER BY n DESC, fname COLLATE " + db.Natural, args, nil
	case FacetYear:
		return "SELECT CAST(g.v AS INTEGER) AS fid, g.v AS fname, g.n AS n FROM (" + count + ") g ORDER BY fid DESC", args, nil
	}
	return namedCounts(names, count), args, nil
}

// counts returns a query of (v, n) rows: how many documents d of from match f
// and extra, leaving out the selection of skip, for each value they have. What
// is alone of its pile depends on the value chosen, so under Loose, which needs
// Stands, each value is counted as if it were.
func counts(p authz.Principal, f Filter, skip Facet, from, value string, extra []Clause) (string, []any, error) {
	return countsOf(p, f, skip, from, value, nil, extra)
}

// countsOf is counts for a value with arguments of its own.
func countsOf(p authz.Principal, f Filter, skip Facet, from, value string, valueArgs []any, extra []Clause) (string, []any, error) {
	// The + keeps SQLite from walking a one-column index in group order, which
	// opens every row. A value with arguments is grouped by its name instead.
	group := "+" + value
	if len(valueArgs) > 0 {
		group = "v"
	}
	if !f.Loose {
		w, args := Where(p, f, "d", skip, extra...)
		return "SELECT " + value + " AS v, COUNT(*) AS n FROM " + from + " WHERE " + w + " GROUP BY " + group, append(slices.Clone(valueArgs), args...), nil
	}
	if f.Stands == nil {
		return "", nil, errors.New("query: no piles to count the loose documents by")
	}
	f.Loose = false
	matches := "1"
	args := append(slices.Clone(valueArgs), f.Stands)
	// Extra clauses do not say what is alone of its pile, as in PiledIn.
	for _, c := range extra {
		matches += " AND (" + c.SQL + ")"
		args = append(args, c.Args...)
	}
	w, a := Where(p, f, "d", skip)
	// Reading the place of each document is far quicker than a join to a list, whose
	// plan SQLite may also get wrong. A document filed since is past the end.
	return "SELECT v, SUM(matching) AS n FROM (SELECT " + value + " AS v, substr(?, d.id * 4 + 1, 4) AS stands, COUNT(*) AS here, SUM(" +
		matches + ") AS matching FROM " + from + " WHERE " + w + " GROUP BY " + group +
		", stands) WHERE stands <= x'00000000' OR here = 1 GROUP BY v HAVING SUM(matching) > 0", append(args, a...), nil
}

// CountSQL returns a query of one number, how many documents match f and extra.
// Under Loose it needs Stands.
func CountSQL(p authz.Principal, f Filter, extra ...Clause) (string, []any, error) {
	if f.Loose {
		count, args, err := counts(p, f, FacetNone, "documents d", "NULL", extra)
		return "SELECT COALESCE(SUM(n), 0) FROM (" + count + ")", args, err
	}
	w, args := Where(p, f, "d", FacetNone, extra...)
	return "SELECT COUNT(*) FROM documents d WHERE " + w, args, nil
}

// StandsSQL returns a query of (id, pile) rows for the documents that stand in a
// pile, counted over all p may see. A pile is told by the least id in it.
func StandsSQL(p authz.Principal, which authz.Which) (string, []any) {
	visible, args := authz.Visible(p, "d", which)
	return "SELECT x.id, x.pile FROM (SELECT d.id AS id, MIN(d.id) OVER w AS pile, COUNT(*) OVER w AS n FROM documents d WHERE " +
		visible + " AND " + PileMember("d") + " WINDOW w AS (PARTITION BY d.sender_id, d.type_id, " + alike.Function +
		"(d.title))) x WHERE x.n >= " + strconv.Itoa(PileMin), args
}

// namedCounts gives each value of count, a query of (v, n) rows, its name from
// names.
func namedCounts(names, count string) string {
	return "SELECT x.id AS fid, x.name AS fname, g.n AS n FROM (" + count + ") g JOIN " + names +
		" x ON x.id = g.v ORDER BY n DESC, fname COLLATE " + db.Natural + ", fid"
}

// DateRangeSQL returns a query of one row, the earliest and latest day of the
// documents that match every selection except the years and the date range
// (both NULL when nothing matches). It passes over Loose: within a range short
// enough any document is alone of its pile.
func DateRangeSQL(p authz.Principal, f Filter, extra ...Clause) (string, []any) {
	f.Years, f.From, f.To, f.NoDate, f.Loose = nil, "", "", false, false
	w, args := Where(p, f, "d", FacetNone, extra...)
	return "SELECT MIN(d.doc_date), MAX(d.doc_date) FROM documents d WHERE " + w, args
}
