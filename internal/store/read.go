package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/money"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

// dbStatuses maps the statuses of a filter from the API's names to the database's.
func dbStatuses(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		if s == statusNeeds {
			s = "needs_look"
		}
		out[i] = s
	}
	return out
}

func (s *Store) queryRows(ctx context.Context, p authz.Principal, sqlText string, args []any, withKey bool) ([]docRow, error) {
	rows, err := scanRows(ctx, s.db.R, p, sqlText, args, withKey)
	if err != nil {
		return nil, err
	}
	return rows, s.dress(ctx, p, rows)
}

// scanRows reads the documents of a query of rowSelect, without what dress adds.
func scanRows(ctx context.Context, q db.Queryer, p authz.Principal, sqlText string, args []any, withKey bool) ([]docRow, error) {
	rs, err := q.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rs.Close() }()
	var rows []docRow
	for rs.Next() {
		r, err := scanRow(rs, withKey)
		if err != nil {
			return nil, err
		}
		if !query.SeesCollection(p, r.Collection.ID) {
			r.Collection = api.Ref{Name: otherCollection}
		}
		// It is there for the padlock the screens draw. Claude would take it for a question.
		if p.ViaClaude && r.Status == "ready" {
			r.Cause = ""
		}
		rows = append(rows, r)
	}
	return rows, errors.Join(rs.Err(), rs.Close())
}

// dress leaves out of rows what is switched off and gives them their tags,
// people and own values.
func (s *Store) dress(ctx context.Context, p authz.Principal, rows []docRow) error {
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return err
	}
	for i := range rows {
		if !set.On("sender") {
			rows[i].Sender = nil
		}
		if !set.On("type") {
			rows[i].Type = nil
		}
		if !set.On("note") {
			rows[i].note = ""
		}
	}
	if set.On("tag") {
		if err := s.fillList(ctx, rows, ListFields["tags"], func(r *docRow) *[]api.Ref { return &r.Tags }); err != nil {
			return err
		}
	}
	if set.On("person") {
		if err := s.fillList(ctx, rows, ListFields["person"], func(r *docRow) *[]api.Ref { return &r.People }); err != nil {
			return err
		}
	}
	if err := s.fillOwn(ctx, p, set, rows); err != nil {
		return err
	}
	return s.showCopies(ctx, p, rows)
}

// fillOwn sets on rows the value of the one attribute that shows on them, and
// the amount.
func (s *Store) fillOwn(ctx context.Context, p authz.Principal, set attributes.Set, rows []docRow) error {
	own, amount := -1, -1
	var want []attributes.Attribute
	for i, a := range set {
		if !a.On() || !added(a) {
			continue
		}
		if a.OnRows && own < 0 {
			own = i
		}
		if a.Key == "amount" {
			amount = i
		}
		if i == own || i == amount {
			want = append(want, a)
		}
	}
	if len(want) == 0 || len(rows) == 0 {
		return nil
	}
	ids := make([]int64, len(rows))
	for j, r := range rows {
		ids[j] = r.ID
	}
	values, err := s.values(ctx, p, set, want, ids)
	if err != nil {
		return err
	}
	for j := range rows {
		held := values[rows[j].ID]
		if own >= 0 {
			if v, ok := held[set[own].ID]; ok {
				rows[j].Own = &v
			}
		}
		if amount >= 0 {
			rows[j].Amount = held[set[amount].ID].Amount
		}
	}
	return nil
}

