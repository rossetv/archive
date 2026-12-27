package web

import (
	"context"
	"strconv"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/rulecheck"
)

// rulesNeeding lists the rules that wait for p: the clashes, then the rules that
// can't work. Activity shows them and every count of it adds them.
func rulesNeeding(ctx context.Context, d *db.DB, p authz.Principal) ([]api.RuleNeed, error) {
	out := []api.RuleNeed{}
	// Activity is closed without View, and rules to whoever may not change them.
	if !p.Has(authz.View) || !p.Has(authz.ManageSettings) {
		return out, nil
	}
	stored, err := storedRules(ctx, d.R)
	if err != nil {
		return nil, err
	}
	rules := ruleTexts(stored)
	pairs, err := rulecheck.Pairs(ctx, d, rules)
	if err != nil {
		return nil, err
	}
	// A rule in a clash that waits shows as the clash alone.
	inClash := map[int]bool{}
	for _, pair := range pairs {
		if pair.Same || pair.Kept {
			continue
		}
		inClash[pair.Upper], inClash[pair.Lower] = true, true
		out = append(out, api.RuleNeed{List: string(rulecheck.Filing), ID: pairID(pair, stored),
			Numbers: []int{pair.Upper + 1, pair.Lower + 1}, Reason: pair.Reason})
	}
	advice, err := rulecheck.ForRules(ctx, d, rulecheck.Filing, rules)
	if err != nil {
		return nil, err
	}
	for i, a := range advice {
		if cantWork(a) && !inClash[i] {
			out = append(out, api.RuleNeed{List: string(rulecheck.Filing), ID: strconv.FormatInt(stored[i].ID, 10),
				Numbers: []int{i + 1}, Reason: a.Reason})
		}
	}
	// A collection rule says where documents go, as only those who see them all may hear.
	if seesEverything(p) {
		if out, err = collectionNeeds(ctx, d, out); err != nil {
			return nil, err
		}
	}
	set, err := attributes.Load(ctx, d.R)
	if err != nil {
		return nil, err
	}
	for _, attribute := range set {
		if !attribute.On() {
			continue
		}
		a, err := rulecheck.ForAttribute(ctx, d, attributeDraft(attribute))
		if err != nil {
			return nil, err
		}
		if cantWork(a) {
			out = append(out, api.RuleNeed{List: string(rulecheck.Attribute), ID: attribute.Key, Numbers: []int{},
				Name: attribute.Name, Reason: a.Reason})
		}
	}
	return out, nil
}

func cantWork(a rulecheck.Advice) bool { return a.Verdict == rulecheck.Broken && !a.Kept }

// collectionNeeds adds the plain-language collection rules that can't work, each
// numbered by its place among all the rules.
func collectionNeeds(ctx context.Context, d *db.DB, out []api.RuleNeed) ([]api.RuleNeed, error) {
	rows, err := d.R.QueryContext(ctx, `SELECT r.kind, r.value FROM collection_rules r
		JOIN collections c ON c.id = r.collection_id ORDER BY r.position, r.id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var rules []string
	var places []int
	for n := 1; rows.Next(); n++ {
		var kind, value string
		if err := rows.Scan(&kind, &value); err != nil {
			return nil, err
		}
		if kind == collections.AI {
			rules, places = append(rules, value), append(places, n)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	advice, err := rulecheck.ForRules(ctx, d, rulecheck.Collection, rules)
	if err != nil {
		return nil, err
	}
	for i, a := range advice {
		if cantWork(a) {
			out = append(out, api.RuleNeed{List: string(rulecheck.Collection), Numbers: []int{places[i]}, Reason: a.Reason})
		}
	}
	return out, nil
}
