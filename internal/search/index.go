// Package search keeps the keyword index (FTS5) and the meaning index
// (quantised embeddings) and answers searches over them. Every read joins the
// caller's scope first, so nothing outside it is ranked, returned or counted.
package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// pageStride makes the FTS rowid document_id*pageStride+page; page 0 holds
// the title, sender, tags and notes, pages 1 and up hold the text. fts_extra
// holds, under the same rowid, other spellings to be found by; never shown.
const pageStride = 100000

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
	Title, Sender      string
	Tags               []string
	Notes              string
	Type, Person, Date string
}

// IndexMeta writes (or replaces) the page-0 row of a document that has no
// type, person or date yet.
func IndexMeta(ctx context.Context, tx *sql.Tx, docID int64, title, sender string, tags []string, notes string) error {
	return IndexDetails(ctx, tx, docID, Meta{Title: title, Sender: sender, Tags: tags, Notes: notes})
}

// IndexDetails writes (or replaces) the page-0 row of a document.
func IndexDetails(ctx context.Context, tx *sql.Tx, docID int64, m Meta) error {
	rid := docID * pageStride
	for _, q := range []string{`DELETE FROM fts WHERE rowid = ?`, `DELETE FROM fts_extra WHERE rowid = ?`} {
		if _, err := tx.ExecContext(ctx, q, rid); err != nil {
			return fmt.Errorf("search: clear meta: %w", err)
		}
	}
	tags := strings.Join(m.Tags, " ")
	// One field a line: words are only ever joined within a line.
	extra := []string{spellings(strings.Join([]string{m.Title, m.Sender, strings.Join(m.Tags, "\n"), m.Notes, m.Type, m.Person}, "\n")), m.Type, m.Person}
	if d, err := time.Parse(time.DateOnly, m.Date); err == nil {
		// The last four are the date typed in numbers, joined.
		extra = append(extra, d.Format("2006 01 1 January 02 2 02012006 020106 212006 2106"))
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO fts (rowid, title, sender, tags, notes, text) VALUES (?,?,?,?,?,'')`,
		rid, m.Title, m.Sender, tags, m.Notes); err != nil {
		return fmt.Errorf("search: write meta: %w", err)
	}
	return writeExtra(ctx, tx, rid, strings.Join(extra, " "))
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
	base := docID * pageStride
	for _, q := range []string{`DELETE FROM fts WHERE rowid BETWEEN ? AND ?`, `DELETE FROM fts_extra WHERE rowid BETWEEN ? AND ?`} {
		if _, err := tx.ExecContext(ctx, q, base+1, base+pageStride-1); err != nil {
			return fmt.Errorf("search: clear pages: %w", err)
		}
	}
	for _, p := range pages {
		if p.Page < 1 || p.Page >= pageStride {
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

// RespellPages rewrites the other spellings of a document's indexed pages from
// their text and reports how many pages it has.
func RespellPages(ctx context.Context, tx *sql.Tx, docID int64) (int, error) {
	base := docID * pageStride
	rows, err := tx.QueryContext(ctx, `SELECT rowid, text FROM fts WHERE rowid BETWEEN ? AND ?`, base+1, base+pageStride-1)
	if err != nil {
		return 0, fmt.Errorf("search: read pages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	extra := map[int64]string{}
	for rows.Next() {
		var rid int64
		var text string
		if err := rows.Scan(&rid, &text); err != nil {
			return 0, fmt.Errorf("search: read pages: %w", err)
		}
		extra[rid] = spellings(text)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, fmt.Errorf("search: read pages: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM fts_extra WHERE rowid BETWEEN ? AND ?`, base+1, base+pageStride-1); err != nil {
		return 0, fmt.Errorf("search: respell pages: %w", err)
	}
	for rid, x := range extra {
		if err := writeExtra(ctx, tx, rid, x); err != nil {
			return 0, err
		}
	}
	return len(extra), nil
}

// Remove deletes every FTS row and every embedding of a document.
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
	return nil
}

const (
	// The longest run of groups joined as one number: an IBAN is printed in nine.
	maxGroups = 10
	// Numbers of this many digits can be found by their last four or more.
	minNumber, maxNumber, minEnding = 6, 34, 4
)

// word is a run of letters and digits, with what stood before it.
type word struct{ text, sep string }

func splitWords(s string) []word {
	var out []word
	start, end := -1, 0
	for i, r := range s {
		in := unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
		switch {
		case in && start < 0:
			start = i
		case !in && start >= 0:
			out = append(out, word{s[start:i], s[end:start]})
			start, end = -1, i
		}
	}
	if start >= 0 {
		out = append(out, word{s[start:], s[end:start]})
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
// Sainsbury's, e-mail, J.P. and AB/1234.
func punctuated(a, b word) bool {
	r, n := utf8.DecodeRuneInString(b.sep)
	return n == len(b.sep) && strings.ContainsRune("'’-‐‑._/", r) || thousands(a, b)
}

// thousands reports whether b follows a comma inside a number, as in 2,314.
func thousands(a, b word) bool {
	other := func(r rune) bool { return !unicode.IsDigit(r) }
	return b.sep == "," && len(b.text) == 3 && !strings.ContainsFunc(a.text, other) && !strings.ContainsFunc(b.text, other)
}

func hasDigit(w word) bool { return strings.ContainsFunc(w.text, unicode.IsDigit) }

// numbered reports whether b may be the next group of a reference or account
// number; letters says which words without a digit may be one.
func numbered(letters func(string) bool) func(a, b word) bool {
	group := func(w word) bool {
		return hasDigit(w) || utf8.RuneCountInString(w.text) <= 4 && letters(w.text)
	}
	return func(a, b word) bool {
		return (b.sep == " " || punctuated(a, b)) && group(a) && group(b)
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

// spellings lists the other ways text may be typed: punctuated words and the
// groups of a number written as one, and the endings of long numbers.
func spellings(text string) string {
	ws := splitWords(text)
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	endings := func(s string) {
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
					add(s[j:i])
				}
			}
			start = -1
		}
	}
	joined := func(run []word) {
		if len(run) > 1 {
			s := join(run)
			add(s)
			if reference(run) {
				endings(s)
			}
		}
	}
	for _, w := range ws {
		endings(w.text)
		if day := dayOf(w.text); day != "" {
			add(day)
		}
	}
	for _, c := range chains(ws, punctuated) {
		joined(c)
	}
	// An amount may be typed without its pence.
	for _, c := range chains(ws, thousands) {
		joined(c)
	}
	upper := func(s string) bool { return strings.ToUpper(s) == s }
	for _, run := range chains(ws, numbered(upper)) {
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
	return strings.Join(out, " ")
}