// values reads what each of the documents holds for the added attributes of
// want, by document and then attribute, in a number of queries that does not
// grow with the documents.
func (s *Store) values(ctx context.Context, p authz.Principal, set attributes.Set, want []attributes.Attribute, docs []int64) (map[int64]map[int64]api.AttributeValue, error) {
	out := map[int64]map[int64]api.AttributeValue{}
	if len(want) == 0 {
		return out, nil
	}
	byID := map[int64]attributes.Attribute{}
	var attrIDs []int64
	for _, a := range want {
		byID[a.ID], attrIDs = a, append(attrIDs, a.ID)
	}
	docList, err := json.Marshal(docs)
	if err != nil {
		return nil, err
	}
	attrList, err := json.Marshal(attrIDs)
	if err != nil {
		return nil, err
	}
	among := " WHERE document_id IN (SELECT value FROM json_each(?)) AND attribute_id IN (SELECT value FROM json_each(?))"
	args := []any{string(docList), string(attrList)}
	value := func(doc int64, a attributes.Attribute) api.AttributeValue {
		if out[doc] == nil {
			out[doc] = map[int64]api.AttributeValue{}
		}
		v, ok := out[doc][a.ID]
		if !ok {
			v = api.AttributeValue{Key: a.Key, Kind: string(a.Kind)}
		}
		return v
	}

	type held struct {
		doc, attribute int64
		printed        string
	}
	var onAccounts []held
	accountIDs := map[int64][]int64{} // by attribute
	err = s.each(ctx, "SELECT j.document_id, j.attribute_id, v.id, v.name, j.printed FROM (SELECT * FROM document_values"+among+
		") j JOIN attribute_values v ON v.id = j.value_id ORDER BY v.name COLLATE "+db.Natural+", v.id", args, func(scan func(...any) error) error {
		var h held
		var ref api.Ref
		if err := scan(&h.doc, &h.attribute, &ref.ID, &ref.Name, &h.printed); err != nil {
			return err
		}
		a := byID[h.attribute]
		v := value(h.doc, a)
		if a.Kind == attributes.ID {
			// The value's own name is one of its IDs, which may not be the reader's to see.
			v.Account = &api.AccountValue{ValueID: ref.ID}
			onAccounts, accountIDs[a.ID] = append(onAccounts, h), append(accountIDs[a.ID], ref.ID)
		} else {
			v.Refs = append(v.Refs, ref)
		}
		out[h.doc][a.ID] = v
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = s.each(ctx, "SELECT document_id, attribute_id, COALESCE(text, ''), COALESCE(amount, 0), currency FROM document_details"+among, args,
		func(scan func(...any) error) error {
			var doc, attribute, amount int64
			var text, currency string
			if err := scan(&doc, &attribute, &text, &amount, &currency); err != nil {
				return err
			}
			a := byID[attribute]
			v := value(doc, a)
			switch a.Kind {
			case attributes.Date:
				v.Date = text
			case attributes.Amount:
				v.Amount = &api.AmountValue{Figure: strings.ReplaceAll(money.Format(amount, ""), ",", ""), Currency: currency}
			default:
				v.Text = text
			}
			out[doc][a.ID] = v
			return nil
		})
	if err != nil {
		return nil, err
	}

	accounts := map[int64]map[int64]Account{}
	for attribute, ids := range accountIDs {
		if accounts[attribute], err = s.accounts(ctx, p, set, byID[attribute], ids); err != nil {
			return nil, err
		}
	}
	for _, h := range onAccounts {
		v := out[h.doc][h.attribute].Account
		x := accounts[h.attribute][v.ValueID]
		v.Of = x.Name()
		// Only the ID given on this document: another may be of one the reader may not see.
		v.ID = h.printed
		same := func(id string) bool { return idmatch.Norm(id) == idmatch.Norm(h.printed) }
		if i := slices.IndexFunc(x.IDs, same); i >= 0 {
			v.ID = x.IDs[i]
		}
	}
	return out, nil
}

// List returns one page of the live documents p may see that match f. limit
// is clamped to a sane range; cursor is the previous page's NextCursor. With
// f.Q the Search hook finds and ranks the matches; sort best follows its order.
func (s *Store) List(ctx context.Context, p authz.Principal, f query.Filter, sort query.Sort, cursor string, limit int) (api.DocumentsResponse, error) {
	empty := api.DocumentsResponse{Documents: []api.DocumentRow{}}
	if !p.Has(authz.View) {
		return empty, ErrForbidden
	}
	f.Which = authz.Live
	f.Statuses = dbStatuses(f.Statuses)
	empty = api.DocumentsResponse{Documents: []api.DocumentRow{}}
	srt, err := query.ParseSort(string(sort), f.Q != "")
	if err != nil {
		return empty, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	cur, err := query.DecodeCursor(cursor)
	if err != nil {
		return empty, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)
	empty.Sort = string(srt)

	extra := searchClause(p, f)
	where, args := query.Where(p, f, "d", query.FacetNone, extra...)

	resp := empty
	if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+where, args...).Scan(&resp.Total); err != nil {
		return empty, err
	}
	if resp.Total == 0 {
		return resp, nil
	}

	var rows []docRow
	next := ""
	if srt == query.SortBest {
		var ranked []int64
		if s.Search != nil {
			if ranked, err = s.Search(ctx, p, f.Q, f); err != nil {
				return empty, err
			}
		}
		scope, scopeArgs := query.Where(p, f, "d", query.FacetNone)
		rows, next, err = s.bestPage(ctx, p, scope, scopeArgs, ranked, cur, limit)
	} else {
		rows, next, err = s.sortedPage(ctx, p, where, args, srt, cur, limit, resp.Total)
	}
	if err != nil {
		return empty, err
	}
	if err := s.addMatches(ctx, f.Q, rows); err != nil {
		return empty, err
	}
	resp.Documents, resp.NextCursor = apiRows(rows), next
	return resp, nil
}

// addMatches gives each row of a searched list its matching line.
func (s *Store) addMatches(ctx context.Context, q string, rows []docRow) error {
	if q == "" || s.Snippet == nil || len(rows) == 0 {
		return nil
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	hits, err := s.Snippet(ctx, q, ids)
	if err != nil {
		return err
	}
	byDoc := make(map[int64]Hit, len(hits))
	for _, h := range hits {
		byDoc[h.DocumentID] = h
	}
	for i := range rows {
		if h, ok := byDoc[rows[i].ID]; ok {
			rows[i].Match = &api.Match{Text: h.Text, Ranges: orEmpty(h.Ranges), Page: h.Page, More: h.More}
		}
	}
	return nil
}

// searchClause returns the clause that restricts a query to the documents that
// match f.Q, which lists, counts and facets share.
func searchClause(p authz.Principal, f query.Filter) []query.Clause {
	if f.Q == "" {
		return nil
	}
	c, ok := search.MatchClause(p, f.Q)
	if !ok {
		c = query.Clause{SQL: "0 = 1"}
	}
	return []query.Clause{c}
}

// countClause is searchClause for the filter counts, whose many queries would
// each repeat the match: it is run once and they are given its ids. It only
// narrows, each query still applies scope. One rare word stays as it is, being
// as quick to look up as a list.
func (s *Store) countClause(ctx context.Context, p authz.Principal, f query.Filter) ([]query.Clause, error) {
	match, ok := search.MatchClause(p, f.Q)
	if f.Q == "" || !ok {
		return searchClause(p, f), nil
	}
	scope, scopeArgs := query.Where(p, query.Filter{Which: f.Which}, "d", query.FacetNone)
	where, args := query.Where(p, query.Filter{Which: f.Which}, "d", query.FacetNone, match)
	hits, err := s.queryIDs(ctx, "SELECT d.id FROM documents d WHERE "+where, args)
	if err != nil {
		return nil, err
	}
	// Where most documents match, leaving out the others is far quicker.
	if len(hits) > fewMatches {
		every, err := s.queryIDs(ctx, "SELECT d.id FROM documents d WHERE "+scope, scopeArgs)
		if err != nil {
			return nil, err
		}
		if 2*len(hits) > len(every) {
			found := make(map[int64]bool, len(hits))
			for _, id := range hits {
				found[id] = true
			}
			newest := slices.Max(every)
			c, err := idClause("NOT IN", slices.DeleteFunc(every, func(id int64) bool { return found[id] }))
			// A document filed since is not among those left out.
			return append(c, query.Clause{SQL: "+d.id <= ?", Args: []any{newest}}), err
		}
	}
	// Each term has a placeholder for each of the two text indexes.
	if len(match.Args) <= 2 {
		return []query.Clause{match}, nil
	}
	return idClause("IN", hits)
}

// idClause restricts a query to the documents that are, or are not, among ids.
// The + makes the list a filter on whichever index the query reads, where
// SQLite would otherwise open every listed row.
func idClause(in string, ids []int64) ([]query.Clause, error) {
	// JSON null is not an empty list: nothing is NOT IN it.
	if ids == nil {
		ids = []int64{}
	}
	list, err := json.Marshal(ids)
	return []query.Clause{{SQL: "+d.id " + in + " (SELECT value FROM json_each(?))", Args: []any{string(list)}}}, err
}

func orEmpty(r [][2]int) [][2]int {
	if r == nil {
		return [][2]int{}
	}
	return r
}

// fewMatches is the most matches that are found first and then sorted: reading
// a sort index for so few opens much of the library.
const fewMatches = 5000

// idsInOrder selects the ids of the documents matching where, after the cursor
// condition, if any, in the list's order. total is how many match where.
func idsInOrder(where, after string, srt query.Sort, total int) string {
	order := query.OrderBy("d", srt)
	// No index holds titles, so that order is sorted whatever the total.
	if total <= fewMatches || srt == query.SortTitle {
		// The matches are picked in a subquery, which an index can answer by
		// itself, and the + keeps SQLite off the sort indexes.
		where = "d.id IN (SELECT d.id FROM documents d WHERE " + where + ")"
		order = "+" + order
		if after != "" {
			after = "+(" + after + ")"
		}
	}
	if after != "" {
		where += " AND " + after
	}
	return "SELECT d.id FROM documents d WHERE " + where + " ORDER BY " + order
}

func (s *Store) sortedPage(ctx context.Context, p authz.Principal, where string, args []any, srt query.Sort, cur *query.Cursor, limit, total int) ([]docRow, string, error) {
	cc, cargs, err := query.CursorClause("d", srt, cur)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	// The page's ids are picked from documents alone: joined, SQLite sorts every
	// match instead of reading an index in order.
	q := "SELECT " + rowSelect + ", CAST(" + query.KeyExpr("d", srt) + " AS TEXT)" + rowFrom +
		" WHERE d.id IN (" + idsInOrder(where, cc, srt, total) + " LIMIT ?) ORDER BY " + query.OrderBy("d", srt)
	rows, err := s.queryRows(ctx, p, q, append(slices.Concat(args, cargs), limit+1), true)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		next = query.Cursor{Key: last.key, ID: last.ID}.Encode()
	}
	return rows, next, nil
}

// bestPage pages the search order by offset, keeping only ids that pass scope and filter.
// The ranking holds only matches, so where leaves the match out.
func (s *Store) bestPage(ctx context.Context, p authz.Principal, where string, args []any, ranked []int64, cur *query.Cursor, limit int) ([]docRow, string, error) {
	if len(ranked) == 0 {
		return nil, "", nil
	}
	list, err := json.Marshal(ranked)
	if err != nil {
		return nil, "", err
	}
	order, err := s.rankedMatches(ctx, where+" AND d.id IN (SELECT value FROM json_each(?))",
		append(slices.Clone(args), string(list)), ranked)
	if err != nil {
		return nil, "", err
	}
	off := 0
	if cur != nil {
		off = cur.Offset
	}
	if off >= len(order) {
		return nil, "", nil
	}
	end := min(off+limit, len(order))
	page := order[off:end]
	marks := strings.TrimSuffix(strings.Repeat("?,", len(page)), ",")
	pargs := slices.Clone(args)
	for _, id := range page {
		pargs = append(pargs, id)
	}
	rows, err := s.queryRows(ctx, p, "SELECT "+rowSelect+rowFrom+" WHERE "+where+" AND d.id IN ("+marks+")", pargs, false)
	if err != nil {
		return nil, "", err
	}
	pos := map[int64]int{}
	for i, id := range page {
		pos[id] = i
	}
	slices.SortFunc(rows, func(a, b docRow) int { return pos[a.ID] - pos[b.ID] })
	next := ""
	if end < len(order) {
		next = query.Cursor{Offset: end}.Encode()
	}
	return rows, next, nil
}

// rankedMatches is the search order, keeping only ids that pass scope and filter.
func (s *Store) rankedMatches(ctx context.Context, where string, args []any, ranked []int64) ([]int64, error) {
	allowed := map[int64]bool{}
	ids, err := s.queryIDs(ctx, "SELECT d.id FROM documents d WHERE "+where, args)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		allowed[id] = true
	}
	order := []int64{}
	for _, id := range ranked {
		if allowed[id] {
			order = append(order, id)
			delete(allowed, id)
		}
	}
	return order, nil
}

var statusNames = map[string]string{"ready": "Ready", "processing": "Processing", "needs_look": "Needs a look"}

// RowsOf is the rows of the documents among ids that are live and p may see, in
// the order of ids.
func (s *Store) RowsOf(ctx context.Context, p authz.Principal, ids []int64) ([]api.DocumentRow, error) {
	if !p.Has(authz.View) {
		return nil, ErrForbidden
	}
	c, err := idClause("IN", ids)
	if err != nil {
		return nil, err
	}
	where, args := query.Where(p, query.Filter{Which: authz.Live}, "d", query.FacetNone, c...)
	rows, err := s.queryRows(ctx, p, "SELECT "+rowSelect+rowFrom+" WHERE "+where, args, false)
	if err != nil {
		return nil, err
	}
	pos := make(map[int64]int, len(ids))
	for i, id := range ids {
		pos[id] = i
	}
	slices.SortFunc(rows, func(a, b docRow) int { return pos[a.ID] - pos[b.ID] })
	return apiRows(rows), nil
}

// Facets returns the filter choices with counts, each facet ignoring its own
// selection, over the live documents p may see.
func (s *Store) Facets(ctx context.Context, p authz.Principal, f query.Filter) (api.FacetsResponse, error) {
	return s.facets(ctx, p, f)
}

// FacetsAmong is Facets over only the documents among ids.
func (s *Store) FacetsAmong(ctx context.Context, p authz.Principal, f query.Filter, ids []int64) (api.FacetsResponse, error) {
	among, err := idClause("IN", ids)
	if err != nil {
		return api.FacetsResponse{}, err
	}
	return s.facets(ctx, p, f, among...)
}

// Types is the types Facets counts under f, without the other counts.
func (s *Store) Types(ctx context.Context, p authz.Principal, f query.Filter) ([]api.FacetValue, error) {
	if !p.Has(authz.View) {
		return nil, ErrForbidden
	}
	f, err := s.counted(ctx, p, f)
	if err != nil {
		return nil, err
	}
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	// The match is run once here, so there is nothing to gain by running it first.
	return s.countFacet(ctx, p, f, set, query.FacetType, searchClause(p, f))
}

// counted is f as the counts read it.
func (s *Store) counted(ctx context.Context, p authz.Principal, f query.Filter) (query.Filter, error) {
	f.Which = authz.Live
	f.Statuses = dbStatuses(f.Statuses)
	if !f.Loose {
		return f, nil
	}
	f.Stands = make([]byte, 4)
	q, args := query.StandsSQL(p, f.Which)
	return f, eachRow(ctx, s.db.R, q, args, func(scan func(...any) error) error {
		var id int
		var pile uint32
		if err := scan(&id, &pile); err != nil {
			return err
		}
		if short := 4*(id+1) - len(f.Stands); short > 0 {
			f.Stands = append(f.Stands, make([]byte, short)...)
		}
		binary.BigEndian.PutUint32(f.Stands[4*id:], pile)
		return nil
	})
}

// countFacet is the choices of one facet with their counts, none where its
// attribute is off.
func (s *Store) countFacet(ctx context.Context, p authz.Principal, f query.Filter, set attributes.Set, facet query.Facet, extra []query.Clause) ([]api.FacetValue, error) {
	keys := map[query.Facet]string{query.FacetSender: "sender", query.FacetType: "type", query.FacetPerson: "person", query.FacetTag: "tag"}
	if key, ok := keys[facet]; ok && !set.On(key) {
		return []api.FacetValue{}, nil
	}
	q, args, err := query.FacetSQL(p, f, facet, extra...)
	if err != nil {
		return nil, err
	}
	return s.facetValues(ctx, q, args, facet)
}

func (s *Store) facets(ctx context.Context, p authz.Principal, f query.Filter, among ...query.Clause) (api.FacetsResponse, error) {
	var out api.FacetsResponse
	if !p.Has(authz.View) {
		return out, ErrForbidden
	}
	f, err := s.counted(ctx, p, f)
	if err != nil {
		return out, err
	}
	extra, err := s.countClause(ctx, p, f)
	if err != nil {
		return out, err
	}
	extra = append(extra, among...)
	noDate, week := f, f
	noDate.NoDate, noDate.Years = true, nil
	week.AddedWeek = true
	for _, c := range []struct {
		of  query.Filter
		dst *int
	}{{f, &out.Total}, {noDate, &out.NoDate}, {week, &out.AddedWeek}} {
		q, args, err := query.CountSQL(p, c.of, extra...)
		if err != nil {
			return out, err
		}
		if err := s.db.R.QueryRowContext(ctx, q, args...).Scan(c.dst); err != nil {
			return out, err
		}
	}
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return out, err
	}
	for facet, dst := range map[query.Facet]*[]api.FacetValue{
		query.FacetStatus: &out.Status, query.FacetYear: &out.Year, query.FacetType: &out.Type,
		query.FacetPerson: &out.Person, query.FacetSender: &out.Sender, query.FacetTag: &out.Tag,
		query.FacetCollection: &out.Collection,
	} {
		if *dst, err = s.countFacet(ctx, p, f, set, facet, extra); err != nil {
			return out, err
		}
	}
	var first, last sql.NullString
	q, a := query.DateRangeSQL(p, f, extra...)
	if err := s.db.R.QueryRowContext(ctx, q, a...).Scan(&first, &last); err != nil {
		return out, err
	}
	out.FirstDate, out.LastDate = first.String, last.String
	out.Attributes, err = s.attributeFacets(ctx, p, f, set, extra)
	return out, err
}

