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
	"github.com/rossetv/archive/internal/limits"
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
	return rows, s.fillTags(ctx, rows)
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
		rows, next, err = s.bestPage(ctx, p, where, args, ranked, cur, limit)
	} else {
		rows, next, err = s.sortedPage(ctx, p, where, args, srt, cur, limit)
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

func orEmpty(r [][2]int) [][2]int {
	if r == nil {
		return [][2]int{}
	}
	return r
}

func (s *Store) sortedPage(ctx context.Context, p authz.Principal, where string, args []any, srt query.Sort, cur *query.Cursor, limit int) ([]docRow, string, error) {
	cc, cargs, err := query.CursorClause("d", srt, cur)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if cc != "" {
		where += " AND " + cc
		args = append(slices.Clone(args), cargs...)
	}
	q := "SELECT " + rowSelect + ", CAST(" + query.KeyExpr("d", srt) + " AS TEXT)" + rowFrom +
		" WHERE " + where + " ORDER BY " + query.OrderBy("d", srt) + " LIMIT ?"
	rows, err := s.queryRows(ctx, p, q, append(slices.Clone(args), limit+1), true)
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
func (s *Store) bestPage(ctx context.Context, p authz.Principal, where string, args []any, ranked []int64, cur *query.Cursor, limit int) ([]docRow, string, error) {
	allowed := map[int64]bool{}
	rs, err := s.db.R.QueryContext(ctx, "SELECT d.id FROM documents d WHERE "+where, args...) //nolint:gosec // where is built by query.Where, values travel as arguments
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return nil, "", err
		}
		allowed[id] = true
	}
	if err := rs.Err(); err != nil {
		return nil, "", err
	}
	var order []int64
	for _, id := range ranked {
		if allowed[id] {
			order = append(order, id)
			delete(allowed, id)
		}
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
	extra := searchClause(f)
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
	return p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash)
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
	out := api.TrashResponse{Documents: []api.TrashRow{}}
	if !canSeeTrash(p) {
		return out, ErrForbidden
	}
	where, args := query.Where(p, query.Filter{Which: authz.InTrash}, "d", query.FacetNone)
	if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+where, args...).Scan(&out.Total); err != nil { //nolint:gosec // where is built by query.Where
		return out, err
	}
	//nolint:gosec // where is built by query.Where
	q := `SELECT d.id, d.title, d.doc_date, d.sender_id, s.name, d.type_id, t.name,
		d.mime, d.trashed_at, d.trashed_via_claude, COALESCE(NULLIF(u.name, ''), u.email, '')
		FROM documents d LEFT JOIN senders s ON s.id = d.sender_id LEFT JOIN types t ON t.id = d.type_id
		LEFT JOIN users u ON u.id = d.trashed_by
		WHERE ` + where + ` ORDER BY d.trashed_at DESC, d.id DESC LIMIT ?`
	rs, err := s.db.R.QueryContext(ctx, q, append(args, maxTrash)...)
	if err != nil {
		return out, err
	}
	defer func() { _ = rs.Close() }()
	now := s.Now()
	for rs.Next() {
		var (
			r            api.TrashRow
			date         sql.NullString
			sID, tID     sql.NullInt64
			sName, tName sql.NullString
			mime         string
			trashed      int64
			viaClaude    bool
		)
		if err := rs.Scan(&r.ID, &r.Title, &date, &sID, &sName, &tID, &tName, &mime, &trashed, &viaClaude, &r.MovedBy); err != nil {
			return out, err
		}
		if r.MovedBy == "" && !viaClaude {
			r.MovedBy = "a removed user"
		}
		r.Date, r.Sender, r.Type = date.String, ref(sID, sName), ref(tID, tName)
		r.Photo, r.ByClaude, r.MovedAt = strings.HasPrefix(mime, "image/"), viaClaude, stamp(trashed)
		if !viaClaude {
			left := time.Unix(trashed, 0).Add(limits.TrashRetention).Sub(now)
			days := max(int((left+24*time.Hour-1)/(24*time.Hour)), 0)
			r.DaysLeft = &days
		}
		out.Documents = append(out.Documents, r)
	}
	return out, rs.Err()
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
	if field == "confirmed" {
		return "Marked as looking right"
	}
	if field == "date" && len(n) == 1 && n[0] == noDateMark {
		return "Marked as having no date"
	}
	if field == "tags" {
		var parts []string
		for _, t := range n {
			if !slices.Contains(o, t) {
				parts = append(parts, "Added tag "+t)
			}
		}
		for _, t := range o {
			if !slices.Contains(n, t) {
				parts = append(parts, "Removed tag "+t)
			}
		}
		return strings.Join(parts, ", ")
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
	return field + " changed from " + on + " to " + nn
}

func (s *Store) history(ctx context.Context, p authz.Principal, id int64) ([]api.HistoryEntry, error) {
	rs, err := s.db.R.QueryContext(ctx, `SELECT h.id, h.at, h.field, h.old, h.new, h.via_claude, h.undone_at,
		h.user_id, COALESCE(NULLIF(u.name, ''), u.email, '')
		FROM history h LEFT JOIN users u ON u.id = h.user_id
		WHERE h.document_id = ? AND h.field <> 'settled' ORDER BY h.at DESC, h.id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rs.Close() }()
	out := []api.HistoryEntry{}
	replaced := map[string]bool{}
	for rs.Next() {
		var (
			e      api.HistoryEntry
			at     int64
			field  string
			oldV   sql.NullString
			newV   sql.NullString
			undone sql.NullInt64
			uid    sql.NullInt64
			via    bool
		)
		if err := rs.Scan(&e.ID, &at, &field, &oldV, &newV, &via, &undone, &uid, &e.Who); err != nil {
			return nil, err
		}
		e.Kind = "edit"
		if field == "created" || field == "reread" || field == "reclassify" {
			e.Kind = field
		} else {
			e.Field = field
		}
		if !uid.Valid && !via {
			e.Who = "Archive"
		}
		e.What, e.ByClaude, e.At, e.Undone = describe(e.Kind, field, oldV, newV), via, stamp(at), undone.Valid
		// Entries run newest first: a live later change to the field blocks undoing this one.
		if e.Kind == "edit" && !e.Undone {
			e.CanUndo = p.Has(authz.Edit) && !replaced[field] && field != "confirmed"
			replaced[field] = true
		}
		hideCollections(p, field, oldV, newV, &e)
		out = append(out, e)
	}
	return out, rs.Err()
}
