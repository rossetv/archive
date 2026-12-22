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
)

// Hit is the best match of one document. Page 0 means the title, sender, tags
// or notes matched. Ranges are [start, end) rune offsets into Text.
type Hit struct {
	DocID  int64
	Page   int
	Text   string
	Ranges [][2]int
}

// MatchExpr turns what a person typed into a safe FTS5 expression: every word
// quoted, the last one a prefix so results follow the typing. It returns ""
// when there is nothing to search for.
func MatchExpr(q string) string {
	words := strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
	if len(words) > maxTokens {
		words = words[:maxTokens]
	}
	for i, w := range words {
		words[i] = `"` + w + `"`
	}
	if len(words) == 0 {
		return ""
	}
	words[len(words)-1] += "*"
	return strings.Join(words, " ")
}

// MatchClause is the filter clause "the document matches q", for the library
// list and facet counts to share with search. ok is false when q has no words.
func MatchClause(q string) (c query.Clause, ok bool) {
	expr := MatchExpr(q)
	if expr == "" {
		return query.Clause{}, false
	}
	return query.Clause{
		SQL:  fmt.Sprintf("d.id IN (SELECT rowid / %d FROM fts WHERE fts MATCH ?)", pageStride),
		Args: []any{expr},
	}, true
}

// Search ranks the documents p may see that match f (including f.Q) by
// relevance, best first, one hit per document. The title weighs most.
func Search(ctx context.Context, r DBTX, p authz.Principal, f query.Filter, limit, offset int) ([]Hit, error) {
	expr := MatchExpr(f.Q)
	if expr == "" {
		return nil, nil
	}
	where, args := query.Where(p, f, "d", query.FacetNone)
	args = append([]any{expr}, args...)
	args = append(args, limit, offset)
	rows, err := r.QueryContext(ctx, fmt.Sprintf(`
		WITH m AS MATERIALIZED (
			SELECT rowid AS rid, rowid / %d AS did, bm25(fts, 10.0, 4.0, 4.0, 3.0, 1.0) AS score FROM fts WHERE fts MATCH ?),
		g AS MATERIALIZED (SELECT did, rid, MIN(score) AS score FROM m GROUP BY did)
		SELECT d.id, g.rid, g.score
		FROM g CROSS JOIN documents d ON d.id = g.did
		WHERE %s
		ORDER BY g.score, d.id
		LIMIT ? OFFSET ?`, pageStride, where), args...)
	if err != nil {
		return nil, fmt.Errorf("search: rank: %w", err)
	}
	var hits []Hit
	var rids []int64
	for rows.Next() {
		var id, rid int64
		var score float64
		if err := rows.Scan(&id, &rid, &score); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("search: rank: %w", err)
		}
		hits = append(hits, Hit{DocID: id, Page: int(rid % pageStride)})
		rids = append(rids, rid)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("search: rank: %w", err)
	}
	_ = rows.Close()
	if len(hits) == 0 {
		return nil, nil
	}
	// One pass over the matches for every snippet: a rowid test next to MATCH is not an index lookup.
	marks := strings.TrimSuffix(strings.Repeat("?,", len(rids)), ",")
	sargs := []any{string(hlOpen), string(hlClose), snippetTokens, expr}
	for _, rid := range rids {
		sargs = append(sargs, rid)
	}
	srows, err := r.QueryContext(ctx, `SELECT rowid, snippet(fts, -1, ?, ?, '…', ?) FROM fts WHERE fts MATCH ? AND rowid IN (`+marks+`)`, sargs...)
	if err != nil {
		return nil, fmt.Errorf("search: snippet: %w", err)
	}
	defer func() { _ = srows.Close() }()
	byRid := make(map[int64]int, len(rids))
	for i, rid := range rids {
		byRid[rid] = i
	}
	for srows.Next() {
		var rid int64
		var s string
		if err := srows.Scan(&rid, &s); err != nil {
			return nil, fmt.Errorf("search: snippet: %w", err)
		}
		i := byRid[rid]
		hits[i].Text, hits[i].Ranges = splitMarks(s)
	}
	if err := srows.Err(); err != nil {
		return nil, fmt.Errorf("search: snippet: %w", err)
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
	expr := MatchExpr(q)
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
