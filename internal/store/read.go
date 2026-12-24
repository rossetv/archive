package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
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
	rs, err := s.db.R.QueryContext(ctx, sqlText, args...)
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
		rows = append(rows, r)
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	if err := s.fillList(ctx, rows, ListFields["tags"], func(r *docRow) *[]api.Ref { return &r.Tags }); err != nil {
		return nil, err
	}
	if err := s.fillList(ctx, rows, ListFields["person"], func(r *docRow) *[]api.Ref { return &r.People }); err != nil {
		return nil, err
	}
	return rows, nil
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

	extra := searchClause(f)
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
			rows[i].Match = &api.Match{Text: h.Text, Ranges: orEmpty(h.Ranges), Page: h.Page}
		}
	}
	return nil
}

// searchClause returns the clause that restricts a query to the documents that
// match f.Q, which lists, counts and facets share.
func searchClause(f query.Filter) []query.Clause {
	if f.Q == "" {
		return nil
	}
	c, ok := search.MatchClause(f.Q)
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
	match, ok := search.MatchClause(f.Q)
	if f.Q == "" || !ok {
		return searchClause(f), nil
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

// Facets returns the filter choices with counts, each facet ignoring its own
// selection, over the live documents p may see.
func (s *Store) Facets(ctx context.Context, p authz.Principal, f query.Filter) (api.FacetsResponse, error) {
	var out api.FacetsResponse
	if !p.Has(authz.View) {
		return out, ErrForbidden
	}
	f.Which = authz.Live
	f.Statuses = dbStatuses(f.Statuses)
	extra, err := s.countClause(ctx, p, f)
	if err != nil {
		return out, err
	}
	where, args := query.Where(p, f, "d", query.FacetNone, extra...)
	if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	for facet, dst := range map[query.Facet]*[]api.FacetValue{
		query.FacetStatus: &out.Status, query.FacetYear: &out.Year, query.FacetType: &out.Type,
		query.FacetPerson: &out.Person, query.FacetSender: &out.Sender, query.FacetTag: &out.Tag,
		query.FacetCollection: &out.Collection,
	} {
		q, a, err := query.FacetSQL(p, f, facet, extra...)
		if err != nil {
			return out, err
		}
		vals, err := s.facetValues(ctx, q, a, facet)
		if err != nil {
			return out, err
		}
		*dst = vals
	}
	nd := f
	nd.NoDate, nd.Years = false, nil
	where, args = query.Where(p, nd, "d", query.FacetNone, extra...)
	if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+where+" AND d.doc_date IS NULL", args...).Scan(&out.NoDate); err != nil {
		return out, err
	}
	week := f
	week.AddedWeek = false
	where, args = query.Where(p, week, "d", query.FacetNone, extra...)
	if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+where+" AND "+query.AddedWeekSQL("d"), args...).Scan(&out.AddedWeek); err != nil {
		return out, err
	}
	var first, last sql.NullString
	q, a := query.DateRangeSQL(p, f, extra...)
	if err := s.db.R.QueryRowContext(ctx, q, a...).Scan(&first, &last); err != nil {
		return out, err
	}
	out.FirstDate, out.LastDate = first.String, last.String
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

// find loads one document that p may see, live first and then in the Trash.
func (s *Store) find(ctx context.Context, p authz.Principal, id int64) (docRow, error) {
	if !p.Has(authz.View) {
		return docRow{}, ErrNotFound
	}
	for _, which := range []authz.Which{authz.Live, authz.InTrash} {
		if which == authz.InTrash && !canSeeTrash(p) {
			break
		}
		where, args := query.Where(p, query.Filter{Which: which}, "d", query.FacetNone)
		rows, err := s.queryRows(ctx, p, "SELECT "+rowSelect+rowFrom+" WHERE "+where+" AND d.id = ?", append(args, id), false)
		if err != nil {
			return docRow{}, err
		}
		if len(rows) == 1 {
			return rows[0], nil
		}
	}
	return docRow{}, ErrNotFound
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
		Actions:     actions(p, inTrash, r.Status),
	}
	if resp.History, err = s.history(ctx, p, id); err != nil {
		return api.DocumentResponse{}, err
	}
	return resp, nil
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
	if field == "trash" {
		return "Moved to Trash"
	}
	if field == fieldRestored {
		return "Taken out of the Trash"
	}
	if field == "confirmed" {
		return "Marked as looking right"
	}
	if field == "date" && len(n) == 1 && n[0] == noDateMark {
		return "Marked as having no date"
	}
	if l, ok := ListFields[field]; ok {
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
	if field == "date" {
		o, n = longDates(o), longDates(n)
	}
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
	out := []api.HistoryEntry{}
	for _, h := range log.entries {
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
		e.What = describe(e.Kind, h.field, h.old, h.new)
		// Claude gives no answer of its own: with the mark there before, it took one back.
		if h.via && SamePeople(h.field, h.old, h.new) {
			var chosen bool
			if err := s.db.R.QueryRowContext(ctx, "SELECT was_set IS 1 FROM history WHERE id = ?", h.id).Scan(&chosen); err != nil {
				return nil, err
			}
			if chosen {
				e.What = TookBackAnswer
			}
		}
		hideCollections(p, h.field, h.old, h.new, &e)
		out = append(out, e)
	}
	return out, nil
}
