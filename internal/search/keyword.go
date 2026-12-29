package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

const (
	maxTokens = 12
	// Private-use runes mark highlights in a snippet; they cannot occur in real text.
	hlOpen, hlClose = '\uE000', '\uE001'
	snippetTokens   = 24
	// matches is every index row that matches, in either table, with its score;
	// the columns of fts are title, sender, tags, notes and text.
	matches = `SELECT rowid AS rid, bm25(fts, 10.0, 4.0, 4.0, 3.0, 1.0) AS score FROM fts WHERE fts MATCH ?
		UNION ALL SELECT rowid, bm25(fts_extra, 2.0) FROM fts_extra WHERE fts_extra MATCH ?`
)

// Hit is the best match of one document: the line to show for it, and a second
// in More. Page 0 means there is no line of a page. Ranges are [start, end) rune
// offsets into Text.
type Hit struct {
	DocID  int64
	Page   int
	Text   string
	Ranges [][2]int
	More   *Line
}

// asked is one thing typed: a word, or words that may also be written as one.
type asked struct {
	words  []string // FTS5 terms, each of which the document must hold
	joined string   // the term for them written as one, if there is more than one
	forms  []form   // every token the words look for
	whole  []form   // and those for them written as one
	split  []split  // the words that are also looked for as two
	// The terms, and their tokens, by which a title or a name lifts a paper:
	// none for a small word, which lifts only as lifting says.
	lifts  []string
	lifted []form
	phrase []string // the words, if they were typed in quotes; forms and whole are then empty
}

// split is one word's terms as typed, and as the two words it may be printed as.
type split struct{ word, halves string }

// parse turns what a person typed into safe FTS5 terms: every word quoted, and
// a prefix when it is the one being typed or a word long enough to mean
// something. Words in quotes are one phrase, found only as it stands.
// It is empty when there is nothing to search for.
func parse(q string) []asked {
	var out []asked
	at, room := 0, maxTokens
	loose := func(to int, typing bool) {
		ws := tokens(q[at:to])
		ws = ws[:min(len(ws), room)]
		room -= len(ws)
		out = append(out, parseWords(ws, typing)...)
	}
	for _, p := range query.Phrases(q) {
		loose(p[0], false)
		if a, ok := parsePhrase(q[p[0]:p[1]]); ok && room > 0 {
			out = append(out, a)
			room--
		}
		at = p[1]
	}
	loose(len(q), true)
	return out
}

// tokens are the words of s that the index holds something of.
func tokens(s string) []word {
	return slices.DeleteFunc(splitWords(s), func(w word) bool { return !strings.ContainsFunc(w.text, indexed) })
}

func parsePhrase(s string) (a asked, ok bool) {
	for _, w := range tokens(s) {
		// In small letters no word of it reads as the OR between terms.
		a.phrase = append(a.phrase, strings.ToLower(w.text))
	}
	if len(a.phrase) == 0 {
		return a, false
	}
	text := strings.Join(a.phrase, " ")
	a.words = []string{`"` + text + `"`}
	if len(a.phrase) > 1 || !small(text) {
		a.lifts, a.lifted = a.words, []form{{text, false}}
	}
	return a, true
}

// number is the phrase, if it is one number typed joined: it may be printed in groups.
func (a asked) number() []form {
	if len(a.phrase) == 1 && len(a.phrase[0]) >= minEnding && strings.ContainsFunc(a.phrase[0], unicode.IsDigit) {
		return []form{{a.phrase[0], false}}
	}
	return nil
}