// attributeFacets are the filters of the added attributes that are on, leaving
// out those with nothing to choose from.
func (s *Store) attributeFacets(ctx context.Context, p authz.Principal, f query.Filter, set attributes.Set, extra []query.Clause) ([]api.AttributeFacet, error) {
	var out []api.AttributeFacet
	for _, a := range set {
		if !a.On() || !added(a) {
			continue
		}
		switch a.Kind {
		case attributes.One, attributes.Several, attributes.ID:
			values, err := s.attributeValues(ctx, p, f, set, a, extra)
			if err != nil {
				return nil, err
			}
			if len(values) > 0 {
				out = append(out, api.AttributeFacet{Key: a.Key, Values: values})
			}
		case attributes.Date, attributes.Amount:
			q, args, err := query.RangeFacetSQL(p, f, a, extra...)
			if err != nil {
				return nil, err
			}
			var currency string
			err = s.db.R.QueryRowContext(ctx, q, args...).Scan(&currency)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			out = append(out, api.AttributeFacet{Key: a.Key, Any: true, Currency: currency})
		}
	}
	return out, nil
}

// attributeValues are the choices of a list or ID attribute with their counts.
func (s *Store) attributeValues(ctx context.Context, p authz.Principal, f query.Filter, set attributes.Set, a attributes.Attribute, extra []query.Clause) ([]api.AttributeFacetValue, error) {
	q, args, err := query.AttributeFacetSQL(p, f, a, extra...)
	if err != nil {
		return nil, err
	}
	counted, err := s.facetValues(ctx, q, args, query.FacetNone)
	if err != nil {
		return nil, err
	}
	out := make([]api.AttributeFacetValue, len(counted))
	ids := make([]int64, len(counted))
	for i, v := range counted {
		out[i] = api.AttributeFacetValue{Value: v.Value, Name: v.Name, Count: v.Count}
		ids[i], _ = strconv.ParseInt(v.Value, 10, 64)
	}
	if a.Kind != attributes.ID || len(out) == 0 {
		return out, nil
	}
	accounts, err := s.accounts(ctx, p, set, a, ids)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		x := accounts[id]
		out[i].Of, out[i].IDs = x.Name(), x.IDs
		if len(x.IDs) > 0 {
			out[i].ID = x.IDs[0]
		}
		out[i].Name = x.Written(out[i].ID)
	}
	return out, nil
}

