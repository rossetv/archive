package rulecheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
)

// ErrNotReady means a check needs the AI and there is no client for it.
var ErrNotReady = errors.New("rulecheck: no AI to ask")

// ErrUnstored means a check was made and nothing of it could be stored, not even
// that it was tried: asking again would pay again.
var ErrUnstored = errors.New("rulecheck: the check could not be stored")

// Advice is what is known of one rule.
type Advice struct {
	Text string
	// Judgement is empty when the rule was never judged.
	Judgement
	Kept bool // somebody chose to keep the rule as it is
	Due  bool // to be checked without being asked for
	// Failed means the last attempt brought no verdict. An older one stays.
	Failed bool
	Asked  bool // Check heard from the provider, or tried to

	pairsDue  bool // the words wait to be looked at for clashes
	pairsOnly bool // the verdict stands, so a check is for clashes alone
	attempts  int  // failures that count against the rule
	retryAt   int64
}

// maxAttempts is after how many failures a rule is left to a person.
const maxAttempts = 5

// retryAfter is how long after each counted failure the next try may be.
var retryAfter = []time.Duration{time.Hour, 4 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// Wanted reports whether the background is to check the rule at now.
func (a Advice) Wanted(now time.Time) bool {
	return a.Due || a.Failed && a.attempts < maxAttempts && !time.Unix(a.retryAt, 0).After(now)
}

// ProviderTrouble reports a failed check that says nothing of the rule: the
// provider refused the key or the model, is out of credit or cannot answer, or
// the request never left. A request refused as bad, an unusable answer and one
// that ran out of time are the rule's own.
func ProviderTrouble(err error) bool {
	var e *ai.Error
	switch {
	case !errors.As(err, &e):
		return false
	case e.Unsent:
		return true
	case errors.Is(err, context.DeadlineExceeded):
		return false
	}
	return e.Kind == ai.Temporary || e.Kind == ai.Auth || e.Kind == ai.Billing || e.NoModel
}

// Forgive forgets every counted failure, as when another model is chosen.
func Forgive(ctx context.Context, d *db.DB) error {
	return d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE rule_advice SET attempts = 0, retry_at = 0`)
		return err
	})
}

type row struct {
	Judgement
	kept, pairsDue   bool
	abilities, tried int
	judgedIn         []byte // nil unless the verdict rests on another rule
	triedIn          []byte
	attempts         int
	retryAt          int64
}

func words(text string) []byte {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return sum[:]
}

// listHash marks a list as it stands: its rules in their order.
func listHash(rules []string) []byte {
	trimmed := make([]string, len(rules))
	for i, text := range rules {
		trimmed[i] = strings.TrimSpace(text)
	}
	b, _ := json.Marshal(trimmed) // strings: cannot fail
	sum := sha256.Sum256(b)
	return sum[:]
}

func advice(text string, r row, found bool, in []byte) Advice {
	a := Advice{Text: text, Judgement: r.Judgement, Kept: r.kept}
	// Another rule has changed under a verdict that rests on one. Who kept the
	// rule as it is has no use for a new one.
	moved := r.judgedIn != nil && !r.kept && !bytes.Equal(r.judgedIn, in)
	a.Due = !found || r.tried < Abilities || (moved && !bytes.Equal(r.triedIn, in))
	a.Failed = !a.Due && (r.Verdict == "" || r.abilities < Abilities || moved || r.pairsDue)
	a.pairsDue, a.attempts, a.retryAt = r.pairsDue, r.attempts, r.retryAt
	a.pairsOnly = r.pairsDue && r.Verdict == Works && r.abilities >= Abilities
	return a
}

// oldPeopleRule is the People rule as it first shipped, which libraries still
// hold. It is not among the defaults, which are offered to be added.
const oldPeopleRule = "People: The person is the individual the document is mainly about or issued to, such as the policy holder, " +
	"the patient or the employee. Reuse an existing person when the name matches. Leave it empty for documents about a household or a company, or when no one is named."

// shipped reports whether text is one of the rules Archive ships or shipped
// with, which work without asking.
func shipped(text string) bool {
	return text == oldPeopleRule || slices.Contains(classify.Defaults(), text) || slices.Contains(classify.AttributeRules(), text)
}

// stored is the advice on text in the list that hashes to in.
func stored(ctx context.Context, d *db.DB, list List, text string, in []byte) (Advice, error) {
	if !shipped(text) {
		return lookup(ctx, d, list, text, words(text), in)
	}
	// Shipped words work without asking, unless a save left them to be looked at
	// for clashes.
	if list == Filing {
		a, err := lookup(ctx, d, list, text, words(text), in)
		if err != nil || a.pairsDue {
			return a, err
		}
	}
	return Advice{Text: text, Judgement: Judgement{Verdict: Works}}, nil
}

// lookup is the advice kept by the words w, which text is shown for.
func lookup(ctx context.Context, d *db.DB, list List, text string, w, in []byte) (Advice, error) {
	var r row
	err := d.R.QueryRowContext(ctx, `SELECT verdict, reason, rewrite, note, kept, abilities, tried, judged_in, tried_in,
			pairs_due, attempts, retry_at
		FROM rule_advice WHERE list = ? AND words = ?`, list, w).
		Scan(&r.Verdict, &r.Reason, &r.Rewrite, &r.Note, &r.kept, &r.abilities, &r.tried, &r.judgedIn, &r.triedIn,
			&r.pairsDue, &r.attempts, &r.retryAt)
	r.AboutAnother = r.judgedIn != nil
	if errors.Is(err, sql.ErrNoRows) {
		return advice(text, row{}, false, in), nil
	}
	return advice(text, r, true, in), err
}

// ForRules lists the advice on rules, in their order, without asking the AI.
// rules are all the current plain-language rules of the list.
func ForRules(ctx context.Context, d *db.DB, list List, rules []string) ([]Advice, error) {
	out := make([]Advice, 0, len(rules))
	in := listHash(rules)
	for _, text := range rules {
		a, err := stored(ctx, d, list, strings.TrimSpace(text), in)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// Check returns the advice on rules[i], asking the AI unless it already has a
// verdict for today's abilities. A nil client answers ErrNotReady where one is
// needed, and the rule stays due. When the call fails, the advice says so and
// comes with the provider's error; a call that never connected leaves the rule
// due as well. See Judge for rules; they need not be stored yet, so a rule can
// be checked before it is saved.
func Check(ctx context.Context, d *db.DB, c *ai.Client, model string, list List, rules []string, i int) (Advice, error) {
	text, in := strings.TrimSpace(rules[i]), listHash(rules)
	return verdict{
		read: func(ctx context.Context) (Advice, error) { return stored(ctx, d, list, text, in) },
		judge: func(ctx context.Context) (Judgement, []pairRow, error) {
			set, err := attributes.Load(ctx, d.R)
			if err != nil {
				return Judgement{}, nil, fmt.Errorf("rulecheck: %w", err)
			}
			j, found, err := Judge(ctx, c, model, set, list, rules, i)
			pairs := make([]pairRow, len(found))
			for n, f := range found {
				pairs[n] = keyedPair(rules, i, f)
			}
			return j, pairs, err
		},
		list:  list,
		words: words(text),
		in:    in,
		vouch: vouchNew(rules),
	}.check(ctx, d, c)
}

// vouchNew is what words offered in place of rules of a list are kept by: nil
// for words that are already a rule of it, which get a verdict of their own.
func vouchNew(rules []string) func(string) []byte {
	return func(offered string) []byte {
		if slices.ContainsFunc(rules, func(rule string) bool { return strings.TrimSpace(rule) == offered }) {
			return nil
		}
		return words(offered)
	}
}

// verdict is one thing to have judged: how it is read and asked about, and what
// it is kept by.
type verdict struct {
	read  func(context.Context) (Advice, error)
	judge func(context.Context) (Judgement, []pairRow, error)
	list  List
	words []byte
	in    []byte // the hash of the list it is judged in
	// vouch is what a suggestion is kept by, nil for one not to vouch for.
	vouch func(rewrite string) []byte
}

func (v verdict) check(ctx context.Context, d *db.DB, c *ai.Client) (Advice, error) {
	a, err := v.read(ctx)
	if err != nil || (a.Verdict != "" && !a.Due && !a.Failed) {
		return a, err
	}
	if c == nil {
		return a, ErrNotReady
	}
	j, pairs, asked := v.tryJudge(ctx)
	// Stopped from outside, the attempt says nothing of the provider.
	if asked != nil && errors.Is(ctx.Err(), context.Canceled) {
		return a, ctx.Err()
	}
	// The provider's error says no more than that it got no answer in time.
	if asked != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		asked = errors.Join(asked, context.DeadlineExceeded)
	}
	// An attempt that ran out of time must still be recorded.
	ctx = context.WithoutCancel(ctx)
	// A request that never left was no try: the rule stays as due as it was.
	var e *ai.Error
	if !errors.As(asked, &e) || !e.Unsent {
		if err := v.record(ctx, d, j, pairs, asked, a.pairsOnly); err != nil {
			if ProviderTrouble(asked) {
				return a, err
			}
			// A write that fails counts as a try too, or the rule would be paid
			// for again at every look.
			if v.record(ctx, d, j, nil, err, false) != nil {
				return a, fmt.Errorf("%w: %w", ErrUnstored, err)
			}
			asked = errors.Join(asked, err)
		}
	}
	a, err = v.read(ctx)
	a.Asked = true
	a.Failed = a.Failed || asked != nil
	return a, errors.Join(asked, err)
}

// tryJudge is judge with a panic returned as a failure, so that it is counted
// against the rule like any other.
func (v verdict) tryJudge(ctx context.Context) (j Judgement, pairs []pairRow, err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("rule check panicked", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = errors.New("rulecheck: the check panicked")
		}
	}()
	return v.judge(ctx)
}

// record stores what a check brought: the verdict and the pairs, or, after a
// failure, only that it was tried. With pairsOnly the verdict held stands.
func (v verdict) record(ctx context.Context, d *db.DB, j Judgement, pairs []pairRow, failure error, pairsOnly bool) error {
	now := time.Now()
	var judgedIn []byte
	if j.AboutAnother {
		judgedIn = v.in
	}
	return d.Write(ctx, func(tx *sql.Tx) error {
		if failure != nil {
			return v.recordTry(ctx, tx, failure, now)
		}
		if pairsOnly {
			if _, err := tx.ExecContext(ctx, `UPDATE rule_advice SET pairs_due = 0, tried = ?, attempts = 0, retry_at = 0, at = ?
				WHERE list = ? AND words = ?`, Abilities, now.Unix(), v.list, v.words); err != nil {
				return err
			}
			return savePairs(ctx, tx, v.list, pairs, v.vouch, now.Unix())
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, verdict, reason, rewrite, note, abilities, tried, judged_in, tried_in, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (list, words) DO UPDATE SET verdict = excluded.verdict, reason = excluded.reason,
				rewrite = excluded.rewrite, note = excluded.note,
				-- A kept rule is not asked about again for its list, so a keep found
				-- with the same abilities was said while this check ran. Said of a warning,
				-- it does not cover finding that the rule cannot work.
				kept = CASE WHEN excluded.verdict = 'works' OR rule_advice.abilities < excluded.abilities
					OR (excluded.verdict = 'broken' AND rule_advice.verdict = 'improve') THEN 0 ELSE rule_advice.kept END,
				abilities = excluded.abilities, tried = excluded.tried, judged_in = excluded.judged_in,
				tried_in = excluded.tried_in, at = excluded.at, pairs_due = 0, attempts = 0, retry_at = 0`,
			v.list, v.words, j.Verdict, j.Reason, j.Rewrite, j.Note, Abilities, Abilities, judgedIn, judgedIn, now.Unix()); err != nil {
			return err
		}
		if err := vouchOffered(ctx, tx, v.list, v.vouch, now.Unix(), j.Rewrite); err != nil {
			return err
		}
		return savePairs(ctx, tx, v.list, pairs, v.vouch, now.Unix())
	})
}

