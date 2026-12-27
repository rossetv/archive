package rulecheck

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/db"
)

const (
	maxQuoteRunes    = 300
	maxQuestionRunes = 300
	maxAnswerRunes   = 300 // what a household answers
	maxReadyRunes    = 120 // a ready answer offered to it
	maxReadyAnswers  = 3
	clashReason      = "The two can't both be followed."
	sameReason       = "Both ask for the same thing."
	whichOfTheTwo    = "Which of the two do you want where they disagree?"
	kindClash        = "clash"
	kindSame         = "same"
	// Which of the two is the particular rule that departs from the broader
	// one: in an answer of the rule checked and the other, as stored of a and b.
	kindExceptionHere  = "exception_here"
	kindExceptionThere = "exception_there"
	kindExceptionA     = "exception_a"
	kindExceptionB     = "exception_b"
	offerChange        = "change"
	offerMerge         = "merge"
	offerQuestion      = "ask"
)

var (
	// ErrNoPair means the two rules named are not a pair that is held.
	ErrNoPair = errors.New("rulecheck: no such pair")
	// ErrNotAsked means an answer came for a pair with no question to answer.
	ErrNotAsked = errors.New("rulecheck: nothing was asked")
)

// Offer is how a pair may be settled: new wording, one rule in place of both or
// a question.
type Offer struct {
	Rewrite  [2]string // empty for a rule that stays as it is
	Merged   string
	Note     string
	Question string
	Answers  []string
}

// Found is a pair one check found. Its Quotes, Rewrite and Except are of the
// rule checked, then of the other.
type Found struct {
	With int // the index of the other rule
	Same bool
	// Except marks a rule that is an exception to the other, broader one.
	Except [2]bool
	Quotes [2]string
	Reason string
	Offer
}

type rawPair struct {
	With       int      `json:"with"`
	Kind       string   `json:"kind"`
	QuoteHere  string   `json:"quote_here"`
	QuoteThere string   `json:"quote_there"`
	Reason     string   `json:"reason"`
	Offer      string   `json:"offer"`
	NewHere    string   `json:"new_here"`
	NewThere   string   `json:"new_there"`
	Merged     string   `json:"merged"`
	Note       string   `json:"note"`
	Question   string   `json:"question"`
	Answers    []string `json:"answers"`
}

// Question is one the AI asks, with ready answers.
type Question struct {
	Question string
	Answers  []string
}

// Pair is two rules of a list that clash or ask for the same thing. Texts,
// Quotes and Rewrite hold the upper rule's first.
type Pair struct {
	Upper, Lower int // indexes in the rules
	Texts        [2]string
	Same         bool
	Quotes       [2]string
	Reason       string
	Offer
	// Said is the last answer given, which led to the offer or to Question.
	Said string
	// First is the first question asked, nil when none was.
	First *Question
	Kept  bool
}

type exchange struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// pairRow is a pair as it is stored: by the words of its two rules, a's before b's.
type pairRow struct {
	a, b    []byte
	same    bool
	except  [2]bool
	quotes  [2]string
	reason  string
	rewrite [2]string
	merged  string
	note    string
	first   Question
	asked   []exchange
	next    Question // the second question, while it waits
	kept    bool
}

// waiting is the question that waits for an answer, empty when none does.
func (r pairRow) waiting() Question {
	if len(r.asked) == 0 {
		return r.first
	}
	return r.next
}

// byName tells a rule's number, which would be wrong once a rule moves.
var byName = regexp.MustCompile(`(?i)\brules?\b\s*(?:no\.?|number|#)?\s*\d`)