func (s *Store) facetValues(ctx context.Context, q string, args []any, facet query.Facet) ([]api.FacetValue, error) {
	rs, err := s.db.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rs.Close() }()
	out := []api.FacetValue{}
	for rs.Next() {
		var id int64
		var name string
		var v api.FacetValue
		if err := rs.Scan(&id, &name, &v.Count); err != nil {
			return nil, err
		}
		switch facet {
		case query.FacetStatus:
			v.Value, v.Name = name, statusNames[name]
			if name == "needs_look" {
				v.Value = statusNeeds
			}
		case query.FacetYear:
			v.Value, v.Name = name, name
		default:
			v.Value, v.Name = strconv.FormatInt(id, 10), name
		}
		out = append(out, v)
	}
	return out, rs.Err()
}

func canSeeTrash(p authz.Principal) bool {
	return p.Has(authz.View) && (p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash))
}

// visible is the condition for the documents (table alias d) p may see, out of the
// Trash and, for those who may see it, in it. It is one condition, since a document
// that moves between two reads would be missed by both.
func visible(p authz.Principal) (string, []any) {
	where, args := authz.Visible(p, "d", authz.Live)
	if canSeeTrash(p) {
		trash, trashArgs := authz.Visible(p, "d", authz.InTrash)
		where, args = "("+where+" OR "+trash+")", append(args, trashArgs...)
	}
	return where, args
}

