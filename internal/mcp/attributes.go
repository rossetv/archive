package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/store"
)

// attrs are the attributes whose key or name the person is answered about, so
// that any other is to every tool one that does not exist.
func (t *tools) attrs(ctx context.Context) (attributes.Set, error) {
	all, err := attributes.Load(ctx, t.DB.R)
	if err != nil {
		return nil, err
	}
	var out attributes.Set
	for _, a := range all {
		heard, err := store.HearsKey(ctx, t.DB.R, t.p, a)
		if err != nil {
			return nil, err
		}
		if heard {
			out = append(out, a)
		}
	}
	return out, nil
}

// find is the attribute that is not deleted and has ref as its key or name.
func find(set attributes.Set, ref string) (attributes.Attribute, error) {
	ref = strings.TrimSpace(ref)
	if a, ok := set.ByKey(ref); ok && a.DeletedAt == 0 {
		return a, nil
	}
	for _, a := range set {
		if a.DeletedAt == 0 && db.SameName(a.Name, ref) {
			return a, nil
		}
	}
	return attributes.Attribute{}, badInput("there is no attribute " + shown(ref) + "; see list_attributes")
}

// usable refuses an attribute that is off, whose values nobody is to see or change.
func usable(a attributes.Attribute) error {
	switch {
	case a.DeletedAt != 0:
		return badInput("“" + a.Name + "” is deleted. Bring it back in Activity first.")
	case !a.Enabled:
		return badInput("“" + a.Name + "” is off. Turn it on in Settings first.")
	}
	return nil
}

func isList(a attributes.Attribute) bool { return a.Source() != (attributes.Source{}) }

// listOf is the attribute whose list of values kind names, one that is on.
func (t *tools) listOf(ctx context.Context, kind string) (attributes.Attribute, error) {
	set, err := t.attrs(ctx)
	if err != nil {
		return attributes.Attribute{}, err
	}
	a, err := find(set, kind)
	if err != nil {
		return a, err
	}
	if !isList(a) {
		return a, badInput("“" + a.Name + "” keeps no list of values")
	}
	return a, usable(a)
}

// plain is the word for one of the first four lists while it has its own name.
func plain(a attributes.Attribute) (one, many string) {
	for _, w := range [][4]string{
		{"sender", "Sender", "sender", "senders"}, {"type", "Type", "type", "types"},
		{"tag", "Tags", "tag", "tags"}, {"person", "People", "person", "people"},
	} {
		if a.Builtin == w[0] && a.Name == w[1] {
			return w[2], w[3]
		}
	}
	return "", ""
}

// thing is how a question speaks of one value, already quoted.
func thing(a attributes.Attribute, quoted string) string {
	if one, _ := plain(a); one != "" {
		return "the " + one + " " + quoted
	}
	return quoted + " in " + shown(a.Name)
}

type attrFilter struct {
	Attribute string  `json:"attribute" jsonschema:"the attribute's key or name, from list_attributes"`
	ValueIDs  []int64 `json:"value_ids,omitempty" jsonschema:"for a list or account attribute: ids from list_filter_values"`
	From      string  `json:"from,omitempty" jsonschema:"for a date or amount attribute: the lowest, a date as YYYY-MM-DD or a figure"`
	To        string  `json:"to,omitempty" jsonschema:"the highest"`
}

// filter reads what a listing tool was asked to narrow by.
func (t *tools) filter(ctx context.Context, f filterIn, q string) (query.Filter, error) {
	set, err := t.attrs(ctx)
	if err != nil {
		return query.Filter{}, err
	}
	v := f.values(q)
	for _, c := range f.Attributes {
		a, err := find(set, c.Attribute)
		if err != nil {
			return query.Filter{}, err
		}
		// Ignored, the answer would read as filtered when it is not.
		if err := usable(a); err != nil {
			return query.Filter{}, err
		}
		ranged := c.From != "" || c.To != ""
		switch {
		case isList(a) && !ranged && len(c.ValueIDs) > 0:
			for _, id := range c.ValueIDs {
				v.Add(a.Key, fmt.Sprint(id))
			}
		case (a.Kind == attributes.Date || a.Kind == attributes.Amount) && ranged && len(c.ValueIDs) == 0:
			if c.From != "" {
				v.Set(a.Key+".from", c.From)
			}
			if c.To != "" {
				v.Set(a.Key+".to", c.To)
			}
		case isList(a):
			return query.Filter{}, badInput("filter “" + a.Name + "” by value_ids")
		case a.Kind == attributes.Date || a.Kind == attributes.Amount:
			return query.Filter{}, badInput("filter “" + a.Name + "” by from and to")
		default:
			return query.Filter{}, badInput("“" + a.Name + "” cannot be filtered by: search_documents finds its words")
		}
	}
	out, err := query.ParseWith(v, set)
	if err != nil {
		return out, badInput(err.Error())
	}
	return out, nil
}

type attrFacetValue struct {
	Value any      `json:"value"`
	Name  string   `json:"name"`
	Of    string   `json:"of,omitempty"`
	ID    string   `json:"id,omitempty"`
	IDs   []string `json:"ids,omitempty"`
	Count int      `json:"count"`
}