func cleanPairs(raw []rawPair, rules []string, i int) []Found {
	var out []Found
	seen := map[int]bool{}
	for _, p := range raw {
		j := p.With - 1
		if j < 0 || j >= len(rules) || j == i ||
			!slices.Contains([]string{kindClash, kindSame, kindExceptionHere, kindExceptionThere}, p.Kind) {
			continue
		}
		here, _ := quote(rules[i], p.QuoteHere)
		there, found := quote(rules[j], p.QuoteThere)
		if !found {
			if k, ok := onlyOther(rules, p.QuoteThere, i, j); ok {
				j = k
				there, _ = quote(rules[j], p.QuoteThere)
			}
		}
		if seen[j] {
			continue
		}
		f := Found{With: j, Same: p.Kind == kindSame,
			Except: [2]bool{p.Kind == kindExceptionHere, p.Kind == kindExceptionThere}, Quotes: [2]string{here, there}, Reason: short(p.Reason)}
		if f.Reason == "" || byName.MatchString(f.Reason) {
			f.Reason = clashReason
			if f.Same {
				f.Reason = sameReason
			}
		}
		kind := p.Offer
		if f.Same {
			kind = offerMerge
		}
		offer, ok := cleanOffer(kind, Offer{Rewrite: [2]string{p.NewHere, p.NewThere}, Merged: p.Merged, Note: p.Note,
			Question: p.Question, Answers: p.Answers}, [2]string{rules[i], rules[j]}, f.Quotes)
		if !ok {
			if f.Same {
				continue
			}
			offer = Offer{Question: whichOfTheTwo, Answers: readyQuotes(f.Quotes)}
		}
		f.Offer = offer
		seen[j] = true
		out = append(out, f)
	}
	return out
}

// cleanOffer bounds what kind of offer o names, and reports whether anything is
// left to offer. texts are the rules it would replace.
func cleanOffer(kind string, o Offer, texts, quotes [2]string) (Offer, bool) {
	var out Offer
	switch kind {
	case offerChange:
		for i, text := range o.Rewrite {
			line := newWording(text)
			// Half of a change may not settle the clash.
			if line == "" && cleantext.Line(text, math.MaxInt) != "" {
				return Offer{}, false
			}
			if line != cleantext.Line(texts[i], math.MaxInt) {
				out.Rewrite[i] = line
			}
		}
		if out.Rewrite == [2]string{} {
			return Offer{}, false
		}
	case offerMerge:
		if out.Merged = newWording(o.Merged); out.Merged == "" {
			return Offer{}, false
		}
	case offerQuestion:
		if out.Question = shortTo(o.Question, maxQuestionRunes); out.Question == "" {
			return Offer{}, false
		}
		for _, a := range o.Answers {
			a = shortTo(a, maxReadyRunes)
			if a != "" && !byName.MatchString(a) && len(out.Answers) < maxReadyAnswers && !slices.Contains(out.Answers, a) {
				out.Answers = append(out.Answers, a)
			}
		}
		if byName.MatchString(out.Question) {
			out.Question, out.Answers = whichOfTheTwo, nil
		}
		if len(out.Answers) < 2 {
			out.Answers = readyQuotes(quotes)
		}
		return out, true
	default:
		return Offer{}, false
	}
	if out.Note = short(o.Note); byName.MatchString(out.Note) {
		out.Note = ""
	}
	return out, true
}

// newWording is text as a save would store it, empty where a save would not.
func newWording(text string) string {
	line := cleantext.Line(text, math.MaxInt)
	if utf8.RuneCountInString(line) > maxRule {
		return ""
	}
	return line
}

// readyQuotes offers the two quotes as answers, or none where they read the same.
func readyQuotes(quotes [2]string) []string {
	a, b := shortTo(quotes[0], maxReadyRunes), shortTo(quotes[1], maxReadyRunes)
	if strings.EqualFold(a, b) {
		return nil
	}
	return []string{a, b}
}

// quote is given as rule spells it, and whether rule holds it. One it does not
// hold is kept as given; an empty one stands for the whole rule.
func quote(rule, given string) (string, bool) {
	rule, given = strings.TrimSpace(rule), strings.TrimSpace(given)
	if given == "" {
		return rule, true
	}
	in, at := folded(rule)
	sought, _ := folded(given)
	if i := strings.Index(string(in), string(sought)); i >= 0 {
		from := utf8.RuneCountInString(string(in)[:i])
		last := at[from+len(sought)-1]
		_, size := utf8.DecodeRuneInString(rule[last:])
		return rule[at[from] : last+size], true
	}
	return cleantext.Line(given, maxQuoteRunes), false
}