// find loads one document that p may see, in the Trash or out of it.
func (s *Store) find(ctx context.Context, p authz.Principal, id int64) (docRow, error) {
	if !p.Has(authz.View) {
		return docRow{}, ErrNotFound
	}
	where, args := visible(p)
	rows, err := s.queryRows(ctx, p, "SELECT "+rowSelect+rowFrom+" WHERE "+where+" AND d.id = ?", append(args, id), false)
	if err != nil {
		return docRow{}, err
	}
	if len(rows) == 0 {
		return docRow{}, ErrNotFound
	}
	return rows[0], nil
}

// Get returns one document with its history and the actions p may take on it.
// A trashed document is returned too, for those who may see the Trash.
func (s *Store) Get(ctx context.Context, p authz.Principal, id int64) (api.DocumentResponse, error) {
	r, err := s.find(ctx, p, id)
	if err != nil {
		return api.DocumentResponse{}, err
	}
	inTrash := r.trashedAt.Valid
	resp := api.DocumentResponse{
		DocumentRow: r.DocumentRow,
		Note:        r.note,
		File:        api.FileInfo{Name: r.File, Mime: r.mime, SizeBytes: r.SizeBytes},
		InTrash:     inTrash,
		Waiting:     r.waiting,
		TextCut:     r.textCut,
	}
	if inTrash {
		var m trashMarks
		err := s.db.R.QueryRowContext(ctx, "SELECT "+trashColumns+" FROM documents d"+trashJoins+" WHERE d.id = ?", id).Scan(m.dest()...)
		if err != nil {
			return api.DocumentResponse{}, err
		}
		if m.trashed.Valid {
			move, _ := m.move()
			resp.Trash = &move
		}
	}
	resp.Actions = actions(p, inTrash, r.Status)
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return api.DocumentResponse{}, err
	}
	var want []attributes.Attribute
	for _, a := range set {
		if a.On() && added(a) {
			want = append(want, a)
		}
	}
	values, err := s.values(ctx, p, set, want, []int64{id})
	if err != nil {
		return api.DocumentResponse{}, err
	}
	for _, a := range want {
		if v, ok := values[id][a.ID]; ok {
			resp.Attributes = append(resp.Attributes, v)
		}
	}
	if resp.SeeAll, err = s.seeAll(ctx, p, set, r, values[id]); err != nil {
		return api.DocumentResponse{}, err
	}
	if resp.History, err = s.history(ctx, p, id); err != nil {
		return api.DocumentResponse{}, err
	}
	if resp.FiledAlong, err = s.filedAlong(ctx, p, id); err != nil {
		return api.DocumentResponse{}, err
	}
	if inTrash {
		resp.Kept, err = s.keptScan(ctx, p, id)
	} else {
		resp.SecondCopy, err = s.secondCopy(ctx, p, id)
	}
	if err != nil {
		return api.DocumentResponse{}, err
	}
	return resp, nil
}