// parseWords is parse for words out of quotes; typing says the last of them may
// not be finished.
func parseWords(ws []word, typing bool) []asked {
	var groups [][]word
	for _, run := range chains(ws, numbered(func(string) bool { return true })) {
		if slices.ContainsFunc(run, hasDigit) {
			groups = append(groups, run)
		} else {
			groups = append(groups, chains(run, punctuated)...)
		}
	}
	var out []asked
	n := 0
	for _, g := range groups {
		var a asked
		for _, w := range g {
			n++
			t, fs := term(w.text, typing && n == len(ws)), forms(w.text, typing && n == len(ws))
			// Two words typed may be printed as one, and one as two.
			for _, i := range []int{n - 2, n - 1} {
				if i >= 0 && i+1 < len(ws) && letters(ws[i].text) && letters(ws[i+1].text) {
					one := join(ws[i : i+2])
					t += " OR " + term(one, typing && i+2 == len(ws))
					fs = append(fs, forms(one, typing && i+2 == len(ws))...)
				}
			}
			if two := halved(w.text); two != "" {
				a.split = append(a.split, split{t, two})
				t += " OR " + two
			}
			a.words = append(a.words, t)
			a.forms = append(a.forms, fs...)
			if !small(w.text) {
				a.lifts, a.lifted = append(a.lifts, t), append(a.lifted, fs...)
			}
		}
		if len(g) > 1 {
			a.joined = term(join(g), true)
			a.whole = forms(join(g), true)
			// "E.ON" is a name, though both halves of it are small words: it
			// lifts as written, in one piece or as a phrase.
			texts := make([]string, len(g))
			for i, w := range g {
				texts[i] = w.text
			}
			a.lifts = append(a.lifts, a.joined, `"`+strings.Join(texts, " ")+`"`)
			a.lifted = append(a.lifted, a.whole...)
		}
		out = append(out, a)
	}
	return out
}

// lifting is what a title or a name must hold to lift a paper, as terms and as
// their tokens: one of each group. Any word typed will do, but small words only
// where nothing else is typed, and then all of them: "El Al" is a name, and "of"
// or "the" on its own says nothing.
func lifting(as []asked) (terms []string, tokens [][]form) {
	var one []string
	var oneForms []form
	for _, a := range as {
		one, oneForms = append(one, a.lifts...), append(oneForms, a.lifted...)
	}
	if len(one) > 0 {
		return []string{strings.Join(one, " OR ")}, [][]form{oneForms}
	}
	for _, a := range as {
		terms, tokens = append(terms, a.words...), append(tokens, a.forms)
	}
	return terms, tokens
}

func letters(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !indexed(r) || unicode.IsNumber(r) })
}

// halved is the terms for w as two whole words side by side, or "". Short words
// cut in two read as others ("car pet", "not ice"), so w is left alone unless it
// has seven letters before any plural, and longer strings than any compound are
// too.
func halved(w string) string {
	rs := []rune(w)
	if len(rs) > 1 && (rs[len(rs)-1] == 's' || rs[len(rs)-1] == 'S') {
		rs = rs[:len(rs)-1]
	}
	if len(rs) < 7 || len(rs) > 30 || !letters(w) {
		return ""
	}
	var out []string
	for i := 3; i <= len(rs)-3; i++ {
		two := string(rs[:i]) + " " + string(rs[i:])
		out = append(out, `"`+two+`"`, `"`+two+`s"`)
	}
	return strings.Join(out, " OR ")
}

// joinedNumbers matches the rows holding a number of q written as one, or "".
func joinedNumbers(q string) string {
	var out []string
	for _, a := range parse(q) {
		if a.joined != "" && slices.ContainsFunc(a.whole, func(f form) bool { return strings.ContainsFunc(f.text, unicode.IsDigit) }) {
			out = append(out, a.joined)
		}
	}
	return strings.Join(out, " OR ")
}

// lateLetters are letters to Go but marks in FTS5's older Unicode tables.
var lateLetters = &unicode.RangeTable{R16: []unicode.Range16{{0x19b0, 0x19c0, 1}, {0x19c8, 0x19c9, 1}, {0x1cf2, 0x1cf3, 1}}}

// indexed reports whether FTS5 makes a token from r alone. A word without one,
// such as the invisible mark after an emoji, would match nothing.
func indexed(r rune) bool {
	return (unicode.IsLetter(r) || unicode.IsNumber(r)) && !unicode.Is(lateLetters, r)
}

