package search

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/rossetv/archive/internal/db"
)

// Line is a line of a document to show under it, with [start, end) rune ranges
// to mark.
type Line struct {
	Text   string
	Ranges [][2]int
}

var (
	actBy  = regexp.MustCompile(`(?i)\b(pay by|due by|due on|due date|renews? on|expires?|expiry)\b`)
	sumOf  = regexp.MustCompile(`(?i)\b(amount due|total( due| to pay)?|balance( due)?|to pay|net pay|you (owe|pay))\b`)
	money  = regexp.MustCompile(`(?i)[£€$] ?\d|\d ?(zł|€|(eur|gbp|usd|pln|chf)\b)|\b(eur|gbp|usd|pln|chf) ?\d`)
	pence  = regexp.MustCompile(`\d[.,]\d\d\b`)
	broken = regexp.MustCompile(`(\p{L}[-‐])\r?\n(\p{Ll})`)
)

// worth is what a line says that matters whatever was searched for: an amount or
// a day to act by, and whether it is the sum itself.
func worth(line string) int {
	sum := sumOf.MatchString(line)
	n := 0
	if money.MatchString(line) || actBy.MatchString(line) || sum && pence.MatchString(line) {
		n = 2
	}
	if sum {
		n++
	}
	return n
}

// marker marks the words of one search in lines of text.
type marker struct {
	groups  [][]form // of each thing typed
	halves  map[string]bool
	numbers []form // typed in groups, or with a number among them
	singles []form // numbers typed joined
	others  []form // every word that is not part of a number typed
	all     []form
	phrases [][]string // typed in quotes
}

func markerFor(q string) marker {
	m := marker{halves: map[string]bool{}}
	for _, a := range parse(q) {
		if a.phrase != nil {
			// The words a span stands for are compared joined.
			m.groups = append(m.groups, []form{{strings.Join(a.phrase, ""), false}})
			m.phrases = append(m.phrases, a.phrase)
			m.singles = append(m.singles, a.number()...)
			continue
		}
		group := append(slices.Clone(a.forms), a.whole...)
		m.groups = append(m.groups, group)
		m.all = append(m.all, group...)
		for _, s := range a.split {
			for two := range strings.SplitSeq(s.halves, " OR ") {
				m.halves[db.Fold(strings.Trim(two, `"`))] = true
			}
		}
		if slices.ContainsFunc(a.whole, func(f form) bool { return strings.ContainsFunc(f.text, unicode.IsDigit) }) {
			m.numbers = append(m.numbers, a.whole...)
			continue
		}
		m.others = append(m.others, a.forms...)
		// A number typed joined may be printed in groups.
		if f := a.forms[0]; a.whole == nil && len(f.text) >= minEnding && strings.ContainsFunc(f.text, unicode.IsDigit) {
			m.singles = append(m.singles, f)
		}
	}
	return m
}

// mark gives the byte spans of the search's words in line. grouped says the page
// holds a number typed, whole, so that its parts are not marked elsewhere.
func (m marker) mark(line string, grouped bool) [][2]int {
	var spans [][2]int
	words := splitWords(line)
	if grouped {
		singles := slices.DeleteFunc(slices.Clone(m.singles), func(f form) bool {
			found := matcher([]form{f})
			return slices.ContainsFunc(words, func(w word) bool { return found(w.text) })
		})
		spans = withWords(line, withPhrases(line, printed(line, m.numbers, singles), m.phrases), m.others)
	} else {
		spans = withWords(line, withPhrases(line, printed(line, m.all, nil), m.phrases), m.all)
	}
	for i := 1; i < len(words); i++ {
		a, b := words[i-1], words[i]
		if m.halves[db.Fold(a.text+" "+b.text)] {
			spans = append(spans, [2]int{a.at, b.at + len(b.text)})
		}
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Or(a[0]-b[0], b[1]-a[1]) })
	var out [][2]int
	for _, s := range spans {
		if len(out) == 0 || s[0] >= out[len(out)-1][1] {
			out = append(out, s)
		}
	}
	return out
}

// searched is how many of the things typed the spans of line stand for.
func (m marker) searched(line string, spans [][2]int) int {
	if len(spans) == 0 {
		return 0
	}
	n := 0
	for _, g := range m.groups {
		found := matcher(g)
		if slices.ContainsFunc(spans, func(s [2]int) bool {
			ws := splitWords(line[s[0]:s[1]])
			return found(join(ws)) || slices.ContainsFunc(ws, func(w word) bool { return found(w.text) })
		}) {
			n++
		}
	}
	return max(n, 1)
}

// pageLine is a line that may be shown, and what it scores.
type pageLine struct {
	page, at, score int
	text            string
	spans           [][2]int
}

// lines adds to out the lines of a page that may be shown: those worth
// something, never a stock one nor one that only repeats a word of named.
func (m marker) lines(out []pageLine, page int, text string, named map[string]bool) []pageLine {
	text, _ = mended(text, nil)
	text = broken.ReplaceAllString(text, "$1$2")
	grouped := len(printed(text, m.numbers, m.singles)) > 0
	for _, s := range sentences(text) {
		if stock(s) || !slices.ContainsFunc(splitWords(db.Fold(s)), func(w word) bool { return !named[w.text] }) {
			continue
		}
		spans := m.mark(s, grouped)
		// 4 is more than worth can give, so a searched word beats any sum.
		if score := 4*m.searched(s, spans) + worth(s); score > 0 {
			out = append(out, pageLine{page: page, at: len(out), score: score, text: s, spans: spans})
		}
	}
	return out
}

// shown cuts a line to what is shown, without its closing full stop.
func (l pageLine) shown() Line {
	if len(l.spans) == 0 {
		return Line{Text: strings.TrimSuffix(cutPassage(l.text), "."), Ranges: [][2]int{}}
	}
	text, ranges := around(l.text, l.spans[0], l.spans)
	return Line{Text: strings.TrimSuffix(text, "."), Ranges: ranges}
}

