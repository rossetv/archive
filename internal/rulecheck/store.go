package rulecheck

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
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
}

type row struct {
	Judgement
	kept             bool
	abilities, tried int
}

func words(text string) []byte {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return sum[:]
}

func advice(text string, r row, found bool) Advice {
	a := Advice{Text: text, Judgement: r.Judgement, Kept: r.kept}
	a.Due = !found || r.tried < Abilities
	a.Failed = !a.Due && (r.Verdict == "" || r.abilities < Abilities)
	return a
}

// shipped reports whether text is one of the rules Archive ships with, which
// work without asking.
func shipped(text string) bool { return slices.Contains(classify.Defaults(), text) }

func stored(ctx context.Context, d *db.DB, list List, text string) (Advice, error) {
	if shipped(text) {
		return Advice{Text: text, Judgement: Judgement{Verdict: Works}}, nil
	}
	var r row
	err := d.R.QueryRowContext(ctx, `SELECT verdict, reason, rewrite, note, kept, abilities, tried
		FROM rule_advice WHERE list = ? AND words = ?`, list, words(text)).
		Scan(&r.Verdict, &r.Reason, &r.Rewrite, &r.Note, &r.kept, &r.abilities, &r.tried)
	if errors.Is(err, sql.ErrNoRows) {
		return advice(text, row{}, false), nil
	}
	return advice(text, r, true), err
}

// ForRules lists the advice on rules, in their order, without asking the AI.
func ForRules(ctx context.Context, d *db.DB, list List, rules []string) ([]Advice, error) {
	out := make([]Advice, 0, len(rules))
	for _, text := range rules {
		a, err := stored(ctx, d, list, strings.TrimSpace(text))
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
// comes with the provider's error. See Judge for rules.
func Check(ctx context.Context, d *db.DB, c *ai.Client, model string, list List, rules []string, i int) (Advice, error) {
	text := strings.TrimSpace(rules[i])
	a, err := stored(ctx, d, list, text)
	if err != nil || (a.Verdict != "" && !a.Due && !a.Failed) {
		return a, err
	}
	if c == nil {
		return a, ErrNotReady
	}
	j, asked := Judge(ctx, c, model, list, rules, i)
	// Stopped from outside, the attempt says nothing of the provider.
	if errors.Is(ctx.Err(), context.Canceled) {
		return a, ctx.Err()
	}
	// An attempt that ran out of time must still be recorded.
	ctx = context.WithoutCancel(ctx)
	if err := record(ctx, d, list, text, j, asked == nil); err != nil {
		return a, err
	}
	a, err = stored(ctx, d, list, text)
	return a, errors.Join(asked, err)
}

func record(ctx context.Context, d *db.DB, list List, text string, j Judgement, judged bool) error {
	now := time.Now().Unix()
	return d.Write(ctx, func(tx *sql.Tx) error {
		if !judged {
			_, err := tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, tried, at) VALUES (?, ?, ?, ?)
				ON CONFLICT (list, words) DO UPDATE SET tried = excluded.tried`, list, words(text), Abilities, now)
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, verdict, reason, rewrite, note, abilities, tried, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (list, words) DO UPDATE SET verdict = excluded.verdict, reason = excluded.reason,
				rewrite = excluded.rewrite, note = excluded.note, kept = 0,
				abilities = excluded.abilities, tried = excluded.tried, at = excluded.at`,
			list, words(text), j.Verdict, j.Reason, j.Rewrite, j.Note, Abilities, Abilities, now); err != nil {
			return err
		}
		if j.Rewrite == "" {
			return nil
		}
		// The check that wrote a suggestion vouches for it, so taking it costs no
		// other; a check of those words themselves counts for more.
		_, err := tx.ExecContext(ctx, `INSERT INTO rule_advice (list, words, verdict, abilities, tried, at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (list, words) DO NOTHING`,
			list, words(j.Rewrite), Works, Abilities, Abilities, now)
		return err
	})
}

// Keep remembers that the advice on text is not wanted, until the rule is
// judged again. It reports whether there was advice to set aside.
func Keep(ctx context.Context, d *db.DB, list List, text string) (bool, error) {
	var n int64
	err := d.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE rule_advice SET kept = 1
			WHERE list = ? AND words = ? AND verdict IN (?, ?)`, list, words(text), Improve, Broken)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n > 0, err
}

// Prune forgets what belongs to neither a rule of the list nor the suggestion
// for one. rules are all the current plain-language rules of the list.
func Prune(ctx context.Context, d *db.DB, list List, rules []string) error {
	current := map[string]bool{}
	for _, text := range rules {
		current[string(words(text))] = true
	}
	return d.Write(ctx, func(tx *sql.Tx) error {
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