// folded is s without what a quotation may get wrong: case, runs of spaces and
// the kind of quotation mark. at holds where in s each of its runes began.
func folded(s string) (out []rune, at []int) {
	for i, r := range s {
		switch {
		case unicode.IsSpace(r):
			if len(out) > 0 && out[len(out)-1] == ' ' {
				continue
			}
			r = ' '
		case strings.ContainsRune("\"'`´‘’‚‛“”„‟«»‹›", r):
			r = '\''
		default:
			r = unicode.ToLower(r)
		}
		out, at = append(out, r), append(at, i)
	}
	return out, at
}

// onlyOther is the one rule that holds given, the checked one and j aside.
func onlyOther(rules []string, given string, checked, j int) (int, bool) {
	at, n := 0, 0
	for k, rule := range rules {
		if _, found := quote(rule, given); found && k != checked && k != j {
			at, n = k, n+1
		}
	}
	return at, n == 1 && strings.TrimSpace(given) != ""
}

// keyedPair is f, found by checking rules[i], as it is stored.
func keyedPair(rules []string, i int, f Found) pairRow {
	r := pairRow{a: words(rules[i]), b: words(rules[f.With]), same: f.Same, except: f.Except, quotes: f.Quotes, reason: f.Reason,
		rewrite: f.Rewrite, merged: f.Merged, note: f.Note, first: Question{f.Question, f.Answers}}
	if bytes.Compare(r.a, r.b) > 0 {
		r.a, r.b = r.b, r.a
		r.except[0], r.except[1] = r.except[1], r.except[0]
		r.quotes[0], r.quotes[1] = r.quotes[1], r.quotes[0]
		r.rewrite[0], r.rewrite[1] = r.rewrite[1], r.rewrite[0]
	}
	return r
}

func asJSON(v any) string {
	b, _ := json.Marshal(v) // strings: cannot fail
	if string(b) == "null" {
		return "[]"
	}
	return string(b)
}

// savePairs stores the pairs not yet held and vouches for the words they offer.
// One held as a plain clash becomes the exception a later check finds in it;
// what a person kept or answered on it stays.
func savePairs(ctx context.Context, tx *sql.Tx, list List, pairs []pairRow, vouch func(string) []byte, now int64) error {
	for _, p := range pairs {
		kind := kindClash
		switch {
		case p.same:
			kind = kindSame
		case p.except[0]:
			kind = kindExceptionA
		case p.except[1]:
			kind = kindExceptionB
		}
		var asked string
		err := tx.QueryRowContext(ctx, `INSERT INTO rule_pairs (list, a, b, kind, quote_a, quote_b, reason,
				rewrite_a, rewrite_b, merged, note, question, answers, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (list, a, b) DO UPDATE SET kind = excluded.kind,
				quote_a = iif(asked = '[]', excluded.quote_a, quote_a), quote_b = iif(asked = '[]', excluded.quote_b, quote_b),
				reason = iif(asked = '[]', excluded.reason, reason),
				rewrite_a = iif(asked = '[]', excluded.rewrite_a, rewrite_a), rewrite_b = iif(asked = '[]', excluded.rewrite_b, rewrite_b),
				merged = iif(asked = '[]', excluded.merged, merged), note = iif(asked = '[]', excluded.note, note),
				question = iif(asked = '[]', excluded.question, question), answers = iif(asked = '[]', excluded.answers, answers)
			WHERE kind = ? AND excluded.kind IN (?, ?)
			RETURNING asked`,
			list, p.a, p.b, kind, p.quotes[0], p.quotes[1], p.reason,
			p.rewrite[0], p.rewrite[1], p.merged, p.note, p.first.Question, asJSON(p.first.Answers), now,
			kindClash, kindExceptionA, kindExceptionB).Scan(&asked)
		// What the pair already held offers is what was vouched for.
		if errors.Is(err, sql.ErrNoRows) || err == nil && asked != "[]" {
			continue
		}
		if err != nil {
			return err
		}
		if err := vouchOffered(ctx, tx, list, vouch, now, p.rewrite[0], p.rewrite[1], p.merged); err != nil {
			return err
		}
	}
	return nil
}