// recordTry notes a failed check, and counts it against the rule unless the
// provider was at fault.
func (v verdict) recordTry(ctx context.Context, tx *sql.Tx, failure error, now time.Time) error {
	var attempts int
	var retryAt int64
	err := tx.QueryRowContext(ctx, `SELECT attempts, retry_at FROM rule_advice WHERE list = ? AND words = ?`, v.list, v.words).
		Scan(&attempts, &retryAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !ProviderTrouble(failure) {
		attempts++
		retryAt = now.Add(retryAfter[min(attempts, len(retryAfter))-1]).Unix()
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, tried, tried_in, attempts, retry_at, at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (list, words) DO UPDATE SET tried = excluded.tried, tried_in = excluded.tried_in,
			attempts = excluded.attempts, retry_at = excluded.retry_at`,
		v.list, v.words, Abilities, v.in, attempts, retryAt, now.Unix())
	return err
}

// vouchFor records that offered words work: the check that wrote them vouches
// for them, so taking them costs no other. A check of those words themselves
// counts for more.
func vouchFor(ctx context.Context, tx *sql.Tx, list List, w []byte, now int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, verdict, abilities, tried, at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (list, words) DO UPDATE SET verdict = excluded.verdict, abilities = excluded.abilities,
			tried = excluded.tried, tried_in = NULL, attempts = 0, retry_at = 0, at = excluded.at
		WHERE rule_advice.verdict = ''`,
		list, w, Works, Abilities, Abilities, now)
	return err
}

// Recheck makes due again the classification rules that were not found to work:
// their verdicts depend on which attributes are on.
func Recheck(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE rule_advice SET tried = 0, attempts = 0, retry_at = 0 WHERE list = ? AND verdict <> ?`, Filing, Works)
	return err
}

// Keep remembers that the advice on text is not wanted, until the rule is
// judged again. It reports whether there was advice to set aside.
func Keep(ctx context.Context, d *db.DB, list List, text string) (bool, error) {
	return keep(ctx, d, list, words(text))
}

func keep(ctx context.Context, d *db.DB, list List, w []byte) (bool, error) {
	var n int64
	err := d.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE rule_advice SET kept = 1
			WHERE list = ? AND words = ? AND verdict IN (?, ?)`, list, w, Improve, Broken)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n > 0, err
}

