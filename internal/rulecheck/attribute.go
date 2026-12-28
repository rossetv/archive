package rulecheck

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/db"
)

// Draft is an attribute's words, whether or not it is stored. A verdict is kept
// by Name, Kind and Rule together.
type Draft struct {
	// Key is that of the attribute being changed, empty for a new one. It keeps
	// the attribute's stored name out of the other attributes' names.
	Key  string
	Name string
	Kind attributes.Kind
	Rule string
}

func (a Draft) clean() Draft {
	a.Name, a.Rule = cleantext.Line(a.Name, math.MaxInt), strings.TrimSpace(a.Rule)
	return a
}

// words is what the verdict of a cleaned draft is kept by.
func (a Draft) words() []byte {
	b, _ := json.Marshal([]string{a.Name, string(a.Kind), a.Rule}) // strings: cannot fail
	return words(string(b))
}

// readyMade reports whether the draft is a ready-made attribute as it comes,
// with its full rule or, as an upgraded archive holds it, its short line.
func (a Draft) readyMade() bool {
	return slices.ContainsFunc(attributes.Ready(), func(r attributes.Attribute) bool {
		return a.Name == r.Name && a.Kind == r.Kind && (a.Rule == r.Rule || a.Rule == r.Line || a.Rule == r.Line+".")
	})
}

func storedAttribute(ctx context.Context, d *db.DB, a Draft) (Advice, error) {
	if a.readyMade() {
		return Advice{Text: a.Rule, Judgement: Judgement{Verdict: Works}}, nil
	}
	return lookup(ctx, d, Attribute, a.Rule, a.words(), nil)
}

// ForAttribute is the advice on the draft, without asking the AI. Its Text is
// the rule.
func ForAttribute(ctx context.Context, d *db.DB, draft Draft) (Advice, error) {
	return storedAttribute(ctx, d, draft.clean())
}

// CheckAttribute is Check for an attribute: its name, what goes in it and its
// rule are judged together.
func CheckAttribute(ctx context.Context, d *db.DB, c *ai.Client, model string, draft Draft) (Advice, error) {
	draft = draft.clean()
	return verdict{
		read: func(ctx context.Context) (Advice, error) { return storedAttribute(ctx, d, draft) },
		judge: func(ctx context.Context) (Judgement, []pairRow, error) {
			set, err := attributes.Load(ctx, d.R)
			if err != nil {
				return Judgement{}, nil, fmt.Errorf("rulecheck: %w", err)
			}
			j, err := judgeAttribute(ctx, c, model, set, draft)
			return j, nil, err
		},
		list:  Attribute,
		words: draft.words(),
		vouch: func(rewrite string) []byte {
			other := draft
			other.Rule = rewrite
			return other.words()
		},
	}.check(ctx, d, c)
}

// KeepAttribute is Keep for an attribute.
func KeepAttribute(ctx context.Context, d *db.DB, draft Draft) (bool, error) {
	return keep(ctx, d, Attribute, draft.clean().words())
}

// draftGrace spares a verdict on words that may still be being typed.
const draftGrace = 24 * time.Hour

// PruneAttributes forgets, once a day old, the verdicts on words that are neither
// those of an attribute in set that is not deleted nor the suggestion for one.
func PruneAttributes(ctx context.Context, d *db.DB, set attributes.Set) error {
	current := map[string]Draft{} // by their words
	for _, a := range set {
		if a.DeletedAt == 0 {
			own := Draft{Name: a.Name, Kind: a.Kind, Rule: a.Rule}.clean()
			current[string(own.words())] = own
		}
	}
	return d.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT words, rewrite, at FROM rule_advice WHERE list = ?`, Attribute)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		before := time.Now().Add(-draftGrace).Unix()
		suggested := map[string]bool{}
		var old [][]byte
		for rows.Next() {
			var w []byte
			var rewrite string
			var at int64
			if err := rows.Scan(&w, &rewrite, &at); err != nil {
				return err
			}
			if own, ok := current[string(w)]; ok && rewrite != "" {
				own.Rule = rewrite
				suggested[string(own.words())] = true
			}
			if at < before {
				old = append(old, w)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, w := range old {
			if _, ok := current[string(w)]; ok || suggested[string(w)] {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM rule_advice WHERE list = ? AND words = ?`, Attribute, w); err != nil {
				return err
			}
		}
		return nil
	})
}

func judgeAttribute(ctx context.Context, c *ai.Client, model string, set attributes.Set, draft Draft) (Judgement, error) {
	others := []string{}
	for _, a := range set {
		if a.On() && !a.ByArchive() && a.Key != draft.Key && !db.SameName(a.Name, draft.Name) {
			others = append(others, a.Name)
		}
	}
	var j Judgement
	err := ask(ctx, c, model, system(Attribute, set), schema, struct {
		List   List     `json:"list"`
		Name   string   `json:"name"`
		Holds  string   `json:"what_goes_in_it"`
		Rule   string   `json:"rule_to_check"`
		Others []string `json:"other_attributes"`
	}{Attribute, draft.Name, kindWords[draft.Kind], draft.Rule, others}, &j)
	if err != nil {
		return Judgement{}, err
	}
	// The verdict is kept by the attribute's own words, so none rests on another.
	j.AboutAnother = false
	j.Rewrite = unnamed(j.Rewrite, draft.Name)
	return clean(j, Attribute, draft.Rule)
}

// unnamed is rule without the attribute's name before it.
func unnamed(rule, name string) string {
	rule = strings.TrimSpace(rule)
	if n := len(name); len(rule) > n && rule[n] == ':' && strings.EqualFold(rule[:n], name) {
		return rule[n+1:]
	}
	return rule
}