type attrFacet struct {
	Key      string           `json:"key"`
	Name     string           `json:"name"`
	Values   []attrFacetValue `json:"values,omitempty"`
	Any      bool             `json:"any,omitempty"`
	Currency string           `json:"currency,omitempty"`
}

func attrFacets(set attributes.Set, in []api.AttributeFacet) []attrFacet {
	var out []attrFacet
	for _, f := range in {
		a, _ := set.ByKey(f.Key)
		o := attrFacet{Key: f.Key, Name: a.Name, Any: f.Any, Currency: f.Currency}
		for _, v := range f.Values {
			o.Values = append(o.Values, attrFacetValue{Value: number(v.Value), Name: v.Name, Of: v.Of, ID: v.ID, IDs: v.IDs, Count: v.Count})
		}
		out = append(out, o)
	}
	return out
}

type accountsIn struct {
	Attribute string `json:"attribute,omitempty" jsonschema:"the key or name of one account attribute; all of them without it"`
}

type accountOut struct {
	Value  int64    `json:"value_id"`
	Name   string   `json:"name"`
	IDs    []string `json:"ids"`
	Sender string   `json:"sender,omitempty"`
	Count  int      `json:"count"`
}

type accountsOf struct {
	Key      string       `json:"key"`
	Name     string       `json:"name"`
	Accounts []accountOut `json:"accounts"`
}

func (t *tools) listAccounts(ctx context.Context, in accountsIn) (any, error) {
	if !t.p.Has(authz.View) {
		return nil, store.ErrForbidden
	}
	set, err := t.attrs(ctx)
	if err != nil {
		return nil, err
	}
	of := slices.DeleteFunc(slices.Clone(set), func(a attributes.Attribute) bool { return !a.On() || a.Kind != attributes.ID })
	if in.Attribute != "" {
		a, err := find(set, in.Attribute)
		if err != nil {
			return nil, err
		}
		if err := usable(a); err != nil {
			return nil, err
		}
		if a.Kind != attributes.ID {
			return nil, badInput("“" + a.Name + "” has no accounts")
		}
		of = attributes.Set{a}
	}
	out := struct {
		Notice     string       `json:"notice"`
		Attributes []accountsOf `json:"attributes"`
	}{untrustedNotice, []accountsOf{}}
	for _, a := range of {
		accounts, err := t.Store.Accounts(ctx, t.p, a)
		if err != nil {
			return nil, err
		}
		list := accountsOf{Key: a.Key, Name: a.Name, Accounts: []accountOut{}}
		for _, x := range accounts {
			var first string
			if len(x.IDs) > 0 {
				first = x.IDs[0]
			}
			list.Accounts = append(list.Accounts, accountOut{x.ID, x.Written(first), append([]string{}, x.IDs...), x.Of, x.Count})
		}
		out.Attributes = append(out.Attributes, list)
	}
	return out, nil
}

// attributeOut is an attribute as Claude is told of it. The rule, the count and
// the verdict are for administrators, as Settings is.
type attributeOut struct {
	Key         string  `json:"key"`
	Name        string  `json:"name"`
	Kind        string  `json:"kind"`
	On          bool    `json:"on"`
	Everywhere  bool    `json:"everywhere"`
	Collections []int64 `json:"collection_ids,omitempty"`
	// Also stands for the collections of it that the person cannot see.
	Also      string `json:"also_in,omitempty"`
	Unsure    string `json:"unsure"`
	OnRows    bool   `json:"on_rows"`
	Rule      string `json:"rule,omitempty"`
	Documents *int   `json:"documents,omitempty"`
}

func (t *tools) attributeOut(a attributes.Attribute) attributeOut {
	out := attributeOut{Key: a.Key, Name: a.Name, Kind: string(a.Kind), On: a.On(), Everywhere: a.Everywhere,
		Unsure: string(a.Unsure), OnRows: a.OnRows}
	if !a.Everywhere {
		for _, c := range a.Collections {
			if query.SeesCollection(t.p, c) {
				out.Collections = append(out.Collections, c)
			} else {
				out.Also = "another collection"
			}
		}
	}
	return out
}

func (t *tools) listAttributes(ctx context.Context, _ struct{}) (any, error) {
	if !t.p.Has(authz.View) && !t.p.Admin() {
		return nil, store.ErrForbidden
	}
	out := struct {
		Attributes []attributeOut `json:"attributes"`
	}{[]attributeOut{}}
	if t.p.Admin() {
		all, err := t.Attributes.Overview(ctx, t.p)
		if err != nil {
			return nil, err
		}
		for _, a := range all.Attributes {
			o := t.attributeOut(a.Attribute)
			o.Rule, o.Documents = a.Rule, &a.Documents
			out.Attributes = append(out.Attributes, o)
		}
		return out, nil
	}
	set, err := t.attrs(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range set {
		if a.DeletedAt == 0 {
			out.Attributes = append(out.Attributes, t.attributeOut(a))
		}
	}
	return out, nil
}