// Prune forgets what belongs to neither a rule of the list nor the suggestion
// for one, and the pairs whose two rules are not both in the list. stored reads all the current plain-language rules of the list, inside
// the transaction so that no save comes between; it must use only tx.
func Prune(ctx context.Context, d *db.DB, list List, stored func(tx *sql.Tx) ([]string, error)) error {
	return d.Write(ctx, func(tx *sql.Tx) error {
		rules, err := stored(tx)
		if err != nil {
			return err
		}
		current := map[string]bool{}
		for _, text := range rules {
			current[string(words(text))] = true
		}
		res, err := tx.QueryContext(ctx, `SELECT words, rewrite FROM rule_advice WHERE list = ?`, list)
		if err != nil {
			return err
		}
		defer func() { _ = res.Close() }()
		keep, err := prunePairs(ctx, tx, list, rules)
		if err != nil {
			return err
		}
		var all [][]byte
		for res.Next() {
			var w []byte
			var rewrite string
			if err := res.Scan(&w, &rewrite); err != nil {
				return err
			}
			all = append(all, w)
			if current[string(w)] {
				keep[string(w)] = true
				if rewrite != "" {
					keep[string(words(rewrite))] = true
				}
			}
		}
		if err := res.Err(); err != nil {
			return err
		}
		for _, w := range all {
			if keep[string(w)] {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM rule_advice WHERE list = ? AND words = ?`, list, w); err != nil {
				return err
			}
		}
		return nil
	})
}