// seeAll counts, by key, the live documents p may see that share the document's
// value of each attribute holding one name or an account.
func (s *Store) seeAll(ctx context.Context, p authz.Principal, set attributes.Set, r docRow, values map[int64]api.AttributeValue) (map[string]int, error) {
	out := map[string]int{}
	where, args := query.Where(p, query.Filter{Which: authz.Live}, "d", query.FacetNone)
	for _, a := range set {
		if !a.On() || a.Kind != attributes.One && a.Kind != attributes.ID {
			continue
		}
		var value int64
		switch v := values[a.ID]; {
		case a.Builtin == "sender" && r.Sender != nil:
			value = r.Sender.ID
		case a.Builtin == "type" && r.Type != nil:
			value = r.Type.ID
		case v.Account != nil:
			value = v.Account.ValueID
		case len(v.Refs) > 0:
			value = v.Refs[0].ID
		default:
			continue
		}
		var n int
		err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+where+
			" AND d.id IN (SELECT document_id FROM "+a.Source().Links+" WHERE value_id = ?)", append(slices.Clone(args), value)...).Scan(&n)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			out[a.Key] = n
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func actions(p authz.Principal, inTrash bool, status string) []string {
	out := []string{}
	add := func(perm authz.Perm, name string) {
		if p.Has(perm) {
			out = append(out, name)
		}
	}
	if inTrash {
		add(authz.Restore, "restore")
		add(authz.EmptyTrash, "delete_forever")
		return out
	}
	add(authz.View, "view")
	add(authz.Download, "download")
	add(authz.Edit, "edit")
	add(authz.Trash, "trash")
	if status != "processing" {
		add(authz.Edit, "rerun")
	}
	return out
}

// PageText returns the text of one page (1-based; below 1 means the first).
func (s *Store) PageText(ctx context.Context, p authz.Principal, id int64, page int) (api.TextResponse, error) {
	r, err := s.find(ctx, p, id)
	if err != nil {
		return api.TextResponse{}, err
	}
	page = max(page, 1)
	if page > max(r.Pages, 1) {
		return api.TextResponse{}, ErrNotFound
	}
	out := api.TextResponse{Page: page, TotalPages: r.Pages, Ranges: [][2]int{}}
	err = s.db.R.QueryRowContext(ctx, "SELECT text FROM pages WHERE document_id = ? AND page = ?", id, page).Scan(&out.Text)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return api.TextResponse{}, err
	}
	return out, nil
}

