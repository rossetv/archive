// Package search keeps the keyword index (FTS5) and the meaning index
// (quantised embeddings) and answers searches over them. Every read joins the
// caller's scope first, so nothing outside it is ranked, returned or counted.
package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/rossetv/archive/internal/db"
)

// pageStride makes the FTS rowid document_id*pageStride+page; page 0 holds
// the title, sender, tags and notes, pages 1 and up hold the text. fts_extra
// holds, under the same rowid, other spellings to be found by; never shown.
// Under ownRow it holds the names typed over the document's accounts, apart
// because not everybody is found them by.
const (
	pageStride = 100000
	ownRow     = pageStride - 1
)

// DBTX is what reads need; both *sql.DB and *sql.Tx satisfy it.
type DBTX interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// PageText is the text of one page; Page is 1-based.
type PageText struct {
	Page int
	Text string
}

// Meta is what a document is found by besides its text. Date is YYYY-MM-DD.
type Meta struct {
	Title, Sender string
	Tags          []string
	Notes         string
	Type          string
	People        []string
	Date          string
	Others        []string // what the household's other attributes hold
	Typed         []string // the names typed over its accounts
}

// IndexMeta writes (or replaces) the page-0 row of a document that has no
// type, people or date yet.
func IndexMeta(ctx context.Context, tx *sql.Tx, docID int64, title, sender string, tags []string, notes string) error {
	return IndexDetails(ctx, tx, docID, Meta{Title: title, Sender: sender, Tags: tags, Notes: notes})
}

// IndexDetails writes (or replaces) the page-0 row of a document.
func IndexDetails(ctx context.Context, tx *sql.Tx, docID int64, m Meta) error {
	rid := docID * pageStride
	for _, q := range []string{`DELETE FROM fts WHERE rowid IN (?, ?)`, `DELETE FROM fts_extra WHERE rowid IN (?, ?)`} {
		if _, err := tx.ExecContext(ctx, q, rid, rid+ownRow); err != nil {
			return fmt.Errorf("search: clear meta: %w", err)
		}
	}
	tags := strings.Join(m.Tags, " ")
	name, subject, err := arrived(ctx, tx, docID)
	if err != nil {
		return err
	}
	// One field a line: words are only ever joined within a line.
	extra := []string{spellings(strings.Join([]string{m.Title, m.Sender, strings.Join(m.Tags, "\n"), m.Notes, m.Type, strings.Join(m.People, "\n"), strings.Join(m.Others, "\n"), name, subject}, "\n")), m.Type, strings.Join(m.People, " "), strings.Join(m.Others, " "), name, subject}
	if d, err := time.Parse(time.DateOnly, m.Date); err == nil {
		// The last four are the date typed in numbers, joined.
		extra = append(extra, d.Format("2006 01 1 January 02 2 02012006 020106 212006 2106"))
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO fts (rowid, title, sender, tags, notes, text) VALUES (?,?,?,?,?,'')`,
		rid, m.Title, m.Sender, tags, m.Notes); err != nil {
		return fmt.Errorf("search: write meta: %w", err)
	}
	typed := strings.Join(m.Typed, "\n")
	if err := writeExtra(ctx, tx, rid+ownRow, strings.TrimSpace(spellings(typed)+" "+strings.Join(m.Typed, " "))); err != nil {
		return err
	}
	return writeExtra(ctx, tx, rid, strings.Join(extra, " "))
}

// arrived is what a document was called as it came in: its file name, without
// the extension, and the subject of the mail that brought it.
func arrived(ctx context.Context, tx *sql.Tx, docID int64) (name, subject string, err error) {
	var detail string
	err = tx.QueryRowContext(ctx, `SELECT filename, CASE source WHEN 'email' THEN source_detail ELSE '' END FROM documents WHERE id = ?`, docID).Scan(&name, &detail)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("search: read file name: %w", err)
	}
	// The line before the subject is who sent it.
	_, subject, _ = strings.Cut(detail, "\n")
	return strings.TrimSuffix(name, path.Ext(name)), subject, nil
}

func writeExtra(ctx context.Context, tx *sql.Tx, rid int64, extra string) error {
	if strings.TrimSpace(extra) == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO fts_extra (rowid, extra) VALUES (?,?)`, rid, extra); err != nil {
		return fmt.Errorf("search: write spellings: %w", err)
	}
	return nil
}

// IndexPages replaces all text rows (pages 1 and up) of a document.
func IndexPages(ctx context.Context, tx *sql.Tx, docID int64, pages []PageText) error {
	return IndexEach(ctx, tx, docID, func(yield func(PageText, error) bool) {
		for _, p := range pages {
			if !yield(p, nil) {
				return
			}
		}
	})
}

