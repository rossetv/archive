package rulecheck

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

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
		judge: func(ctx context.Context) (Judgement, error) {
			set, err := attributes.Load(ctx, d.R)
			if err != nil {
				return Judgement{}, fmt.Errorf("rulecheck: %w", err)
			}
			return judgeAttribute(ctx, c, model, set, draft)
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

func judgeAttribute(ctx context.Context, c *ai.Client, model string, set attributes.Set, draft Draft) (Judgement, error) {
	others := []string{}
	for _, a := range set {
		if a.On() && a.Key != draft.Key && !db.SameName(a.Name, draft.Name) {
			others = append(others, a.Name)
		}
	}
	j, err := ask(ctx, c, model, system(Attribute, set), struct {
		List   List     `json:"list"`
		Name   string   `json:"name"`
		Holds  string   `json:"what_goes_in_it"`
		Rule   string   `json:"rule_to_check"`
		Others []string `json:"other_attributes"`
	}{Attribute, draft.Name, kindWords[draft.Kind], draft.Rule, others})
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
