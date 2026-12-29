// Package query is the one place that turns a document filter into SQL. The
// list, the facet counts and keyword search all build their WHERE here, so
// they always agree, and every one starts from authz.Visible so nothing
// outside the person's scope is ever counted, listed or ranked.
package query

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/alike"
	"github.com/rossetv/archive/internal/authz"
)

const (
	maxValues = 50
	maxQLen   = 200
)

// Facet names one filter dimension.
type Facet int

// The facets. FacetNone is the zero value and skips nothing.
const (
	FacetNone Facet = iota
	FacetSender
	FacetType
	FacetTag
	FacetPerson
	FacetCollection
	FacetStatus
	FacetYear
	// FacetDate is the From/To range and the no-date choice; only DateRangeSQL skips it.
	FacetDate
)

// Filter is what the person chose. Within one facet any value matches; across
// facets all must match; a document needs every selected tag, but any one of the
// people.
type Filter struct {
	Q                                         string
	Years                                     []int
	From, To                                  string // YYYY-MM-DD
	NoDate                                    bool   // only documents with no date of their own
	Senders, Types, Tags, People, Collections []int64
	Attributes                                []AttributeFilter // read by ParseWith
	Statuses                                  []string
	Piles                                     []Pile // any of them
	Loose                                     bool   // only documents in no pile, whatever else is chosen
	Stands                                    []byte // for counts under Loose: the pile of each id in StandsSQL, or 0, as a big-endian uint32 at 4 * id
	AddedWeek                                 bool   // only documents added in the last seven days
	Which                                     authz.Which
}

// AddedWeekSQL is the condition for documents added in the last seven days.
func AddedWeekSQL(alias string) string { return alias + ".created_at >= unixepoch() - 7*24*3600" }

// Clause is extra SQL a caller composes into Where, such as a match against
// the full-text index. Its SQL must use placeholders only.
type Clause struct {
	SQL  string
	Args []any
}

// Parse reads and validates a filter from query-string values.
func Parse(v url.Values) (Filter, error) {
	var f Filter
	var err error
	f.Q = strings.TrimSpace(v.Get("q"))
	if utf8.RuneCountInString(f.Q) > maxQLen {
		return f, errors.New("q is too long")
	}
	for name, dst := range map[string]*[]int64{
		"sender": &f.Senders, "type": &f.Types, "tag": &f.Tags,
		"person": &f.People, "collection": &f.Collections,
	} {
		if *dst, err = parseIDs(name, v[name]); err != nil {
			return f, err
		}
	}
	if f.Piles, err = parsePiles(v["pile"]); err != nil {
		return f, err
	}
	switch v.Get("loose") {
	case "":
	case "1":
		f.Loose = true
	default:
		return f, fmt.Errorf("bad loose %q", v.Get("loose"))
	}
	if len(v["year"]) > maxValues {
		return f, errors.New("too many year values")
	}
	for _, s := range v["year"] {
		y, err := strconv.Atoi(s)
		if err != nil || y < 1000 || y > 9999 {
			return f, fmt.Errorf("bad year %q", s)
		}
		if !slices.Contains(f.Years, y) {
			f.Years = append(f.Years, y)
		}
	}
	if len(v["status"]) > maxValues {
		return f, errors.New("too many status values")
	}
	for _, s := range v["status"] {
		if s == "needs" { // the API's name for needs_look
			s = "needs_look"
		}
		if s != "processing" && s != "ready" && s != "needs_look" {
			return f, fmt.Errorf("bad status %q", s)
		}
		if !slices.Contains(f.Statuses, s) {
			f.Statuses = append(f.Statuses, s)
		}
	}
	for name, dst := range map[string]*string{"from": &f.From, "to": &f.To} {
		s := v.Get(name)
		if s == "" {
			continue
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return f, fmt.Errorf("bad %s date %q", name, s)
		}
		*dst = s
	}
	switch v.Get("date") {
	case "":
	case "none":
		f.NoDate = true
	default:
		return f, fmt.Errorf("bad date %q", v.Get("date"))
	}
	switch v.Get("added") {
	case "":
	case "7d":
		f.AddedWeek = true
	default:
		return f, fmt.Errorf("bad added %q", v.Get("added"))
	}
	if f.From != "" && f.To != "" && f.From > f.To {
		return f, errFromAfterTo
	}
	return f, nil
}

