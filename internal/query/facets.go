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
	var from, id, name string
	switch facet {
	case FacetSender:
		from, id, name = "documents d JOIN senders x ON x.id = d.sender_id", "x.id", "x.name"
	case FacetType:
		from, id, name = "documents d JOIN types x ON x.id = d.type_id", "x.id", "x.name"
	case FacetPerson:
		from, id, name = "documents d JOIN people x ON x.id = d.person_id", "x.id", "x.name"
	case FacetCollection:
		from, id, name = "documents d JOIN collections x ON x.id = d.collection_id", "x.id", "x.name"
		if !p.AllCollections {
			seen := Clause{SQL: "x.id IN (" + marks(len(p.Collections)) + ")", Args: ids(p.Collections)}
			extra = append(slices.Clone(extra), seen)
		}
	case FacetTag:
		from, id, name = "documents d JOIN document_tags dt ON dt.document_id = d.id JOIN tags x ON x.id = dt.tag_id", "x.id", "x.name"
	case FacetStatus:
		from, id, name = "documents d", "0", "d.status"
	case FacetYear:
		from, id, name = "documents d", "CAST(strftime('%Y', d.doc_date) AS INTEGER)", "strftime('%Y', d.doc_date)"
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
	sql := "SELECT " + id + " AS fid, " + name + " AS fname, COUNT(*) AS n FROM " + from +
		" WHERE " + w + " GROUP BY fid, fname ORDER BY n DESC, fname COLLATE " + db.Natural
	if facet == FacetYear {
		w += " AND d.doc_date IS NOT NULL"
		sql = "SELECT " + id + " AS fid, " + name + " AS fname, COUNT(*) AS n FROM " + from +
			" WHERE " + w + " GROUP BY fid, fname ORDER BY fid DESC"
	}
	return sql, args, nil
}

// DateRangeSQL returns a query of one row, the earliest and latest day of the
// documents that match every selection except the years and the date range
// (both NULL when nothing matches).
func DateRangeSQL(p authz.Principal, f Filter, extra ...Clause) (string, []any) {
	f.Years, f.From, f.To, f.NoDate = nil, "", "", false
	w, args := Where(p, f, "d", FacetNone, extra...)
	return "SELECT MIN(d.doc_date), MAX(d.doc_date) FROM documents d WHERE " + w, args
}
