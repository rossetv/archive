package search

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"iter"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
)

// Passage is one sentence of a document that search by meaning may quote. Line
// is a hash of it, figures left out, so that the same sentence in another
// document is known.
type Passage struct {
	Page int
	Line int64
	Text string
}

// Passages cuts the pages into sentences and keeps those that may be worth
// quoting, at most limits.MaxPassages of them.
func Passages(pages iter.Seq2[PageText, error]) ([]Passage, error) {
	var out []Passage
	seen := map[int64]bool{}
	for p, err := range pages {
		if err != nil {
			return nil, err
		}
		for _, s := range sentences(p.Text) {
			if len(out) == limits.MaxPassages {
				return out, nil
			}
			line, words := lineHash(s)
			if words < 2 || seen[line] || figures(s) || stock(s) {
				continue
			}
			seen[line] = true
			out = append(out, Passage{Page: p.Page, Line: line, Text: cutPassage(s)})
		}
	}
	return out, nil
}

// sentences joins the lines a page has broken a sentence over, and cuts the
// lines holding several.
func sentences(page string) []string {
	var out []string
	var held string
	flush := func() {
		start := 0
		for _, at := range sentenceEnd.FindAllStringIndex(held, -1) {
			if abbreviated.MatchString(held[:at[0]+1]) {
				continue
			}
			out = append(out, strings.TrimSpace(held[start:at[0]+1]))
			start = at[0] + 2
		}
		if rest := strings.TrimSpace(held[start:]); rest != "" {
			out = append(out, rest)
		}
		held = ""
	}
	for l := range strings.SplitSeq(page, "\n") {
		l = strings.Join(strings.Fields(l), " ")
		first, _ := utf8.DecodeRuneInString(l)
		// Rows and addresses are left out as whole lines, so must stay whole.
		alone := statementRow.MatchString(held) || statementRow.MatchString(l) && !unfinished.MatchString(held) || unicode.IsDigit(first) && stock(l)
		if !alone && held != "" && l != "" && !strings.ContainsRune(".!?:", lastRune(held)) && (unicode.IsLower(first) || unicode.IsDigit(first)) {
			held += " " + l
			continue
		}
		flush()
		held = l
	}
	flush()
	return out
}

// sentenceEnd matches a sentence's end and the first letter of the next.
var sentenceEnd = regexp.MustCompile(`[.!?] \p{Lu}`)

// abbreviated matches a text whose full stop shortens a word and ends nothing.
var abbreviated = regexp.MustCompile(`(^|\P{L})(No|NO|Mr|MR|Mrs|MRS|Ms|MS|Dr|DR|St|ST|Ref|REF)\.$`)

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}

// lineHash is the hash of s folded and without figures, and how many words with
// a letter it has.
func lineHash(s string) (int64, int) {
	var kept []string
	for _, w := range splitWords(db.Fold(s)) {
		if t := strings.Map(func(r rune) rune {
			if unicode.IsDigit(r) {
				return -1
			}
			return r
		}, w.text); strings.IndexFunc(t, unicode.IsLetter) >= 0 {
			kept = append(kept, t)
		}
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(kept, " ")))
	return int64(h.Sum64()), len(kept) //nolint:gosec // only the bits matter
}

// statementRow is a line from a date, or a bare day of the month, to a sum, as
// the rows of a statement are.
var statementRow = regexp.MustCompile(`(?i)^(\d{4}[./-]\d{1,2}[./-]\d{1,2}|\d{1,2}([./-]\d{1,2}([./-]\d{2,4})?|[ -]` + month + `([ -]\d{4})?)|` +
	month + ` \d{1,2}(,? \d{4})?|0?[1-9]|[12]\d|3[01]) .*[£€$]?\d[.,]\d\d( ?(cr|dr))?$`)

const month = `(jan(uary)?|feb(ruary)?|mar(ch)?|apr(il)?|may|june?|july?|aug(ust)?|sep(t(ember)?)?|oct(ober)?|nov(ember)?|dec(ember)?)`

// unfinished matches a line that stops where its sentence cannot, so that what
// follows belongs to it even where it reads as a row.
var unfinished = regexp.MustCompile(`(?i)(,|\b(on|by|of|from|to))$`)

// figures reports whether s is mostly figures.
func figures(s string) bool {
	fields := strings.Fields(s)
	n := 0
	for _, f := range fields {
		if strings.IndexFunc(f, unicode.IsDigit) >= 0 {
			n++
		}
	}
	return n*2 > len(fields) || statementRow.MatchString(s)
}

// stockLines are sentences that stand on many papers and say nothing about the
// one they are on. They are matched in lower case, and are English only.
var stockLines = regexp.MustCompile(strings.Join([]string{
	// Numbers that name the account, the bill or the page.
	`^(your |our )?(reference|ref|account|customer|invoice|order)( (number|no|ref|reference|id))?\b\.?[ :#]*[a-z]{0,5}[-/ *]{0,6}\d`,
	`^(your |our )?(reference|account|customer|invoice) (number|no\b)`,
	`\bpage \d+ of \d+`,
	// Greetings.
	`^(dear|hello|hi|yours (sincerely|faithfully)|(kind |best )?regards|thank you for|thanks for)\b`,
	// Postal addresses.
	`^([a-z' ]{0,20}: )?(\d{1,4}[a-z]?,? [\p{L}'. -]{0,40}\b(street|road|avenue|lane|drive|close|way|court|place|square|crescent|terrace|gardens)\b(,? [\p{L} ]{0,30})?,?( [a-z]{1,2}\d[a-z\d]? ?\d[a-z]{2})?|po box \d+.{0,40})\.?$`,
	`^[\p{L} ]{0,30},? ?[a-z]{1,2}\d[a-z\d]? ?\d[a-z]{2}$`,
	// Opening hours.
	`\b(lines are open|opening (hours|times)|(we are|we're|we’re) open)\b`,
	`\bmonday (to|-|–) (friday|saturday|sunday)\b`,
	// Small print.
	`\bkeep this\b|\bfor your records\b`,
	`\bmanage (your|my) account\b`,
	`\bcalls (may be|are) (recorded|monitored)\b`,
	`\bpassword\b.*\b(tele)?phone\b|\b(tele)?phone\b.*\bpassword\b`,
	`\b(hard|difficult|struggling) to pay\b`,
	`\bif (anything|something)( here)? (looks|is) (wrong|incorrect)\b`,
}, "|"))

