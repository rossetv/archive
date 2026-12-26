package rulecheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
}

type row struct {
	Judgement
	kept             bool
	abilities, tried int
	judgedIn         []byte // nil unless the verdict rests on another rule
	triedIn          []byte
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
	a.Failed = !a.Due && (r.Verdict == "" || r.abilities < Abilities || moved)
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
	if shipped(text) {
		return Advice{Text: text, Judgement: Judgement{Verdict: Works}}, nil
	}
	return lookup(ctx, d, list, text, words(text), in)
}

// lookup is the advice kept by the words w, which text is shown for.
func lookup(ctx context.Context, d *db.DB, list List, text string, w, in []byte) (Advice, error) {
	var r row
	err := d.R.QueryRowContext(ctx, `SELECT verdict, reason, rewrite, note, kept, abilities, tried, judged_in, tried_in
		FROM rule_advice WHERE list = ? AND words = ?`, list, w).
		Scan(&r.Verdict, &r.Reason, &r.Rewrite, &r.Note, &r.kept, &r.abilities, &r.tried, &r.judgedIn, &r.triedIn)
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
// due as well. See Judge for rules.
func Check(ctx context.Context, d *db.DB, c *ai.Client, model string, list List, rules []string, i int) (Advice, error) {
	text, in := strings.TrimSpace(rules[i]), listHash(rules)
	return verdict{
		read: func(ctx context.Context) (Advice, error) { return stored(ctx, d, list, text, in) },
		judge: func(ctx context.Context) (Judgement, error) {
			set, err := attributes.Load(ctx, d.R)
			if err != nil {
				return Judgement{}, fmt.Errorf("rulecheck: %w", err)
			}
			return Judge(ctx, c, model, set, list, rules, i)
		},
		list:  list,
		words: words(text),
		in:    in,
		// Words that are already a rule of the list get a verdict of their own.
		vouch: func(rewrite string) []byte {
			if slices.ContainsFunc(rules, func(rule string) bool { return strings.TrimSpace(rule) == rewrite }) {
				return nil
			}
			return words(rewrite)
		},
	}.check(ctx, d, c)
}

// verdict is one thing to have judged: how it is read and asked about, and what
// it is kept by.
type verdict struct {
	read  func(context.Context) (Advice, error)
	judge func(context.Context) (Judgement, error)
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
	j, asked := v.judge(ctx)
	// Stopped from outside, the attempt says nothing of the provider.
	if asked != nil && errors.Is(ctx.Err(), context.Canceled) {
		return a, ctx.Err()
	}
	// An attempt that ran out of time must still be recorded.
	ctx = context.WithoutCancel(ctx)
	// A request that never left was no try: the rule stays as due as it was.
	var e *ai.Error
	if !errors.As(asked, &e) || !e.Unsent {
		if err := v.record(ctx, d, j, asked == nil); err != nil {
			return a, err
		}
	}
	a, err = v.read(ctx)
	a.Asked = true
	a.Failed = a.Failed || asked != nil
	return a, errors.Join(asked, err)
}

func (v verdict) record(ctx context.Context, d *db.DB, j Judgement, judged bool) error {
	now := time.Now().Unix()
	var judgedIn []byte
	if j.AboutAnother {
		judgedIn = v.in
	}
	return d.Write(ctx, func(tx *sql.Tx) error {
		if !judged {
			_, err := tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, tried, tried_in, at) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (list, words) DO UPDATE SET tried = excluded.tried, tried_in = excluded.tried_in`, v.list, v.words, Abilities, v.in, now)
			return err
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
				tried_in = excluded.tried_in, at = excluded.at`,
			v.list, v.words, j.Verdict, j.Reason, j.Rewrite, j.Note, Abilities, Abilities, judgedIn, judgedIn, now); err != nil {
			return err
		}
		if j.Rewrite == "" {
			return nil
		}
		suggestion := v.vouch(j.Rewrite)
		if suggestion == nil {
			return nil
		}
		// The check that wrote a suggestion vouches for it, so taking it costs no
		// other; a check of those words themselves counts for more.
		_, err := tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, verdict, abilities, tried, at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (list, words) DO UPDATE SET verdict = excluded.verdict, abilities = excluded.abilities,
				tried = excluded.tried, tried_in = NULL, at = excluded.at
			WHERE rule_advice.verdict = ''`,
			v.list, suggestion, Works, Abilities, Abilities, now)
		return err
	})
}

// Recheck makes due again the classification rules that were not found to work:
// their verdicts depend on which attributes are on.
func Recheck(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE rule_advice SET tried = 0 WHERE list = ? AND verdict <> ?`, Filing, Works)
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
// for one. stored reads all the current plain-language rules of the list, inside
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
		keep := map[string]bool{}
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