// IndexEach is IndexPages for pages that are read as they are indexed.
func IndexEach(ctx context.Context, tx *sql.Tx, docID int64, pages iter.Seq2[PageText, error]) error {
	base := docID * pageStride
	for _, q := range []string{`DELETE FROM fts WHERE rowid BETWEEN ? AND ?`, `DELETE FROM fts_extra WHERE rowid BETWEEN ? AND ?`} {
		if _, err := tx.ExecContext(ctx, q, base+1, base+ownRow-1); err != nil {
			return fmt.Errorf("search: clear pages: %w", err)
		}
	}
	for p, err := range pages {
		if err != nil {
			return err
		}
		if p.Page < 1 || p.Page >= ownRow {
			return fmt.Errorf("search: page %d out of range", p.Page)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO fts (rowid, title, sender, tags, notes, text) VALUES (?,'','','','',?)`,
			base+int64(p.Page), p.Text); err != nil {
			return fmt.Errorf("search: write page: %w", err)
		}
		if err := writeExtra(ctx, tx, base+int64(p.Page), spellings(p.Text)); err != nil {
			return err
		}
	}
	return nil
}

// CountPages is how many pages of a document are indexed.
func CountPages(ctx context.Context, tx *sql.Tx, docID int64) (n int, err error) {
	base := docID * pageStride
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fts WHERE rowid BETWEEN ? AND ?`, base+1, base+pageStride-1).Scan(&n); err != nil {
		return 0, fmt.Errorf("search: count pages: %w", err)
	}
	return n, nil
}

// RespellPages rewrites the other spellings of a document's indexed pages from
// their text.
func RespellPages(ctx context.Context, tx *sql.Tx, docID int64) error {
	base := docID * pageStride
	if _, err := tx.ExecContext(ctx, `DELETE FROM fts_extra WHERE rowid BETWEEN ? AND ?`, base+1, base+ownRow-1); err != nil {
		return fmt.Errorf("search: respell pages: %w", err)
	}
	// One page at a time, so that the text of a long document is never held whole.
	for rid := base; ; {
		var text string
		err := tx.QueryRowContext(ctx, `SELECT rowid, text FROM fts WHERE rowid > ? AND rowid < ? ORDER BY rowid LIMIT 1`, rid, base+pageStride).Scan(&rid, &text)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("search: read pages: %w", err)
		}
		if err := writeExtra(ctx, tx, rid, spellings(text)); err != nil {
			return err
		}
	}
}