// form is one token to look for, on its own or as how a token starts.
type form struct {
	text   string
	prefix bool
}

func term(w string, typing bool) string {
	var out []string
	for _, f := range forms(w, typing) {
		q := `"` + f.text + `"`
		if f.prefix {
			q += "*"
		}
		out = append(out, q)
	}
	return strings.Join(out, " OR ")
}

// forms is what a typed word is found as: as typed and, if that differs, in
// plain letters.
func forms(w string, typing bool) []form {
	out := endingForms(w, typing)
	if stroked(w) {
		out = append(out, endingForms(db.Fold(w), typing)...)
	}
	return out
}

// endingForms is w, and its singular or plural.
func endingForms(w string, typing bool) []form {
	if day := dayOf(w); day != "" {
		return []form{{w, typing}, {day, false}}
	}
	// Numbers take no ending, and each distinct one a prefix covers costs time.
	if strings.ContainsFunc(w, unicode.IsDigit) {
		return []form{{w, typing}}
	}
	n := utf8.RuneCountInString(w)
	low := strings.ToLower(w)
	stem := w
	if n > 3 && strings.HasSuffix(low, "s") {
		stem = w[:len(w)-1]
	}
	out := []form{{stem, typing || n >= 3}}
	switch {
	case n > 4 && strings.HasSuffix(low, "ies"):
		out = append(out, form{w[:len(w)-3] + "y", true})
	case n > 3 && (strings.HasSuffix(low, "xes") || strings.HasSuffix(low, "ches") || strings.HasSuffix(low, "shes") || strings.HasSuffix(low, "sses")):
		out = append(out, form{w[:len(w)-2], true})
	case n > 2 && strings.HasSuffix(low, "y") && !strings.ContainsRune("aeiou", rune(low[len(low)-2])):
		out = append(out, form{w[:len(w)-1] + "ies", true})
	}
	return out
}

// typedDate is the date q spells in numbers, day or year first, or "".
func typedDate(q string) string {
	for _, f := range strings.Fields(q) {
		f = strings.NewReplacer(".", "/", "-", "/").Replace(strings.Trim(f, ".,;:()"))
		for _, layout := range []string{"2/1/2006", "2/1/06", "2006/1/2"} {
			if d, err := time.Parse(layout, f); err == nil {
				return d.Format(time.DateOnly)
			}
		}
	}
	return ""
}

// anyTerm matches the index rows (a page, or the details) that hold any word of
// q; which documents hold every word is MatchClause's to say.
func anyTerm(q string) string {
	var all []string
	seen := map[string]bool{}
	for _, a := range parse(q) {
		for _, terms := range append(a.words, a.joined) {
			// A term twice is scored twice, on every row it matches.
			for _, t := range strings.Split(terms, " OR ") {
				if t != "" && !seen[t] {
					seen[t] = true
					all = append(all, t)
				}
			}
		}
	}
	return strings.Join(all, " OR ")
}