func vouchOffered(ctx context.Context, tx *sql.Tx, list List, vouch func(string) []byte, now int64, offered ...string) error {
	for _, text := range offered {
		if text == "" {
			continue
		}
		if w := vouch(text); w != nil {
			if err := vouchFor(ctx, tx, list, w, now); err != nil {
				return err
			}
		}
	}
	return nil
}

func loadPairs(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, list List) ([]pairRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT a, b, kind, quote_a, quote_b, reason, rewrite_a, rewrite_b, merged, note,
			question, answers, asked, next_question, next_answers, kept
		FROM rule_pairs WHERE list = ? ORDER BY a, b`, list)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []pairRow
	for rows.Next() {
		var p pairRow
		var kind, answers, asked, nextAnswers string
		if err := rows.Scan(&p.a, &p.b, &kind, &p.quotes[0], &p.quotes[1], &p.reason, &p.rewrite[0], &p.rewrite[1], &p.merged, &p.note,
			&p.first.Question, &answers, &asked, &p.next.Question, &nextAnswers, &p.kept); err != nil {
			return nil, err
		}
		p.same = kind == kindSame
		p.except = [2]bool{kind == kindExceptionA, kind == kindExceptionB}
		if err := errors.Join(json.Unmarshal([]byte(answers), &p.first.Answers), json.Unmarshal([]byte(asked), &p.asked),
			json.Unmarshal([]byte(nextAnswers), &p.next.Answers)); err != nil {
			return nil, fmt.Errorf("rulecheck: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// placed lists, by their words, where the rules are.
func placed(rules []string) map[string][]int {
	at := map[string][]int{}
	for i, text := range rules {
		w := string(words(text))
		at[w] = append(at[w], i)
	}
	return at
}

// indexes are where the two rules of p are, upper first, and whether the upper
// one is p's a. Two rules with the same words pair as the first and second.
func (p pairRow) indexes(at map[string][]int) (upper, lower int, aUpper, ok bool) {
	a, b := at[string(p.a)], at[string(p.b)]
	if bytes.Equal(p.a, p.b) {
		if len(a) < 2 {
			return 0, 0, false, false
		}
		return a[0], a[1], true, true
	}
	if len(a) == 0 || len(b) == 0 {
		return 0, 0, false, false
	}
	if a[0] < b[0] {
		return a[0], b[0], true, true
	}
	return b[0], a[0], false, true
}

// followed reports whether p is an exception that stands above the broader rule,
// where their order has both followed.
func (p pairRow) followed(aUpper bool) bool {
	return aUpper && p.except[0] || !aUpper && p.except[1]
}

func (p pairRow) pair(rules []string, upper, lower int, aUpper bool) Pair {
	out := Pair{Upper: upper, Lower: lower, Texts: [2]string{strings.TrimSpace(rules[upper]), strings.TrimSpace(rules[lower])},
		Same: p.same, Quotes: p.quotes, Reason: p.reason, Kept: p.kept,
		Offer: Offer{Rewrite: p.rewrite, Merged: p.merged, Note: p.note}}
	if !aUpper {
		out.Quotes[0], out.Quotes[1] = out.Quotes[1], out.Quotes[0]
		out.Rewrite[0], out.Rewrite[1] = out.Rewrite[1], out.Rewrite[0]
	}
	waiting := p.waiting()
	out.Question, out.Answers = waiting.Question, append([]string{}, waiting.Answers...)
	if waiting.Question == "" {
		out.Answers = []string{}
	}
	if n := len(p.asked); n > 0 {
		out.Said = p.asked[n-1].Answer
	}
	if p.first.Question != "" {
		first := p.first
		out.First = &first
	}
	return out
}

// Pairs lists the pairs of which both rules are among rules, the current
// plain-language rules of the numbered list, from the top. An exception to a
// broader rule is listed only while it stands below that rule.
func Pairs(ctx context.Context, d *db.DB, rules []string) ([]Pair, error) {
	rows, err := loadPairs(ctx, d.R, Filing)
	if err != nil {
		return nil, err
	}
	at := placed(rules)
	out := []Pair{}
	for _, p := range rows {
		if upper, lower, aUpper, ok := p.indexes(at); ok && !p.followed(aUpper) {
			out = append(out, p.pair(rules, upper, lower, aUpper))
		}
	}
	slices.SortStableFunc(out, func(x, y Pair) int {
		return cmp.Or(cmp.Compare(x.Upper, y.Upper), cmp.Compare(x.Lower, y.Lower))
	})
	return out, nil
}

// findPair is the pair of the two rules that read texts, in either order.
func findPair(ctx context.Context, d *db.DB, rules []string, texts [2]string) (Pair, pairRow, bool, error) {
	rows, err := loadPairs(ctx, d.R, Filing)
	if err != nil {
		return Pair{}, pairRow{}, false, err
	}
	x, y := strings.TrimSpace(texts[0]), strings.TrimSpace(texts[1])
	at := placed(rules)
	for _, row := range rows {
		upper, lower, aUpper, ok := row.indexes(at)
		if !ok || row.followed(aUpper) {
			continue
		}
		p := row.pair(rules, upper, lower, aUpper)
		if p.Texts == [2]string{x, y} || p.Texts == [2]string{y, x} {
			return p, row, true, nil
		}
	}
	return Pair{}, pairRow{}, false, nil
}

// KeepPair remembers that the two rules that read texts are wanted as they are,
// for as long as both keep their words. It reports whether they are a pair.
func KeepPair(ctx context.Context, d *db.DB, rules []string, texts [2]string) (Pair, bool, error) {
	p, row, ok, err := findPair(ctx, d, rules, texts)
	if err != nil || !ok {
		return Pair{}, false, err
	}
	err = d.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE rule_pairs SET kept = 1 WHERE list = ? AND a = ? AND b = ?`, Filing, row.a, row.b)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		ok = n > 0
		return err
	})
	p.Kept = true
	return p, ok, err
}

