package query

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/money"
)

// AttributeFilter is the choice within one attribute: values of a list or ID
// attribute, any of which matches, or a range, both ends included, of a date or
// an amount.
type AttributeFilter struct {
	Attribute attributes.Attribute
	Values    []int64
	From, To  string // a date's, YYYY-MM-DD
	Min, Max  *int64 // an amount's, in thousandths, whatever the currency
}

// ParseWith is Parse, and reads the choices of the attributes of set as well: a
// list or ID attribute by its key, a date or an amount by key.from and key.to.
// Whatever names an attribute that is off or deleted is ignored, the sender,
// type, people and tags included. Those four stay in their own fields of Filter.
func ParseWith(v url.Values, set attributes.Set) (Filter, error) {
	v = maps.Clone(v)
	for _, a := range set {
		if !a.On() {
			delete(v, a.Key)
			delete(v, a.Key+".from")
			delete(v, a.Key+".to")
		}
	}
	f, err := Parse(v)
	if err != nil {
		return f, err
	}
	for _, a := range set {
		if !a.On() || builtinFacet(a) != FacetNone {
			continue
		}
		c := AttributeFilter{Attribute: a}
		switch a.Kind {
		case attributes.One, attributes.Several, attributes.ID:
			c.Values, err = parseIDs(a.Key, v[a.Key])
		case attributes.Date:
			c.From, c.To, err = dateRange(v, a.Key)
		case attributes.Amount:
			c.Min, c.Max, err = amountRange(v, a.Key)
		}
		if err != nil {
			return f, err
		}
		if len(c.Values) > 0 || c.From != "" || c.To != "" || c.Min != nil || c.Max != nil {
			f.Attributes = append(f.Attributes, c)
		}
	}
	// Without senders or types there are no piles. Passing pile= over, as other
	// choices that are off, would show every document.
	if !set.On("sender") || !set.On("type") {
		f.Loose = false
		if len(f.Piles) > 0 {
			f.Piles = []Pile{{}}
		}
	}
	return f, nil
}

var errFromAfterTo = errors.New("from is after to")

func dateRange(v url.Values, key string) (from, to string, err error) {
	from, to = v.Get(key+".from"), v.Get(key+".to")
	for _, s := range []string{from, to} {
		if _, err := time.Parse("2006-01-02", s); s != "" && err != nil {
			return "", "", fmt.Errorf("bad %s date %q", key, s)
		}
	}
	if from != "" && to != "" && from > to {
		return "", "", errFromAfterTo
	}
	return from, to, nil
}

var plainFigure = regexp.MustCompile(`^-?[0-9]{1,12}(\.[0-9]{1,3})?$`)

func amountRange(v url.Values, key string) (from, to *int64, err error) {
	read := func(end string) (*int64, error) {
		s := v.Get(key + end)
		if s == "" {
			return nil, nil
		}
		// The Library and Claude give a plain figure, whose dot is the decimal mark whatever the currency:
		// read as dinars, it is never taken for a thousands separator.
		currency := ""
		if plainFigure.MatchString(s) {
			currency = "KWD"
		}
		n, _, err := money.Parse(s, currency)
		if err != nil {
			return nil, fmt.Errorf("bad %s amount %q", key, s)
		}
		return &n, nil
	}
	if from, err = read(".from"); err != nil {
		return nil, nil, err
	}
	if to, err = read(".to"); err != nil {
		return nil, nil, err
	}
	if from != nil && to != nil && *from > *to {
		return nil, nil, errFromAfterTo
	}
	return from, to, nil
}

// builtinFacet is the facet of the four attributes that keep their values in
// tables and Filter fields of their own, or FacetNone.
func builtinFacet(a attributes.Attribute) Facet {
	switch a.Builtin {
	case "sender":
		return FacetSender
	case "type":
		return FacetType
	case "person":
		return FacetPerson
	case "tag":
		return FacetTag
	}
	return FacetNone
}

// condition is what documents (table alias alias) must meet to match c.
func (c AttributeFilter) condition(alias string) (string, []any) {
	if len(c.Values) > 0 {
		return alias + ".id IN (SELECT document_id FROM " + c.Attribute.Source().Links +
			" WHERE value_id IN (" + marks(len(c.Values)) + "))", ids(c.Values)
	}
	sql := alias + ".id IN (SELECT document_id FROM document_details WHERE attribute_id = ?"
	args := []any{c.Attribute.ID}
	and := func(cond string, a any) {
		sql += " AND " + cond
		args = append(args, a)
	}
	if c.From != "" {
		and("text >= ?", c.From)
	}
	if c.To != "" {
		and("text <= ?", c.To)
	}
	if c.Min != nil {
		and("amount >= ?", *c.Min)
	}
	if c.Max != nil {
		and("amount <= ?", *c.Max)
	}
	return sql + ")", args
}

// without is f with no choice within the attribute.
func (f Filter) without(a attributes.Attribute) Filter {
	f.Attributes = slices.DeleteFunc(slices.Clone(f.Attributes), func(c AttributeFilter) bool { return c.Attribute.ID == a.ID })
	return f
}

// AttributeFacetSQL is FacetSQL for any list or ID attribute that is on: rows of
// (id, name, count). An account's name is "": the one it is kept under may be
// printed only on documents the reader may not see, so the caller names it from
// those they may. Its rows go by count, then id.
func AttributeFacetSQL(p authz.Principal, f Filter, a attributes.Attribute, extra ...Clause) (string, []any, error) {
	if facet := builtinFacet(a); facet != FacetNone {
		return FacetSQL(p, f, facet, extra...)
	}
	src := a.Source()
	if src.Links == "" {
		return "", nil, fmt.Errorf("query: no values to count for %q", a.Key)
	}
	count, args, err := counts(p, f.without(a), FacetNone, "documents d JOIN "+src.Links+" l ON l.document_id = d.id", "l.value_id", extra)
	if err != nil {
		return "", nil, err
	}
	names := src.Values
	if a.Kind == attributes.ID {
		names = "(SELECT id, '' AS name FROM " + names + ")"
	}
	return namedCounts(names, count), args, nil
}

// RangeFacetSQL returns a query for a date or an amount attribute that is on. It
// has no row when no document that matches every other selection has a value,
// else one row of one column: the currency most used among them, "" for a date
// or when none is known. It passes over Loose, as DateRangeSQL does.
func RangeFacetSQL(p authz.Principal, f Filter, a attributes.Attribute, extra ...Clause) (string, []any, error) {
	if a.Kind != attributes.Date && a.Kind != attributes.Amount {
		return "", nil, fmt.Errorf("query: no range for %q", a.Key)
	}
	f = f.without(a)
	f.Loose = false
	w, args := Where(p, f, "d", FacetNone, extra...)
	return "SELECT x.currency FROM documents d JOIN document_details x ON x.document_id = d.id AND x.attribute_id = ?" +
		" WHERE " + w + " GROUP BY x.currency ORDER BY x.currency = '', COUNT(*) DESC, x.currency LIMIT 1", append([]any{a.ID}, args...), nil
}
