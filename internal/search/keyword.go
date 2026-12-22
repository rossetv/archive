package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
)

const (
	maxTokens = 12
	// Private-use runes mark highlights in a snippet; they cannot occur in real text.
	hlOpen, hlClose = '\uE000', '\uE001'
	snippetTokens   = 24
	// score ranks an index row; the columns are title, sender, tags, notes, text.
	score = "bm25(fts, 10.0, 4.0, 4.0, 3.0, 1.0)"
)

// Hit is the best match of one document. Page 0 means the title, sender, tags
// or notes matched. Ranges are [start, end) rune offsets into Text.
type Hit struct {
	DocID  int64
	Page   int
	Text   string
	Ranges [][2]int
}

// terms turns what a person typed into safe FTS5 terms: every word quoted, the
// last one a prefix so results follow the typing. It is empty when there is
// nothing to search for.
func terms(q string) []string {
	words := strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
	if len(words) > maxTokens {
		words = words[:maxTokens]
	}
	for i, w := range words {
		words[i] = `"` + w + `"`
	}
	if len(words) > 0 {
		words[len(words)-1] += "*"
	}
	return words
}

// anyTerm matches the index rows (a page, or the details) that hold any word of
// q; which documents hold every word is MatchClause's to say.
func anyTerm(q string) string {
	return strings.Join(terms(q), " OR ")
}

// MatchClause is the filter clause "the document matches q", for the library
// list and facet counts to share with search. Each word may be on any page or
// in the details. ok is false when q has no words.
func MatchClause(q string) (c query.Clause, ok bool) {
	var all []string
	for _, t := range terms(q) {
		all = append(all, fmt.Sprintf("d.id IN (SELECT rowid / %d FROM fts WHERE fts MATCH ?)", pageStride))
		c.Args = append(c.Args, t)
	}
	c.SQL = strings.Join(all, " AND ")
	return c, len(all) > 0
}

// Rank orders every document p may see that matches f (including f.Q) by
// relevance, best first. The title weighs most.
func Rank(ctx context.Context, r DBTX, p authz.Principal, f query.Filter) ([]int64, error) {
	c, ok := MatchClause(f.Q)
	if !ok {
		return nil, nil
	}
	where, args := query.Where(p, f, "d", query.FacetNone, c)
	rows, err := r.QueryContext(ctx, fmt.Sprintf(`
		WITH m AS MATERIALIZED (
			SELECT rowid / %d AS did, %s AS score FROM fts WHERE fts MATCH ?),
		g AS MATERIALIZED (SELECT did, MIN(score) AS score FROM m GROUP BY did)
		SELECT d.id
		FROM g CROSS JOIN documents d ON d.id = g.did
		WHERE %s
		ORDER BY g.score, d.id`, pageStride, score, where), append([]any{anyTerm(f.Q)}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("search: rank: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("search: rank: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: rank: %w", err)
	}
	return ids, nil
}

// Snippets gives, for each of ids that holds a word of q, its best matching
// line: from a page if any page matches, else from the details. It does not
// check scope: the ids must come from a scoped read.
func Snippets(ctx context.Context, r DBTX, q string, ids []int64) (map[int64]Hit, error) {
	expr := anyTerm(q)
	if expr == "" || len(ids) == 0 {
		return nil, nil
	}
	args := []any{expr}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := r.QueryContext(ctx, fmt.Sprintf(`SELECT rowid, %s FROM fts WHERE fts MATCH ? AND rowid / %d IN (%s)`,
		score, pageStride, marks(len(ids))), args...)
	if err != nil {
		return nil, fmt.Errorf("search: best row: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type row struct {
		rid   int64
		score float64
	}
	best := make(map[int64]row, len(ids))
	for rows.Next() {
		var n row
		if err := rows.Scan(&n.rid, &n.score); err != nil {
			return nil, fmt.Errorf("search: best row: %w", err)
		}
		o, seen := best[n.rid/pageStride]
		onPage, wasOnPage := n.rid%pageStride > 0, o.rid%pageStride > 0
		if !seen || (onPage && !wasOnPage) || (onPage == wasOnPage && n.score < o.score) {
			best[n.rid/pageStride] = n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: best row: %w", err)
	}
	if len(best) == 0 {
		return nil, nil
	}
	// One pass over the matches for every snippet: a rowid test next to MATCH is not an index lookup.
	sargs := []any{string(hlOpen), string(hlClose), snippetTokens, expr}
	for _, b := range best {
		sargs = append(sargs, b.rid)
	}
	srows, err := r.QueryContext(ctx, `SELECT rowid, snippet(fts, -1, ?, ?, '…', ?) FROM fts WHERE fts MATCH ? AND rowid IN (`+marks(len(best))+`)`, sargs...)
	if err != nil {
		return nil, fmt.Errorf("search: snippet: %w", err)
	}
	defer func() { _ = srows.Close() }()
	hits := make(map[int64]Hit, len(best))
	for srows.Next() {
		var rid int64
		var s string
		if err := srows.Scan(&rid, &s); err != nil {
			return nil, fmt.Errorf("search: snippet: %w", err)
		}
		h := Hit{DocID: rid / pageStride, Page: int(rid % pageStride)}
		h.Text, h.Ranges = splitMarks(s)
		hits[h.DocID] = h
	}
	if err := srows.Err(); err != nil {
		return nil, fmt.Errorf("search: snippet: %w", err)
	}
	return hits, nil
}

func marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// Search is Rank and Snippets together: one page of hits, best first.
func Search(ctx context.Context, r DBTX, p authz.Principal, f query.Filter, limit, offset int) ([]Hit, error) {
	ids, err := Rank(ctx, r, p, f)
	if err != nil {
		return nil, err
	}
	ids = ids[min(offset, len(ids)):]
	ids = ids[:min(limit, len(ids))]
	found, err := Snippets(ctx, r, f.Q, ids)
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for _, id := range ids {
		hits = append(hits, found[id])
	}
	return hits, nil
}

// Count is how many documents p may see match f (including f.Q).
func Count(ctx context.Context, r DBTX, p authz.Principal, f query.Filter) (int, error) {
	c, ok := MatchClause(f.Q)
	if !ok {
		return 0, nil
	}
	where, args := query.Where(p, f, "d", query.FacetNone, c)
	var n int
	if err := r.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents d WHERE `+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("search: count: %w", err)
	}
	return n, nil
}

// PageRanges returns the text of one page and the ranges of q's words in it.
// It does not check scope: the caller must already have loaded the document
// through a scoped read.
func PageRanges(ctx context.Context, r DBTX, docID int64, page int, q string) (string, [][2]int, error) {
	expr := anyTerm(q)
	if expr == "" {
		return "", nil, nil
	}
	var s string
	err := r.QueryRowContext(ctx, `SELECT highlight(fts, 4, ?, ?) FROM fts WHERE fts MATCH ? AND rowid = ?`,
		string(hlOpen), string(hlClose), expr, docID*pageStride+int64(page)).Scan(&s)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, nil
		}
		return "", nil, fmt.Errorf("search: highlight: %w", err)
	}
	t, rg := splitMarks(s)
	return t, rg, nil
}

// splitMarks removes the highlight markers and returns the rune ranges they enclosed.
func splitMarks(s string) (string, [][2]int) {
	var b strings.Builder
	ranges := [][2]int{}
	n, start := 0, -1
	for _, r := range s {
		switch r {
		case hlOpen:
			start = n
		case hlClose:
			if start >= 0 && n > start {
				ranges = append(ranges, [2]int{start, n})
			}
			start = -1
		default:
			b.WriteRune(r)
			n++
		}
	}
	return b.String(), ranges
}