// maxTrash caps the Trash listing.
const maxTrash = 1000

// Trash lists the trashed documents p may see, newest first.
func (s *Store) Trash(ctx context.Context, p authz.Principal) (api.TrashResponse, error) {
	out, _, err := s.TrashPage(ctx, p, "", maxTrash)
	return out, err
}

// refNames turns a stored history value (a name, or an {id, name} object, or a
// list of either) into names.
func refNames(raw sql.NullString) []string {
	if !raw.Valid || raw.String == "" {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(raw.String), &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case string:
			if t != "" {
				out = append(out, t)
			}
		case float64:
			out = append(out, strconv.FormatFloat(t, 'f', -1, 64))
		case map[string]any:
			if n, ok := t["name"].(string); ok && n != "" {
				out = append(out, n)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

func describe(kind, field string, oldV, newV sql.NullString) string {
	o, n := refNames(oldV), refNames(newV)
	switch kind {
	case "created":
		if len(n) > 0 {
			return n[0]
		}
		return "Filed"
	case "reread":
		return "Read the pages again"
	case "reclassify":
		return "Classified again"
	}
	if field == fieldCopy {
		return readCopyNote(newV).words()
	}
	if field == "trash" {
		return "Moved to Trash"
	}
	if field == fieldRestored {
		return "Put back"
	}
	if field == "confirmed" {
		return "Marked as looking right"
	}
	if note, ok := readNoDateNote(field, newV); ok {
		return note.words()
	}
	if field == "date" && len(n) == 1 && n[0] == noDateMark {
		return "Marked as having no date"
	}
	if l, ok := ListFields[field]; ok {
		return listWords(field, l, o, n)
	}
	if field == "date" {
		o, n = longDates(o), longDates(n)
	}
	return setWords(field, o, n)
}

// describeAttribute is describe for an entry of an attribute, which word calls
// by the name it has now.
func describeAttribute(word string, a attributes.Attribute, oldV, newV sql.NullString) string {
	o, n := refNames(oldV), refNames(newV)
	switch a.Kind {
	case attributes.Several:
		field := attributes.HistoryField(a.Key)
		l, ok := ListFields[field]
		if !ok || l.Many != word {
			l = ListField{Many: word}
		}
		return listWords(field, l, o, n)
	case attributes.Date:
		o, n = longDates(o), longDates(n)
	case attributes.Amount:
		o, n = amountWords(oldV), amountWords(newV)
	case attributes.ID:
		// Where only further IDs went on or came off the account, name those.
		if slices.Equal(o, n) {
			if put := joinedOf(newV); len(put) > 0 {
				return "Added " + joined(put) + " to " + word
			}
			if took := joinedOf(oldV); len(took) > 0 {
				return "Removed " + joined(took) + " from " + word
			}
			// A merge leaves each document the ID it had, on the other account.
			if movedByList(oldV, newV) {
				return "Its " + word + " was merged with another"
			}
		}
	}
	return setWords(word, o, n)
}

// movedByList reports whether a change to a list took the document from one
// value to another.
func movedByList(oldV, newV sql.NullString) bool {
	var was, is nameRef
	_ = json.Unmarshal([]byte(oldV.String), &was)
	_ = json.Unmarshal([]byte(newV.String), &is)
	return was.ByList && is.ID != 0 && is.ID != was.ID
}

func amountWords(v sql.NullString) []string {
	var a amountRef
	if !v.Valid || json.Unmarshal([]byte(v.String), &a) != nil {
		return nil
	}
	return []string{money.Format(a.Amount, a.Currency)}
}

// listWords says which names a change of a list added and removed.
func listWords(field string, l ListField, o, n []string) string {
	var parts []string
	if added := without(n, o); len(added) > 0 {
		parts = append(parts, "Added "+l.named(added, "to"))
	}
	if removed := without(o, n); len(removed) > 0 {
		verb := "Removed "
		if len(parts) > 0 {
			verb = "removed "
		}
		parts = append(parts, verb+l.named(removed, "from"))
	}
	// An answer that left the people as they were records no difference.
	if len(parts) == 0 && field == "person" {
		if len(n) == 0 {
			return "Said it is about nobody"
		}
		return "Said it is about " + joined(n)
	}
	return strings.Join(parts, ", ")
}

// setWords says how a single value changed.
func setWords(field string, o, n []string) string {
	on, nn := strings.Join(o, ", "), strings.Join(n, ", ")
	switch {
	case on == "" && nn == "":
		return "Changed " + field
	case on == "":
		return "Set " + field + " to " + nn
	case nn == "":
		return "Cleared " + field + " (was " + on + ")"
	}
	return "Changed " + field + " from " + on + " to " + nn
}

// TookBackAnswer is what an answer about the people reads as once taken back.
const TookBackAnswer = "Took back the answer about people"

// SamePeople reports whether an entry of field left the people as they were, so
// that all it changed is whether a person had chosen them.
func SamePeople(field string, old, new sql.NullString) bool {
	o, n := refNames(old), refNames(new)
	return field == "person" && len(without(n, o)) == 0 && len(without(o, n)) == 0
}

// longDates writes dates as the pages do; anything else is left as it is.
func longDates(values []string) []string {
	for i, v := range values {
		if t, err := time.Parse(time.DateOnly, v); err == nil {
			values[i] = t.Format("2 Jan 2006")
		}
	}
	return values
}

func without(names, drop []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(drop, n) })
}

// named is "tag a", or "tags a, b and c"; for people "a to people", or "a, b
// and c to people", with link for the "to".
func (l ListField) named(names []string, link string) string {
	all, what := joined(names), l.One
	if len(names) > 1 {
		what = l.Many
	}
	if l.One == "" {
		return all + " " + link + " " + l.Many
	}
	return what + " " + all
}

// joined is "a", or "a, b and c".
func joined(names []string) string {
	last := len(names) - 1
	if last == 0 {
		return names[0]
	}
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

func (s *Store) history(ctx context.Context, p authz.Principal, id int64) ([]api.HistoryEntry, error) {
	log, err := readLog(ctx, s.db.R, id)
	if err != nil {
		return nil, err
	}
	seen, seenArgs := CopyEntryVisible(p, "h")
	shown, err := s.ids(ctx, "SELECT h.id FROM history h WHERE h.document_id = ? AND h.field = '"+fieldCopy+"' AND "+seen, append([]any{id}, seenArgs...)...)
	if err != nil {
		return nil, err
	}
	out := []api.HistoryEntry{}
	for _, h := range log.entries {
		if h.field == fieldCopy && !slices.Contains(shown, h.id) {
			continue
		}
		of := h.field
		if of == fieldSplit {
			var s splitRef
			_ = json.Unmarshal([]byte(h.new.String), &s)
			of = s.Attribute
		}
		a, attribute := log.attrs.ByKey(attributes.KeyOfHistoryField(of))
		if attribute && !a.On() {
			continue
		}
		var unsure string
		if h.field == fieldUnsure {
			var note unsureNote
			_ = json.Unmarshal([]byte(h.new.String), &note)
			if unsure = unsureWords(log.attrs, note); unsure == "" {
				continue
			}
		}
		e := api.HistoryEntry{ID: h.id, Kind: "edit", Who: h.who, ByClaude: h.via, At: stamp(h.at), Undone: h.undone.Valid,
			CanUndo: log.refuse(p, h) == nil}
		if h.field == "created" || h.field == "reread" || h.field == "reclassify" {
			e.Kind = h.field
		} else {
			e.Field = h.field
		}
		if !h.uid.Valid && !h.via {
			e.Who = "Archive"
		}
		if h.field == fieldUnsure {
			e.What = unsure
		} else if h.field == fieldSplit {
			e.What = "Its " + log.attrs.Word(of) + " was split off another"
		} else if attribute {
			e.What = describeAttribute(log.attrs.Word(h.field), a, h.old, h.new)
		} else {
			e.What = describe(e.Kind, h.field, h.old, h.new)
		}
		switch {
		case h.note != "" && h.field == "confirmed":
			e.What = h.note // nobody looked at it
		case h.note != "":
			e.What += ". " + h.note
		}
		// Claude gives no answer of its own: with the mark there before, it took one back.
		if h.via && SamePeople(h.field, h.old, h.new) {
			var chosen bool
			if err := s.db.R.QueryRowContext(ctx, "SELECT was_set IS 1 FROM history WHERE id = ?", h.id).Scan(&chosen); err != nil {
				return nil, err
			}
			if chosen {
				e.What = strings.TrimSuffix(TookBackAnswer, "people") + log.attrs.Word(h.field)
			}
		}
		if h.field == fieldCopy {
			n := readCopyNote(h.new)
			e.Answer, e.Left = n.Answer, n.Left
		}
		hideCollections(p, h.field, h.old, h.new, &e)
		out = append(out, e)
	}
	return out, nil
}

// ids reads a query of one column of ids.
func (s *Store) ids(ctx context.Context, q string, args ...any) ([]int64, error) {
	var out []int64
	err := s.each(ctx, q, args, func(scan func(...any) error) error {
		var id int64
		err := scan(&id)
		out = append(out, id)
		return err
	})
	return out, err
}