func parseIDs(name string, vals []string) ([]int64, error) {
	if len(vals) > maxValues {
		return nil, fmt.Errorf("too many %s values", name)
	}
	var out []int64
	for _, s := range vals {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("bad %s id %q", name, s)
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func ids(a []int64) []any {
	out := make([]any, len(a))
	for i, x := range a {
		out[i] = x
	}
	return out
}

// SeesCollection reports whether p may be told of a collection, and filter or
// count by it. Seeing a document in it is not enough.
func SeesCollection(p authz.Principal, id int64) bool {
	return p.AllCollections || slices.Contains(p.Collections, id)
}

// Where returns the condition for documents (table alias alias) that p may
// see and that match f, leaving out the selection of skip. Extra clauses are
// ANDed on. Every value travels as an argument.
func Where(p authz.Principal, f Filter, alias string, skip Facet, extra ...Clause) (string, []any) {
	return where(p, f, alias, skip, extra)
}

func where(p authz.Principal, f Filter, alias string, skip Facet, extra []Clause) (string, []any) {
	sql, args := authz.Visible(p, alias, f.Which)
	and := func(c string, a ...any) {
		sql += " AND " + c
		args = append(args, a...)
	}
	col := func(facet Facet, column string, vals []int64) {
		if skip != facet && len(vals) > 0 {
			and(alias+"."+column+" IN ("+marks(len(vals))+")", ids(vals)...)
		}
	}
	col(FacetSender, "sender_id", f.Senders)
	col(FacetType, "type_id", f.Types)
	if skip != FacetPerson && len(f.People) > 0 {
		and(alias+".id IN (SELECT document_id FROM document_people WHERE person_id IN ("+marks(len(f.People))+"))", ids(f.People)...)
	}
	if skip != FacetCollection && len(f.Collections) > 0 {
		// A collection p may not see matches nothing, as one that does not exist.
		seen := slices.DeleteFunc(slices.Clone(f.Collections), func(id int64) bool { return !SeesCollection(p, id) })
		and(alias+".collection_id IN ("+marks(len(seen))+")", ids(seen)...)
	}
	if skip != FacetTag {
		for _, t := range f.Tags {
			and("EXISTS (SELECT 1 FROM document_tags dt WHERE dt.document_id = "+alias+".id AND dt.tag_id = ?)", t)
		}
	}
	if len(f.Piles) > 0 {
		cond, a := pilesSQL(alias, f.Piles)
		and("("+cond+")", a...)
	}
	if f.Loose {
		// Not by sender, type and stem: without a sender they compare as NULL.
		piled, a := PiledIn(p, f)
		and("+"+alias+".id NOT IN ("+piled+")", a...)
	}
	for _, c := range f.Attributes {
		cond, a := c.condition(alias)
		and(cond, a...)
	}
	if skip != FacetStatus && len(f.Statuses) > 0 {
		a := make([]any, len(f.Statuses))
		for i, s := range f.Statuses {
			a[i] = s
		}
		and(alias+".status IN ("+marks(len(a))+")", a...)
	}
	// Years and "No date" are one facet, so picking both selects their union.
	noDate := skip != FacetDate && skip != FacetYear && f.NoDate
	if skip != FacetYear && len(f.Years) > 0 {
		a := make([]any, len(f.Years))
		for i, y := range f.Years {
			a[i] = strconv.Itoa(y)
		}
		c := "strftime('%Y', " + alias + ".doc_date) IN (" + marks(len(a)) + ")"
		if noDate {
			c = "(" + c + " OR " + alias + ".doc_date IS NULL)"
		}
		and(c, a...)
	} else if noDate {
		and(alias + ".doc_date IS NULL")
	}
	if skip != FacetDate {
		if f.From != "" {
			and(alias+".doc_date >= ?", f.From)
		}
		if f.To != "" {
			and(alias+".doc_date <= ?", f.To)
		}
	}
	if f.AddedWeek {
		and(AddedWeekSQL(alias))
	}
	for _, c := range extra {
		and("("+c.SQL+")", c.Args...)
	}
	return sql, args
}

// PiledIn selects the ids of the documents that stand in a pile among those f
// keeps, its Loose aside: of a pile, counted over all p may see, of which f
// keeps two or more. One that is alone of its pile there is loose.
func PiledIn(p authz.Principal, f Filter) (string, []any) {
	f.Loose = false
	kept, keptArgs := Where(p, f, "d", FacetNone)
	visible, visibleArgs := authz.Visible(p, "d", f.Which)
	return "SELECT x.id FROM (SELECT d.id AS id, COUNT(*) OVER w AS n, SUM(" + kept + ") OVER w AS here FROM documents d WHERE " +
		visible + " AND " + PileMember("d") + " WINDOW w AS (PARTITION BY d.sender_id, d.type_id, " + alike.Function +
		"(d.title))) x WHERE x.n >= " + strconv.Itoa(PileMin) + " AND x.here >= 2", append(keptArgs, visibleArgs...)
}