// Remove deletes every FTS row, embedding and passage of a document.
func Remove(ctx context.Context, tx *sql.Tx, docID int64) error {
	base := docID * pageStride
	for _, q := range []string{`DELETE FROM fts WHERE rowid BETWEEN ? AND ?`, `DELETE FROM fts_extra WHERE rowid BETWEEN ? AND ?`} {
		if _, err := tx.ExecContext(ctx, q, base, base+pageStride-1); err != nil {
			return fmt.Errorf("search: remove: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM embeddings WHERE document_id = ?`, docID); err != nil {
		return fmt.Errorf("search: remove embeddings: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM passages WHERE document_id = ?`, docID); err != nil {
		return fmt.Errorf("search: remove passages: %w", err)
	}
	return nil
}

const (
	// The longest run of groups joined as one number: an IBAN is printed in nine.
	maxGroups = 10
	// Numbers of this many digits can be found by their last four or more.
	minNumber, maxNumber, minEnding = 6, 34, 4
)

// word is a run of letters and digits, with what stood before it.
type word struct {
	text, sep string
	at        int // byte offset
}

func splitWords(s string) []word {
	var out []word
	start, end := -1, 0
	for i, r := range s {
		in := unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
		switch {
		case in && start < 0:
			start = i
		case !in && start >= 0:
			out = append(out, word{s[start:i], s[end:start], start})
			start, end = -1, i
		}
	}
	if start >= 0 {
		out = append(out, word{s[start:], s[end:start], start})
	}
	return out
}

// chains cuts ws where joined says a word does not continue the one before.
func chains(ws []word, joined func(a, b word) bool) [][]word {
	var out [][]word
	for i, j := 0, 1; i < len(ws); i, j = j, j+1 {
		for j < len(ws) && joined(ws[j-1], ws[j]) {
			j++
		}
		out = append(out, ws[i:j])
	}
	return out
}

// punctuated reports whether b is stuck to the word before it, as in
// Sainsbury's, e-mail, J.P., AB/1234, 42,50 and a word broken over two lines.
func punctuated(a, b word) bool {
	r, n := utf8.DecodeRuneInString(b.sep)
	return n == len(b.sep) && strings.ContainsRune("'’-‐‑._/", r) || lineBroken(b.sep) || thousands(a, b) || decimal(a, b)
}

// lineBroken reports whether sep is where a word was split at the end of a
// line: a hyphen and the break, a soft hyphen, or what PDFium puts for one.
func lineBroken(sep string) bool {
	switch mark := strings.Trim(sep, "\r\n"); mark {
	case "\x02", "\u00ad":
		return true
	case "-", "‐":
		return mark != sep
	}
	return false
}

func digits(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsDigit(r) })
}

// thousands reports whether b follows a comma inside a number, as in 2,314.
func thousands(a, b word) bool {
	return b.sep == "," && len(b.text) == 3 && digits(a.text) && digits(b.text)
}

// decimal reports whether b is the pence of an amount written with a comma.
func decimal(a, b word) bool {
	return b.sep == "," && len(b.text) == 2 && digits(a.text) && digits(b.text)
}

// spaced reports whether sep is one space of any width.
func spaced(sep string) bool {
	r, n := utf8.DecodeRuneInString(sep)
	return n == len(sep) && unicode.Is(unicode.Zs, r)
}

func hasDigit(w word) bool { return strings.ContainsFunc(w.text, unicode.IsDigit) }

// numbered reports whether b may be the next group of a reference or account
// number; letters says which words without a digit may be one.
func numbered(letters func(string) bool) func(a, b word) bool {
	group := func(w word) bool {
		return hasDigit(w) || utf8.RuneCountInString(w.text) <= 4 && letters(w.text)
	}
	return func(a, b word) bool {
		return (spaced(b.sep) || punctuated(a, b)) && group(a) && group(b)
	}
}

func join(ws []word) string {
	var b strings.Builder
	for _, w := range ws {
		b.WriteString(w.text)
	}
	return b.String()
}

// ibanStart reports whether s is a country code and check digits, as in GB29.
func ibanStart(s string) bool {
	return len(s) == 4 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z' &&
		s[2] >= '0' && s[2] <= '9' && s[3] >= '0' && s[3] <= '9'
}

// reference reports whether run is written as account and reference numbers
// are, and not as a date or an amount: an IBAN, or numbers of three digits or
// more each.
func reference(run []word) bool {
	return ibanStart(run[0].text) || !slices.ContainsFunc(run, func(w word) bool {
		n := 0
		for _, r := range w.text {
			if unicode.IsDigit(r) {
				n++
			}
		}
		return n == 1 || n == 2
	})
}

// dayOf is the number of an ordinal such as 12th, or "".
func dayOf(w string) string {
	if len(w) < 3 || len(w) > 4 {
		return ""
	}
	n, suffix := w[:len(w)-2], strings.ToLower(w[len(w)-2:])
	if _, err := strconv.ParseUint(n, 10, 8); err != nil || !slices.Contains([]string{"st", "nd", "rd", "th"}, suffix) {
		return ""
	}
	return n
}

// spellings lists the other ways text may be typed.
func spellings(text string) string {
	var out []string
	seen := map[string]bool{}
	eachSpelling(splitWords(text), func(s string, _ []word) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	})
	return strings.Join(out, " ")
}

// eachSpelling yields every other way the words may be typed, with the words it
// stands for: punctuated words and the groups of a number written as one, and
// the endings of long numbers.
func eachSpelling(ws []word, yield func(string, []word)) {
	endings := func(s string, run []word) {
		start := -1
		for i := 0; i <= len(s); i++ {
			if i < len(s) && s[i] >= '0' && s[i] <= '9' {
				if start < 0 {
					start = i
				}
				continue
			}
			if n := i - start; start >= 0 && n >= minNumber && n <= maxNumber {
				// A word is already found by how it starts.
				for j := max(start, 1); j <= i-minEnding; j++ {
					yield(s[j:i], run)
				}
			}
			start = -1
		}
	}
	joined := func(run []word) {
		if len(run) > 1 {
			s := join(run)
			yield(s, run)
			if stroked(s) {
				yield(db.Fold(s), run)
			}
			if reference(run) {
				endings(s, run)
			}
		}
	}
	for i, w := range ws {
		if stroked(w.text) {
			yield(db.Fold(w.text), ws[i:i+1])
		}
		endings(w.text, ws[i:i+1])
		if day := dayOf(w.text); day != "" {
			yield(day, ws[i:i+1])
		}
	}
	// An amount may be typed without its pence, so numbers are also joined short
	// of them.
	pence := []bool{false, true}
	upTo := func(without bool, f func(a, b word) bool) func(a, b word) bool {
		return func(a, b word) bool { return f(a, b) && (!without || !decimal(a, b)) }
	}
	for _, without := range pence {
		for _, c := range chains(ws, upTo(without, punctuated)) {
			joined(c)
		}
	}
	// An amount may be typed without its pence.
	for _, c := range chains(ws, thousands) {
		joined(c)
	}
	upper := func(s string) bool { return strings.ToUpper(s) == s }
	for _, without := range pence {
		for _, run := range chains(ws, upTo(without, numbered(upper))) {
			first := slices.IndexFunc(run, hasDigit)
			if first < 0 {
				continue
			}
			// A label such as IBAN may stand before the number, so it also starts
			// at its first digit and where an IBAN does.
			for i, w := range run {
				if i == 0 || i == first || ibanStart(w.text) {
					joined(run[i:min(len(run), i+maxGroups)])
				}
			}
		}
	}
}