// namesOf is the words of a document's title and sender.
func namesOf(ctx context.Context, r DBTX, docID int64) (map[string]bool, error) {
	var names string
	err := r.QueryRowContext(ctx, `SELECT d.title || ' ' || COALESCE(s.name, '') FROM documents d
		LEFT JOIN senders s ON s.id = d.sender_id WHERE d.id = ?`, docID).Scan(&names)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("search: read names: %w", err)
	}
	named := map[string]bool{}
	for _, w := range splitWords(db.Fold(names)) {
		named[w.text] = true
	}
	return named, nil
}

// HelpfulLine is the line of a document that says an amount or a day to act by,
// with nothing marked. ok is false when none on its first five pages does. It
// does not check scope: the id must come from a scoped read.
func HelpfulLine(ctx context.Context, r DBTX, id int64) (Hit, bool, error) {
	named, err := namesOf(ctx, r, id)
	if err != nil {
		return Hit{}, false, err
	}
	// A list asks this of every document on it, so a long one is not read through.
	rows, err := r.QueryContext(ctx, `SELECT rowid, text FROM fts WHERE rowid > ? AND rowid < ? ORDER BY rowid LIMIT 5`,
		id*pageStride, id*pageStride+ownRow)
	if err != nil {
		return Hit{}, false, fmt.Errorf("search: pages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var best pageLine
	var m marker
	// An amount on the line of the sum itself cannot be bettered, so no page after
	// it is read.
	for best.score < 3 && rows.Next() {
		var rid int64
		var text string
		if err := rows.Scan(&rid, &text); err != nil {
			return Hit{}, false, fmt.Errorf("search: pages: %w", err)
		}
		for _, l := range m.lines(nil, int(rid%pageStride), text, named) {
			// The sum alone, with no figure beside it, helps nobody.
			if l.score >= 2 && l.score > best.score {
				best = l
			}
		}
	}
	if err := rows.Err(); err != nil {
		return Hit{}, false, fmt.Errorf("search: pages: %w", err)
	}
	if best.score == 0 {
		return Hit{}, false, nil
	}
	l := best.shown()
	return Hit{DocID: id, Page: best.page, Text: l.Text, Ranges: l.Ranges}, true, nil
}

// bestRows is, for each of ids that holds a word of expr, the row that matches
// it best: a page if any page matches, else the details.
func bestRows(ctx context.Context, r DBTX, expr string, ids []int64) (map[int64]int64, error) {
	args := []any{expr, expr}
	for _, id := range ids {
		args = append(args, id)
	}
	// The row of typed names is no page and has nothing to show.
	rows, err := r.QueryContext(ctx, fmt.Sprintf(`SELECT rid, score FROM (%s) WHERE rid / %d IN (%s) AND rid %% %d <> %d`,
		matches, pageStride, marks(len(ids)), pageStride, ownRow), args...)
	if err != nil {
		return nil, fmt.Errorf("search: best row: %w", err)
	}
	defer func() { _ = rows.Close() }()
	best, scores := map[int64]int64{}, map[int64]float64{}
	for rows.Next() {
		var rid int64
		var score float64
		if err := rows.Scan(&rid, &score); err != nil {
			return nil, fmt.Errorf("search: best row: %w", err)
		}
		id := rid / pageStride
		old, seen := best[id]
		onPage, wasOnPage := rid%pageStride > 0, old%pageStride > 0
		if !seen || onPage && !wasOnPage || onPage == wasOnPage && score < scores[id] {
			best[id], scores[id] = rid, score
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: best row: %w", err)
	}
	return best, nil
}

// Lines gives, for each of ids that holds a word of q, the one or two lines of
// its best page that help, in the page's order. Where the words stand only in
// the title or other details it is the line with an amount or a day to act by,
// unmarked, and a document without one has none. It does not check scope: the
// ids must come from a scoped read.
func Lines(ctx context.Context, r DBTX, q string, ids []int64) (map[int64]Hit, error) {
	expr := anyTerm(q)
	if expr == "" || len(ids) == 0 {
		return nil, nil
	}
	best, err := bestRows(ctx, r, expr, ids)
	if err != nil {
		return nil, err
	}
	m := markerFor(q)
	hits := make(map[int64]Hit, len(best))
	for id, rid := range best {
		var found []pageLine
		if page := int(rid % pageStride); page > 0 {
			var text string
			if err := r.QueryRowContext(ctx, `SELECT text FROM fts WHERE rowid = ?`, rid).Scan(&text); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("search: page text: %w", err)
			}
			named, err := namesOf(ctx, r, id)
			if err != nil {
				return nil, err
			}
			found = m.lines(nil, page, text, named)
		}
		if !slices.ContainsFunc(found, func(l pageLine) bool { return len(l.spans) > 0 }) {
			h, ok, err := HelpfulLine(ctx, r, id)
			if err != nil {
				return nil, err
			}
			if ok {
				hits[id] = h
			}
			continue
		}
		slices.SortStableFunc(found, func(a, b pageLine) int { return b.score - a.score })
		keep := min(2, len(found))
		// A line with the word and an amount or a day needs no other beside it.
		if worth(found[0].text) >= 2 {
			keep = 1
		}
		found = found[:keep]
		slices.SortFunc(found, func(a, b pageLine) int { return a.at - b.at })
		first := found[0].shown()
		h := Hit{DocID: id, Page: found[0].page, Text: first.Text, Ranges: first.Ranges}
		if len(found) > 1 {
			more := found[1].shown()
			h.More = &more
		}
		hits[id] = h
	}
	return hits, nil
}