// spelledOn is a page's text and where to mark it for q: each number typed,
// whole, and otherwise what is printed another way. visible
// says FTS5 found something to mark itself, which only a whole number betters.
// at is the span a snippet is cut around; there are no spans if FTS5's will do.
func spelledOn(ctx context.Context, r DBTX, rid int64, q string, visible bool) (text string, spans [][2]int, at [2]int, err error) {
	var numbers, singles, others, all []form
	var phrases [][]string
	for _, a := range parse(q) {
		if a.phrase != nil {
			phrases = append(phrases, a.phrase)
			singles = append(singles, a.number()...)
			continue
		}
		all = append(append(all, a.forms...), a.whole...)
		if slices.ContainsFunc(a.whole, func(f form) bool { return strings.ContainsFunc(f.text, unicode.IsDigit) }) {
			numbers = append(numbers, a.whole...)
			continue
		}
		others = append(others, a.forms...)
		// A number typed joined may be printed in groups.
		if f := a.forms[0]; a.whole == nil && len(f.text) >= minEnding && strings.ContainsFunc(f.text, unicode.IsDigit) {
			singles = append(singles, f)
		}
	}
	if err := r.QueryRowContext(ctx, `SELECT text FROM fts WHERE rowid = ?`, rid).Scan(&text); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, at, nil
		}
		return "", nil, at, fmt.Errorf("search: page text: %w", err)
	}
	// Splitting every page shown is slow, so it is done only if something needs it.
	odd, split := stroked(text), mayBreak(text)
	if visible && !odd && !split && len(numbers)+len(singles) == 0 {
		return "", nil, at, nil
	}
	found, words := matcher(all), splitWords(text)
	plain := slices.IndexFunc(words, func(w word) bool { return odd && stroked(w.text) && found(w.text) })
	var elsewhere [][2]int
	if !visible || plain >= 0 || split {
		elsewhere = printed(text, all, nil)
	}
	broken := slices.IndexFunc(elsewhere, func(s [2]int) bool {
		return slices.ContainsFunc(words, func(w word) bool { return w.at > s[0] && w.at < s[1] && lineBroken(w.sep) })
	})
	switch {
	case plain >= 0:
		at = [2]int{words[plain].at, words[plain].at + len(words[plain].text)}
	case broken >= 0:
		at = elsewhere[broken]
	case visible && len(numbers)+len(singles) == 0:
		return "", nil, at, nil
	}
	// The index marks a number printed as it was typed.
	singles = slices.DeleteFunc(singles, func(f form) bool {
		found := matcher([]form{f})
		return slices.ContainsFunc(words, func(w word) bool { return found(w.text) })
	})
	if spans = printed(text, numbers, singles); len(spans) > 0 {
		at = spans[0]
		return text, withWords(text, withPhrases(text, spans, phrases), others), at, nil
	}
	if plain >= 0 || broken >= 0 {
		return text, withWords(text, withPhrases(text, elsewhere, phrases), all), at, nil
	}
	if visible {
		return "", nil, at, nil
	}
	if len(elsewhere) > 0 {
		at = elsewhere[0]
	}
	return text, elsewhere, at, nil
}

// mayBreak reports whether text may hold a word split at the end of a line.
func mayBreak(text string) bool {
	return strings.ContainsAny(text, "\x02\u00ad") || slices.ContainsFunc([]string{"-\n", "-\r", "‐\n", "‐\r"}, func(s string) bool { return strings.Contains(text, s) })
}

// ownNames leaves out of fts_extra the names typed over accounts, for a
// document on an account that is also on one out of p's reach: the name may
// have been given for what p may not see. It follows "fts_extra MATCH ?".
func ownNames(p authz.Principal) (cond string, args []any) {
	if p.AllCollections {
		return "", nil
	}
	live, la := authz.Visible(p, "h", authz.Live)
	trash, ta := authz.Visible(p, "h", authz.InTrash)
	// The hidden accounts are found first: joining an account's documents to
	// each other costs the square of their number.
	return fmt.Sprintf(` AND NOT (rowid %% %[1]d = %[2]d AND rowid / %[1]d IN (
		SELECT document_id FROM document_values WHERE value_id IN (
			SELECT o.value_id FROM attribute_values v
			JOIN document_values o ON o.value_id = v.id JOIN documents h ON h.id = o.document_id
			WHERE v.own_name <> '' AND NOT (%[3]s OR %[4]s))))`, pageStride, ownRow, live, trash), append(la, ta...)
}

// MatchClause is the filter clause "the document matches q", for the library
// list and facet counts to share with search. Each word may be on any page or
// in the details. ok is false when q has no words.
func MatchClause(p authz.Principal, q string) (c query.Clause, ok bool) {
	cond, scope := ownNames(p)
	holds := func(term string) string {
		c.Args = append(append(c.Args, term, term), scope...)
		return fmt.Sprintf(`d.id IN (SELECT rowid / %[1]d FROM fts WHERE fts MATCH ?
			UNION ALL SELECT rowid / %[1]d FROM fts_extra WHERE fts_extra MATCH ?%[2]s)`, pageStride, cond)
	}
	var all []string
	for _, a := range parse(q) {
		var each []string
		for _, w := range a.words {
			each = append(each, holds(w))
		}
		cond := strings.Join(each, " AND ")
		if a.joined != "" {
			cond = "(" + cond + " OR " + holds(a.joined) + ")"
		}
		all = append(all, cond)
	}
	c.SQL = strings.Join(all, " AND ")
	return c, len(all) > 0
}