// Answer settles the question a pair waits on with the household's answer: the
// AI offers a change that follows it or, once, asks again. With again, the
// answer is to the first question and what was asked since is forgotten. shown,
// where not empty, is the question the answer was given to: ErrNotAsked unless
// it is the one answered here, both before asking and when storing. A failure changes nothing. A nil client answers ErrNotReady.
func Answer(ctx context.Context, d *db.DB, c *ai.Client, model string, rules []string, texts [2]string, answer string, again bool, shown string) (Pair, error) {
	p, row, ok, err := findPair(ctx, d, rules, texts)
	switch {
	case err != nil:
		return Pair{}, err
	case !ok:
		return Pair{}, ErrNoPair
	}
	if answer = cleantext.Line(answer, maxAnswerRunes); answer == "" {
		return Pair{}, errors.New("rulecheck: no answer given")
	}
	asked, question := row.asked, row.waiting().Question
	if again {
		asked, question = nil, row.first.Question
	}
	if question == "" || shown != "" && shown != question {
		return Pair{}, ErrNotAsked
	}
	asked = append(slices.Clone(asked), exchange{question, answer})
	if c == nil {
		return Pair{}, ErrNotReady
	}
	set, err := attributes.Load(ctx, d.R)
	if err != nil {
		return Pair{}, fmt.Errorf("rulecheck: %w", err)
	}
	mayAsk := len(asked) == 1
	var raw struct {
		Offer    string   `json:"offer"`
		NewUpper string   `json:"new_upper"`
		NewLower string   `json:"new_lower"`
		Merged   string   `json:"merged"`
		Note     string   `json:"note"`
		Question string   `json:"question"`
		Answers  []string `json:"answers"`
	}
	err = ask(ctx, c, model, answering(set), answerSchema, struct {
		List   List       `json:"list"`
		Rules  []numbered `json:"rules"`
		Upper  int        `json:"upper"`
		Lower  int        `json:"lower"`
		Reason string     `json:"reason"`
		Asked  []exchange `json:"asked"`
		MayAsk bool       `json:"may_ask"`
	}{Filing, number(rules), p.Upper + 1, p.Lower + 1, p.Reason, asked, mayAsk}, &raw)
	if err != nil {
		return Pair{}, err
	}
	offer, ok := cleanOffer(raw.Offer, Offer{Rewrite: [2]string{raw.NewUpper, raw.NewLower}, Merged: raw.Merged, Note: raw.Note,
		Question: raw.Question, Answers: raw.Answers}, p.Texts, p.Quotes)
	if !ok || (raw.Offer == offerQuestion && !mayAsk) {
		return Pair{}, errors.New("rulecheck: bad answer: nothing that can be offered")
	}
	rewrite := offer.Rewrite
	if !bytes.Equal(row.a, words(p.Texts[0])) {
		rewrite[0], rewrite[1] = rewrite[1], rewrite[0]
	}
	// The answer is paid for, whoever has stopped waiting.
	ctx = context.WithoutCancel(ctx)
	err = d.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE rule_pairs SET rewrite_a = ?, rewrite_b = ?, merged = ?, note = ?,
				asked = ?, next_question = ?, next_answers = ?
			WHERE list = ? AND a = ? AND b = ? AND (? = '' OR iif(? OR asked = '[]', question, next_question) = ?)`,
			rewrite[0], rewrite[1], offer.Merged, offer.Note, asJSON(asked), offer.Question, asJSON(offer.Answers), Filing, row.a, row.b,
			shown, again, shown)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			// The pair went, or what waits on it changed while the AI thought.
			gone := ErrNoPair
			if shown != "" {
				gone = ErrNotAsked
			}
			return cmp.Or(err, gone)
		}
		return vouchOffered(ctx, tx, Filing, vouchNew(rules), time.Now().Unix(), rewrite[0], rewrite[1], offer.Merged)
	})
	if err != nil {
		return Pair{}, err
	}
	p, _, ok, err = findPair(ctx, d, rules, texts)
	if err == nil && !ok {
		err = ErrNoPair
	}
	return p, err
}

// Added is told of a save of the numbered list, before Prune forgets the old
// pairs: before and after are its plain-language rules. It marks the wording the
// save brings in that must still be looked at for clashes: a shipped rule put
// back beside the household's own, a second rule in the words of one already
// there, and wording the AI offered in place of a rule that also clashed with
// one it was not written together with.
func Added(ctx context.Context, d *db.DB, before, after []string) error {
	was, is := placed(before), placed(after)
	own := slices.ContainsFunc(after, func(text string) bool { return !shipped(strings.TrimSpace(text)) })
	return d.Write(ctx, func(tx *sql.Tx) error {
		pairs, err := loadPairs(ctx, tx, Filing)
		if err != nil {
			return err
		}
		// The rules each new wording of the household's was offered for.
		offered := map[string]map[string]bool{}
		for _, text := range after {
			text = strings.TrimSpace(text)
			if _, old := was[string(words(text))]; old || shipped(text) {
				continue
			}
			if offered[text], err = offeredFor(ctx, tx, pairs, text); err != nil {
				return err
			}
		}
		now := time.Now().Unix()
		for _, text := range after {
			text = strings.TrimSpace(text)
			w := words(text)
			// The save makes this the second rule in these words.
			twin := len(was[string(w)]) == 1 && len(is[string(w)]) > 1
			if len(was[string(w)]) > 0 && !twin {
				continue
			}
			if shipped(text) {
				if !own && !twin {
					continue
				}
				_, err = tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, verdict, abilities, tried, pairs_due, at)
					VALUES (?, ?, ?, ?, 0, 1, ?)
					ON CONFLICT (list, words) DO UPDATE SET verdict = excluded.verdict, abilities = excluded.abilities,
						tried = 0, pairs_due = 1, attempts = 0, retry_at = 0`, Filing, w, Works, Abilities, now)
			} else if twin || clashedElsewhere(pairs, text, offered, was, is) {
				_, err = tx.ExecContext(ctx, `UPDATE rule_advice SET pairs_due = 1, tried = 0, attempts = 0, retry_at = 0
					WHERE list = ? AND words = ? AND verdict = ?`, Filing, w, Works)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// offeredFor is the rules text was offered for, by a pair or by a rule's own
// verdict.
func offeredFor(ctx context.Context, tx *sql.Tx, pairs []pairRow, text string) (map[string]bool, error) {
	replaced := map[string]bool{}
	for _, p := range pairs {
		if p.rewrite[0] == text || p.merged == text {
			replaced[string(p.a)] = true
		}
		if p.rewrite[1] == text || p.merged == text {
			replaced[string(p.b)] = true
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT words FROM rule_advice WHERE list = ? AND rewrite = ?`, Filing, text)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var w []byte
		if err := rows.Scan(&w); err != nil {
			return nil, err
		}
		replaced[string(w)] = true
	}
	return replaced, rows.Err()
}

// clashedElsewhere reports whether a rule that text takes the place of has a
// pair with a rule still in the list whose offer does not hold text, or with one
// replaced by other new wording that the pair did not offer together with text.
// offered is what offeredFor says of each new wording. A kept pair counts too:
// the keeping was of the words that are gone.
func clashedElsewhere(pairs []pairRow, text string, offered map[string]map[string]bool, was, is map[string][]int) bool {
	gone := func(w []byte) bool { return len(was[string(w)]) > 0 && len(is[string(w)]) == 0 }
	stays := func(w []byte) bool { return len(is[string(w)]) > 0 }
	offers := func(p pairRow) bool { return p.rewrite[0] == text || p.rewrite[1] == text || p.merged == text }
	// Where nothing held says what text replaces, any rule that went may be it.
	takes := func(w []byte) bool { return gone(w) && (len(offered[text]) == 0 || offered[text][string(w)]) }
	apart := func(p pairRow, w []byte) bool {
		if !gone(w) {
			return false
		}
		for other, of := range offered {
			together := p.rewrite == [2]string{text, other} || p.rewrite == [2]string{other, text}
			if other != text && of[string(w)] && !together {
				return true
			}
		}
		return false
	}
	clashed := func(p pairRow, mine, theirs []byte) bool {
		return takes(mine) && (stays(theirs) && !offers(p) || apart(p, theirs))
	}
	return slices.ContainsFunc(pairs, func(p pairRow) bool { return clashed(p, p.a, p.b) || clashed(p, p.b, p.a) })
}

// prunePairs forgets the pairs whose two rules are not both in rules, and
// returns the words still offered by those that are.
func prunePairs(ctx context.Context, tx *sql.Tx, list List, rules []string) (map[string]bool, error) {
	pairs, err := loadPairs(ctx, tx, list)
	if err != nil {
		return nil, err
	}
	at := placed(rules)
	offered := map[string]bool{}
	for _, p := range pairs {
		if _, _, _, ok := p.indexes(at); !ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM rule_pairs WHERE list = ? AND a = ? AND b = ?`, list, p.a, p.b); err != nil {
				return nil, err
			}
			continue
		}
		for _, text := range []string{p.rewrite[0], p.rewrite[1], p.merged} {
			if text != "" {
				offered[string(words(text))] = true
			}
		}
	}
	return offered, nil
}
