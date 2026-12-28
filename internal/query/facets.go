package query

import (
	"fmt"
	"slices"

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
		value = "d.status"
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
	w, args := Where(p, f, "d", skip, extra...)
	if facet == FacetYear {
		w += " AND d.doc_date IS NOT NULL"
	}
	// The + keeps SQLite from walking a one-column index in group order, which
	// opens every row.
	count := " FROM " + from + " WHERE " + w + " GROUP BY +" + value
	switch facet {
	case FacetStatus:
		return "SELECT 0 AS fid, d.status AS fname, COUNT(*) AS n" + count + " ORDER BY n DESC, fname COLLATE " + db.Natural, args, nil
	case FacetYear:
		return "SELECT CAST(" + value + " AS INTEGER) AS fid, " + value + " AS fname, COUNT(*) AS n" + count + " ORDER BY fid DESC", args, nil
	}
	return namedCounts(names, value, count), args, nil
}

// namedCounts counts the rows of count, a FROM clause grouped by value, and
// names each value from names.
func namedCounts(names, value, count string) string {
	return "SELECT x.id AS fid, x.name AS fname, g.n AS n FROM (SELECT " + value + " AS v, COUNT(*) AS n" + count +
		") g JOIN " + names + " x ON x.id = g.v ORDER BY n DESC, fname COLLATE " + db.Natural + ", fid"
}

// DateRangeSQL returns a query of one row, the earliest and latest day of the
// documents that match every selection except the years and the date range
// (both NULL when nothing matches).
func DateRangeSQL(p authz.Principal, f Filter, extra ...Clause) (string, []any) {
	f.Years, f.From, f.To, f.NoDate = nil, "", "", false
	w, args := Where(p, f, "d", FacetNone, extra...)
	return "SELECT MIN(d.doc_date), MAX(d.doc_date) FROM documents d WHERE " + w, args
}
