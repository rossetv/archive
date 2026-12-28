package search

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
)

// minMended is the shortest word that is put right: a slip from a shorter one
// reads as almost anything.
const minMended = 3

// NearestWord gives the word nearest to a word that starts none in the
// documents p may see, out of the words those documents hold. ok is false when
// word is found as it is, or when nothing is near enough.
func NearestWord(ctx context.Context, r DBTX, p authz.Principal, word string) (near string, ok bool, err error) {
	ws := splitWords(word)
	if len(ws) != 1 || hasDigit(ws[0]) || utf8.RuneCountInString(ws[0].text) < minMended {
		return "", false, nil
	}
	if n, err := Count(ctx, r, p, query.Filter{Q: word}); err != nil || n > 0 {
		return "", false, err
	}
	typed := []rune(unaccented(ws[0].text))
	most := 1
	if len(typed) > 6 {
		most = 2
	}
	rows, err := r.QueryContext(ctx, `SELECT term FROM fts_words WHERE term >= ? AND term < ? AND length(term) BETWEEN ? AND ? ORDER BY term`,
		string(typed[0]), string(typed[0]+1), len(typed)-most, len(typed)+most)
	if err != nil {
		return "", false, fmt.Errorf("search: words: %w", err)
	}
	defer func() { _ = rows.Close() }()
	terms := make([][]string, most+1) // by the slips between
	for rows.Next() {
		var term string
		if err := rows.Scan(&term); err != nil {
			return "", false, fmt.Errorf("search: words: %w", err)
		}
		if slices.ContainsFunc([]rune(term), unicode.IsDigit) {
			continue
		}
		if n := slips(typed, []rune(term)); n <= most {
			terms[n] = append(terms[n], term)
		}
	}
	if err := rows.Err(); err != nil {
		return "", false, fmt.Errorf("search: words: %w", err)
	}
	_ = rows.Close()
	// How often a word stands in the whole archive would tell of documents out
	// of reach, so only those p may see are counted.
	for _, level := range terms {
		best := 0
		for _, term := range level {
			n, err := holding(ctx, r, p, term)
			if err != nil {
				return "", false, err
			}
			if n > best {
				near, best = term, n
			}
		}
		if best > 0 {
			return near, true, nil
		}
	}
	return "", false, nil
}

// HoldsWord reports whether a live document p may see holds word itself, not
// only a longer word that starts with it.
func HoldsWord(ctx context.Context, r DBTX, p authz.Principal, word string) (bool, error) {
	n, err := holding(ctx, r, p, strings.ReplaceAll(word, `"`, `""`))
	return n > 0, err
}

// holding is how many live documents p may see hold term, whole.
func holding(ctx context.Context, r DBTX, p authz.Principal, term string) (int, error) {
	where, args := query.Where(p, query.Filter{Which: authz.Live}, "d", query.FacetNone, query.Clause{
		SQL:  fmt.Sprintf("d.id IN (SELECT rowid / %d FROM fts WHERE fts MATCH ?)", pageStride),
		Args: []any{`"` + term + `"`},
	})
	var n int
	if err := r.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents d WHERE `+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("search: count word: %w", err)
	}
	return n, nil
}

// slips is how many letters must be added, dropped, changed or swapped with the
// next to make b of a.
func slips(a, b []rune) int {
	var before, row []int
	last := make([]int, len(b)+1)
	for j := range last {
		last[j] = j
	}
	for i := 1; i <= len(a); i++ {
		row = make([]int, len(b)+1)
		row[0] = i
		for j := 1; j <= len(b); j++ {
			change := 1
			if a[i-1] == b[j-1] {
				change = 0
			}
			row[j] = min(last[j]+1, row[j-1]+1, last[j-1]+change)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				row[j] = min(row[j], before[j-2]+1)
			}
		}
		before, last = last, row
	}
	return last[len(b)]
}