// stroked reports whether s holds a letter, such as ł or ß, that the index
// cannot reduce to plain letters by itself.
func stroked(s string) bool {
	ascii := func(r rune) bool { return r < utf8.RuneSelf }
	return strings.IndexFunc(s, func(r rune) bool { return !ascii(r) }) >= 0 && db.Fold(s) != unaccented(s)
}

// unaccented drops case and accents, as the index does.
func unaccented(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s)))
}

// printed finds where text holds, written another way, any of fs, or any of
// whole other than as the end of a longer number. The ranges are bytes, in
// order; of those that overlap, the narrowest is kept.
func printed(text string, fs, whole []form) [][2]int {
	if len(fs)+len(whole) == 0 {
		return nil
	}
	found, fromStart := matcher(fs), matcher(whole)
	var all [][2]int
	eachSpelling(splitWords(text), func(s string, run []word) {
		if found(s) || fromStart(s) && strings.HasPrefix(join(run), s) {
			last := run[len(run)-1]
			all = append(all, [2]int{run[0].at, last.at + len(last.text)})
		}
	})
	slices.SortFunc(all, func(a, b [2]int) int { return (a[1] - a[0]) - (b[1] - b[0]) })
	var out [][2]int
	for _, r := range all {
		if !slices.ContainsFunc(out, func(o [2]int) bool { return r[0] < o[1] && o[0] < r[1] }) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b [2]int) int { return a[0] - b[0] })
	return out
}

// matcher reports whether a token is one of those fs look for.
func matcher(fs []form) func(string) bool {
	want := make([]form, len(fs))
	for i, f := range fs {
		want[i] = form{db.Fold(f.text), f.prefix}
	}
	return func(s string) bool {
		s = db.Fold(s)
		return slices.ContainsFunc(want, func(f form) bool { return s == f.text || f.prefix && strings.HasPrefix(s, f.text) })
	}
}

// withWords adds to spans, in order, the words outside them that fs look for.
func withWords(text string, spans [][2]int, fs []form) [][2]int {
	found := matcher(fs)
	for _, w := range splitWords(text) {
		end := w.at + len(w.text)
		if found(w.text) && !slices.ContainsFunc(spans, func(s [2]int) bool { return w.at < s[1] && s[0] < end }) {
			spans = append(spans, [2]int{w.at, end})
		}
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	return spans
}

// withPhrases adds to spans, in order, each phrase outside them that text holds.
func withPhrases(text string, spans [][2]int, phrases [][]string) [][2]int {
	if len(phrases) == 0 {
		return spans
	}
	words := tokens(text)
	folded := make([]string, len(words))
	for i, w := range words {
		folded[i] = db.Fold(w.text)
	}
	for _, p := range phrases {
		want := strings.Fields(db.Fold(strings.Join(p, " ")))
		for i := 0; i+len(want) <= len(words); i++ {
			last := words[i+len(want)-1]
			from, to := words[i].at, last.at+len(last.text)
			if slices.Equal(folded[i:i+len(want)], want) && !slices.ContainsFunc(spans, func(s [2]int) bool { return from < s[1] && s[0] < to }) {
				spans = append(spans, [2]int{from, to})
			}
		}
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	return spans
}

// excerpt is text[from:to] between lead and tail, with the spans inside it as
// rune ranges.
func excerpt(text, lead, tail string, from, to int, spans [][2]int) (string, [][2]int) {
	ranges := [][2]int{}
	before := utf8.RuneCountInString(lead)
	for _, s := range spans {
		if s[0] >= from && s[1] <= to {
			start := before + utf8.RuneCountInString(text[from:s[0]])
			ranges = append(ranges, [2]int{start, start + utf8.RuneCountInString(text[s[0]:s[1]])})
		}
	}
	return lead + text[from:to] + tail, ranges
}

// around cuts a snippet of text about at, one of the spans.
func around(text string, at [2]int, spans [][2]int) (string, [][2]int) {
	ws := splitWords(text)
	i := slices.IndexFunc(ws, func(w word) bool { return w.at >= at[0] })
	from, to, lead, tail := 0, len(text), "", ""
	first := max(0, i-snippetTokens/3)
	if first > 0 {
		from, lead = ws[first].at, "…"
	}
	if end := first + snippetTokens; end < len(ws) {
		last := ws[end-1]
		to, tail = max(last.at+len(last.text), at[1]), "…"
	}
	return excerpt(text, lead, tail, from, to, spans)
}