// stock reports whether line is one that is never quoted.
func stock(line string) bool { return stockLines.MatchString(strings.ToLower(line)) }

// cutPassage cuts s at a word to limits.PassageLetters.
func cutPassage(s string) string {
	rs := []rune(s)
	if len(rs) <= limits.PassageLetters {
		return s
	}
	head := string(rs[:limits.PassageLetters])
	if at := strings.LastIndexByte(head, ' '); at > 0 {
		head = head[:at]
	} else {
		head = string(rs[:limits.PassageLetters-1])
	}
	return strings.TrimRight(head, " ,;:-") + "…"
}

// StorePassages replaces a document's passages; vecs[i] belongs to passages[i].
func StorePassages(ctx context.Context, tx *sql.Tx, docID int64, model string, passages []Passage, vecs [][]float32) error {
	if len(passages) != len(vecs) {
		return fmt.Errorf("search: %d passages but %d vectors", len(passages), len(vecs))
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM passages WHERE document_id = ?`, docID); err != nil {
		return fmt.Errorf("search: clear passages: %w", err)
	}
	for i, p := range passages {
		scale, blob := pack(vecs[i])
		if _, err := tx.ExecContext(ctx, `INSERT INTO passages (document_id, n, page, model, line, text, scale, vec) VALUES (?,?,?,?,?,?,?,?)`,
			docID, i, p.Page, model, p.Line, p.Text, scale, blob); err != nil {
			return fmt.Errorf("search: write passage: %w", err)
		}
	}
	return nil
}

// quote gives each of docs the sentence of it closest to vec that is worth
// quoting, if any.
func quote(ctx context.Context, r DBTX, p authz.Principal, model string, vec []float32, docs []Near) error {
	qScale, qv := ai.Quantize(vec)
	used := map[int64]bool{} // whether a line stands on too many senders' papers
	for i := range docs {
		candidates, err := quotable(ctx, r, docs[i].DocID, model, qScale, qv)
		if err != nil {
			return err
		}
		if len(candidates) == 0 {
			continue
		}
		var names string
		if err := r.QueryRowContext(ctx, `SELECT d.title || ' ' || COALESCE(s.name, '') FROM documents d
			LEFT JOIN senders s ON s.id = d.sender_id WHERE d.id = ?`, docs[i].DocID).Scan(&names); err != nil {
			return fmt.Errorf("search: read names: %w", err)
		}
		named := map[string]bool{}
		for _, w := range splitWords(db.Fold(names)) {
			named[w.text] = true
		}
		for _, c := range candidates {
			if !slices.ContainsFunc(splitWords(db.Fold(c.Text)), func(w word) bool { return !named[w.text] }) {
				continue
			}
			common, ok := used[c.Line]
			if !ok {
				if common, err = widelyUsed(ctx, r, p, c.Line); err != nil {
					return err
				}
				used[c.Line] = common
			}
			if !common {
				docs[i].Page, docs[i].Quote = c.Page, strings.TrimSuffix(c.Text, ".")
				break
			}
		}
	}
	return nil
}

type candidate struct {
	Passage
	score float32
}

// quotable is a document's sentences close enough to quote, closest first.
func quotable(ctx context.Context, r DBTX, docID int64, model string, qScale float32, qv []int8) ([]candidate, error) {
	rows, err := r.QueryContext(ctx, `SELECT page, line, text, scale, vec FROM passages WHERE document_id = ? AND model = ? ORDER BY n`, docID, model)
	if err != nil {
		return nil, fmt.Errorf("search: scan passages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []candidate
	var buf []int8
	for rows.Next() {
		var c candidate
		var scale float32
		var blob []byte
		if err := rows.Scan(&c.Page, &c.Line, &c.Text, &scale, &blob); err != nil {
			return nil, fmt.Errorf("search: scan passages: %w", err)
		}
		if c.score = score(qScale, qv, scale, blob, &buf); c.score >= limits.MeaningQuoteFloor {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b candidate) int { return cmp.Compare(b.score, a.score) })
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: scan passages: %w", err)
	}
	return out, nil
}

// widelyUsed reports whether line is in documents of three senders or more,
// among all p may see: a filter must not hide how common it is.
func widelyUsed(ctx context.Context, r DBTX, p authz.Principal, line int64) (bool, error) {
	where, args := query.Where(p, query.Filter{}, "d", query.FacetNone)
	var senders int
	if err := r.QueryRowContext(ctx, `SELECT COUNT(DISTINCT d.sender_id) FROM passages g
		CROSS JOIN documents d ON d.id = g.document_id WHERE g.line = ? AND `+where, append([]any{line}, args...)...).Scan(&senders); err != nil {
		return false, fmt.Errorf("search: count senders: %w", err)
	}
	return senders >= 3, nil
}