// peopleNamed is the ids, as a JSON array, of the people whose name holds one
// of each group of tokens.
func peopleNamed(ctx context.Context, r DBTX, tokens [][]form) (string, error) {
	groups := make([]func(string) bool, len(tokens))
	for i, fs := range tokens {
		groups[i] = matcher(fs)
	}
	rows, err := r.QueryContext(ctx, `SELECT id, name FROM people`)
	if err != nil {
		return "", fmt.Errorf("search: people: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := []int64{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return "", fmt.Errorf("search: people: %w", err)
		}
		// A phrase is looked for in the words side by side.
		words := splitWords(name)
		var runs []string
		for i := range words {
			for j := i + 1; j <= len(words); j++ {
				var run []string
				for _, w := range words[i:j] {
					run = append(run, w.text)
				}
				runs = append(runs, strings.Join(run, " "))
			}
		}
		if !slices.ContainsFunc(groups, func(found func(string) bool) bool {
			return !slices.ContainsFunc(runs, found)
		}) {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("search: people: %w", err)
	}
	out, err := json.Marshal(ids)
	return string(out), err
}

// Rank orders every document p may see that matches f (including f.Q) by
// relevance, best first. A date typed comes first, then a number whole rather
// than in parts and a word as typed rather than split in two, then a paper whose
// title, sender, people or tags hold what lifting asks for; the title weighs
// most, and of equal matches the newest comes first.
func Rank(ctx context.Context, r DBTX, p authz.Principal, f query.Filter) ([]int64, error) {
	c, ok := MatchClause(p, f.Q)
	if !ok {
		return nil, nil
	}
	where, args := query.Where(p, f, "d", query.FacetNone, c)
	expr := anyTerm(f.Q)
	cond, scope := ownNames(p)
	twice := func(term string) []any { return append([]any{term, term}, scope...) }
	all := twice(expr)
	whole, first := "", ""
	if n := joinedNumbers(f.Q); n != "" {
		whole = fmt.Sprintf(`, w AS MATERIALIZED (SELECT rowid / %[1]d AS did FROM fts WHERE fts MATCH ?
			UNION SELECT rowid / %[1]d FROM fts_extra WHERE fts_extra MATCH ?%[2]s)`, pageStride, cond)
		first = "d.id IN (SELECT did FROM w) DESC,"
		all = append(all, twice(n)...)
	}
	holding := func(name, terms string) {
		whole += fmt.Sprintf(`, %s AS MATERIALIZED (SELECT rowid / %[2]d AS did FROM fts WHERE fts MATCH ?
			UNION SELECT rowid / %[2]d FROM fts_extra WHERE fts_extra MATCH ?%[3]s)`, name, pageStride, cond)
		all = append(all, twice(terms)...)
	}
	n := 0
	as := parse(f.Q)
	for _, a := range as {
		for _, s := range a.split {
			halves, word := fmt.Sprintf("h%d", n), fmt.Sprintf("o%d", n)
			holding(halves, s.halves)
			holding(word, s.word)
			// Only its halves, so below every document with the word itself.
			first += fmt.Sprintf("d.id IN (SELECT did FROM %s) AND d.id NOT IN (SELECT did FROM %s),", halves, word)
			n++
		}
	}
	// A paper named after a word stands above one that only mentions it. The
	// people are not columns of fts, and may have been turned off since indexing.
	terms, tokens := lifting(as)
	people, err := peopleNamed(ctx, r, tokens)
	if err != nil {
		return nil, err
	}
	whole += fmt.Sprintf(`, named AS MATERIALIZED (SELECT rowid / %d AS did FROM fts WHERE fts MATCH ?
		UNION SELECT document_id FROM document_people WHERE person_id IN (SELECT value FROM json_each(?))
			AND EXISTS (SELECT 1 FROM attributes WHERE key = 'person' AND enabled = 1 AND deleted_at IS NULL))`, pageStride)
	all = append(all, "{title sender tags} : (("+strings.Join(terms, ") AND (")+"))", people)
	first += "d.id IN (SELECT did FROM named) DESC,"
	rows, err := r.QueryContext(ctx, fmt.Sprintf(`
		WITH m AS MATERIALIZED (%s),
		g AS MATERIALIZED (SELECT rid / %d AS did, MIN(score) AS score FROM m GROUP BY did)%s
		SELECT d.id
		FROM g CROSS JOIN documents d ON d.id = g.did
		WHERE %s
		ORDER BY COALESCE(d.doc_date = ?, 0) DESC, %s g.score, d.doc_date DESC, d.id DESC`, matches+cond, pageStride, whole, where, first),
		append(append(all, args...), typedDate(f.Q))...)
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

// mended takes out the character PDFium puts where a word was broken over two
// lines, with the line break after it, and moves the ranges to match.
func mended(text string, ranges [][2]int) (string, [][2]int) {
	if !strings.ContainsRune(text, '\x02') {
		return text, ranges
	}
	var b strings.Builder
	// at[i] is where rune i of text lands.
	var at []int
	n, broken := 0, false
	for _, r := range text {
		at = append(at, n)
		broken = r == '\x02' || broken && (r == '\r' || r == '\n')
		if !broken {
			b.WriteRune(r)
			n++
		}
	}
	at = append(at, n)
	out := make([][2]int, len(ranges))
	for i, r := range ranges {
		out[i] = [2]int{at[r[0]], at[r[1]]}
	}
	return b.String(), out
}

func marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// Count is how many documents p may see match f (including f.Q).
func Count(ctx context.Context, r DBTX, p authz.Principal, f query.Filter) (int, error) {
	c, ok := MatchClause(p, f.Q)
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
	rid := docID*pageStride + int64(page)
	err := r.QueryRowContext(ctx, `SELECT highlight(fts, 4, ?, ?) FROM fts WHERE fts MATCH ? AND rowid = ?`,
		string(hlOpen), string(hlClose), expr, rid).Scan(&s)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, fmt.Errorf("search: highlight: %w", err)
	}
	marked, ranges := splitMarks(s)
	text, spans, _, err := spelledOn(ctx, r, rid, q, len(ranges) > 0)
	switch {
	case err != nil:
		return "", nil, err
	case len(spans) > 0:
		t, rg := mended(excerpt(text, "", "", 0, len(text), spans))
		return t, rg, nil
	case len(ranges) > 0:
		t, rg := mended(marked, ranges)
		return t, rg, nil
	}
	return "", nil, nil
}

// MatchingPages gives, in order, the pages of one document whose text holds any
// word of q. It does not check scope, as PageRanges does not.
func MatchingPages(ctx context.Context, r DBTX, docID int64, q string) ([]int, error) {
	pages := []int{}
	expr := anyTerm(q)
	if expr == "" {
		return pages, nil
	}
	first, last := docID*pageStride+1, docID*pageStride+ownRow-1
	rows, err := r.QueryContext(ctx, `SELECT rowid % ? FROM fts WHERE fts MATCH ? AND rowid BETWEEN ? AND ?
		UNION SELECT rowid % ? FROM fts_extra WHERE fts_extra MATCH ? AND rowid BETWEEN ? AND ?
		ORDER BY 1`, pageStride, expr, first, last, pageStride, expr, first, last)
	if err != nil {
		return nil, fmt.Errorf("search: matching pages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var page int
		if err := rows.Scan(&page); err != nil {
			return nil, fmt.Errorf("search: matching pages: %w", err)
		}
		pages = append(pages, page)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: matching pages: %w", err)
	}
	return pages, nil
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
