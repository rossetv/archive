package mcp

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

// What Claude changes in the attributes themselves. A rule it writes reaches
// every later filing and a document could ask for one, so each change is put to
// the person first, and refused where it cannot be.

const (
	inSettings = "Do this in Archive, Settings, Attributes."
	undoable   = " You can undo this in Activity for 30 days."
	noFill     = "Nothing is filled in on documents already filed: the person can ask for that in Settings, Attributes."
)

var kindWords = map[attributes.Kind]string{
	attributes.One:     "one name from a list",
	attributes.Several: "several names from a list",
	attributes.ID:      "an ID that comes back, such as an account number",
	attributes.Text:    "free text",
	attributes.Date:    "a date",
	attributes.Amount:  "an amount of money",
}

// mayChange refuses what cannot be made at all, before anybody is asked.
func (t *tools) mayChange(ctx context.Context) error {
	switch {
	case !t.p.Admin():
		return store.ErrForbidden
	case !canAsk(ctx):
		return badInput(inSettings)
	}
	return t.listsCapped(ctx, 1)
}

// agreed is consent under the guard's lock, which is let go before the change:
// the check of a rule asks the AI, and nobody else's calls wait for that.
func (t *tools) agreed(ctx context.Context, tool string, args, what any, words string) (*sdk.CallToolResult, error) {
	t.g.mu.Lock()
	defer t.g.mu.Unlock()
	return t.consent(ctx, tool, args, what, words+undoable)
}

// ruleLine is a rule as it is shown and kept: one line, holding nothing the
// person cannot see.
func ruleLine(rule string) (string, error) {
	rule = cleantext.Line(rule, math.MaxInt)
	switch {
	case rule == "":
		return "", badInput("Say what goes in it: write a rule.")
	case utf8.RuneCountInString(rule) > limits.AttributeRuleRunes:
		return "", badInput(fmt.Sprintf("A rule can be %d characters at most.", limits.AttributeRuleRunes))
	}
	return rule, nil
}

func wholeRule(rule string) string { return "‘" + cleantext.PlainQuotes(rule) + "’" }

type changedAttribute struct {
	Attribute attributeOut `json:"attribute"`
	// Verdict is what the AI's check made of the rule, empty when there is none.
	Verdict   string `json:"verdict,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Suggested string `json:"suggested_rule,omitempty"`
	Batch     string `json:"batch,omitempty"`
	Message   string `json:"message,omitempty"`
}

func (t *tools) changed(a attrchange.Attribute, message string) changedAttribute {
	o := t.attributeOut(a.Attribute)
	o.Rule, o.Documents = a.Rule, &a.Documents
	out := changedAttribute{Attribute: o, Message: message}
	if a.Advice != nil {
		out.Verdict, out.Reason, out.Suggested = string(a.Advice.Verdict), a.Advice.Reason, a.Advice.Rewrite
	}
	return out
}

func (t *tools) logAttribute(ctx context.Context, action, key, name string) {
	t.audit(ctx, seclog.SettingChanged, map[string]any{"setting": "attributes", "action": action, "key": key, "name": name, "actor": "Claude"})
}

type createAttributeIn struct {
	Name string `json:"name" jsonschema:"what it is called, at most 40 characters"`
	Kind string `json:"kind" jsonschema:"what goes in it: one (one name from a list), several (names from a list), id (an ID that comes back), text, date or amount; it cannot be changed later"`
	Rule string `json:"rule" jsonschema:"what goes in it, in plain words the filing AI follows, at most 1000 characters"`
}

func (t *tools) createAttribute(ctx context.Context, in createAttributeIn) (any, error) {
	if err := t.mayChange(ctx); err != nil {
		return nil, err
	}
	rule, err := ruleLine(in.Rule)
	if err != nil {
		return nil, err
	}
	n := attrchange.New{Name: cleantext.Line(in.Name, math.MaxInt), Kind: attributes.Kind(in.Kind), Rule: rule}
	if n.Name == "" || utf8.RuneCountInString(n.Name) > limits.AttributeNameRunes {
		return nil, badInput(fmt.Sprintf("Give it a name of at most %d characters.", limits.AttributeNameRunes))
	}
	what, ok := kindWords[n.Kind]
	if !ok {
		return nil, badInput("kind must be one, several, id, text, date or amount")
	}
	words := fmt.Sprintf("Claude wants to add the attribute %s. It holds %s, which cannot be changed later. Its rule, in full: %s. "+
		"The AI follows it on every document filed from now on, in every collection.", shown(n.Name), what, wholeRule(rule))
	if res, err := t.agreed(ctx, "create_attribute", in, n, words); res != nil || err != nil {
		return res, err
	}
	before, err := t.lastAttributeChange(ctx)
	if err != nil {
		return nil, err
	}
	a, err := t.Attributes.Add(ctx, t.p, n)
	if err != nil {
		return nil, err
	}
	t.logAttribute(ctx, "add", a.Key, a.Name)
	out := t.changed(a, noFill)
	out.Batch = t.changeSince(ctx, before)
	return out, nil
}

type editAttributeIn struct {
	Attribute   string   `json:"attribute" jsonschema:"the attribute's key or name, from list_attributes"`
	Name        *string  `json:"name,omitempty" jsonschema:"a new name"`
	Rule        *string  `json:"rule,omitempty" jsonschema:"a new rule, which replaces the old one whole"`
	On          *bool    `json:"on,omitempty" jsonschema:"false hides its values until it is on again"`
	Ask         *bool    `json:"ask,omitempty" jsonschema:"whether an unsure AI asks in Review rather than leave it empty"`
	OnRows      *bool    `json:"on_rows,omitempty" jsonschema:"show its value on each row of the Library; only one attribute can"`
	Everywhere  *bool    `json:"everywhere,omitempty" jsonschema:"apply in every collection"`
	Collections *[]int64 `json:"collection_ids,omitempty" jsonschema:"apply only in these collections, from list_filter_values"`
}

// differs drops what the patch leaves as it is.
func differs(a attributes.Attribute, p attrchange.Patch) attrchange.Patch {
	same := func(is bool, want **bool) {
		if *want != nil && **want == is {
			*want = nil
		}
	}
	if p.Name != nil && *p.Name == a.Name {
		p.Name = nil
	}
	if p.Rule != nil && *p.Rule == a.Rule {
		p.Rule = nil
	}
	same(a.Enabled, &p.On)
	same(a.Ask, &p.Ask)
	same(a.OnRows, &p.OnRows)
	same(a.Everywhere, &p.Everywhere)
	if p.Collections != nil && slices.Equal(*p.Collections, a.Collections) {
		p.Collections = nil
	}
	return p
}

// patchWords says what a patch does to an attribute, one clause a member.
func (t *tools) patchWords(ctx context.Context, p attrchange.Patch) ([]string, error) {
	var out []string
	if p.Name != nil {
		out = append(out, "call it "+shown(*p.Name))
	}
	if p.Rule != nil {
		out = append(out, "change its rule, which in full becomes "+wholeRule(*p.Rule)+", followed on documents filed from now on")
	}
	flag := func(v *bool, yes, no string) {
		if v != nil {
			out = append(out, pick(*v, yes, no))
		}
	}
	flag(p.On, "turn it on", "turn it off, which hides what it holds until it is on again")
	flag(p.Ask, "have an unsure AI ask in Review", "have an unsure AI leave it empty rather than ask")
	flag(p.OnRows, "show it on each row of the Library", "take it off the Library's rows")
	flag(p.Everywhere, "use it in every collection", "use it only in chosen collections")
	if p.Collections != nil && (p.Everywhere == nil || !*p.Everywhere) {
		var names []string
		for _, id := range *p.Collections {
			// An undo may speak of one this person cannot see.
			if !query.SeesCollection(t.p, id) {
				continue
			}
			name, err := t.collectionName(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			names = append(names, shown(name))
		}
		if len(names) > 0 {
			out = append(out, "choose the collections "+every(names))
		}
	}
	return out, nil
}

func (t *tools) editAttribute(ctx context.Context, in editAttributeIn) (any, error) {
	if err := t.mayChange(ctx); err != nil {
		return nil, err
	}
	set, err := t.attrs(ctx)
	if err != nil {
		return nil, err
	}
	a, err := find(set, in.Attribute)
	if err != nil {
		return nil, err
	}
	patch := attrchange.Patch{On: in.On, Ask: in.Ask, OnRows: in.OnRows, Everywhere: in.Everywhere}
	if in.Name != nil {
		name := cleantext.Line(*in.Name, math.MaxInt)
		if name == "" || utf8.RuneCountInString(name) > limits.AttributeNameRunes {
			return nil, badInput(fmt.Sprintf("Give it a name of at most %d characters.", limits.AttributeNameRunes))
		}
		patch.Name = &name
	}
	if in.Rule != nil {
		rule, err := ruleLine(*in.Rule)
		if err != nil {
			return nil, err
		}
		patch.Rule = &rule
	}
	if in.Collections != nil {
		ids := slices.Compact(slices.Sorted(slices.Values(*in.Collections)))
		for _, id := range ids {
			if err := t.checkCollection(ctx, id); err != nil {
				return nil, err
			}
		}
		patch.Collections = &ids
		if patch.Everywhere == nil && len(ids) > 0 {
			everywhere := false
			patch.Everywhere = &everywhere
		}
	}
	patch = differs(a, patch)
	if patch == (attrchange.Patch{}) {
		got, err := t.Attributes.Get(ctx, t.p, a.Key)
		if err != nil {
			return nil, err
		}
		return t.changed(got, "nothing changed"), nil
	}
	clauses, err := t.patchWords(ctx, patch)
	if err != nil {
		return nil, err
	}
	words := "Claude wants to change the attribute " + shown(a.Name) + ": " + strings.Join(clauses, "; ") + "."
	if res, err := t.agreed(ctx, "edit_attribute", in, []any{a.Key, a.Name, patch}, words); res != nil || err != nil {
		return res, err
	}
	before, err := t.lastAttributeChange(ctx)
	if err != nil {
		return nil, err
	}
	got, err := t.Attributes.Edit(ctx, t.p, a.Key, patch)
	if err != nil {
		return nil, err
	}
	t.logAttribute(ctx, "edit", got.Key, got.Name)
	out := t.changed(got, "")
	out.Batch = t.changeSince(ctx, before)
	return out, nil
}

type mergeAttributesIn struct {
	Attribute string `json:"attribute" jsonschema:"the key or name of the attribute to merge away"`
	Into      string `json:"into" jsonschema:"the key or name of the one that is kept and takes its values"`
}

// kept is the value one document has where both attributes hold one.
func kept(from, into attributes.Attribute, m attrchange.MergeImpact) string {
	if m.Both == 0 {
		return ""
	}
	also := fmt.Sprintf(" %d of them also have %s", m.Both, shown(into.Name))
	if m.Both == 1 {
		also = " 1 of them also has " + shown(into.Name)
	}
	if into.Kind == attributes.Several {
		return also + ": there, both are kept."
	}
	return also + ": there, " + shown(into.Name) + " stays as it is."
}

func (t *tools) mergeAttributes(ctx context.Context, in mergeAttributesIn) (any, error) {
	if err := t.mayChange(ctx); err != nil {
		return nil, err
	}
	set, err := t.attrs(ctx)
	if err != nil {
		return nil, err
	}
	from, err := find(set, in.Attribute)
	if err != nil {
		return nil, err
	}
	into, err := find(set, in.Into)
	if err != nil {
		return nil, err
	}
	// Refuses what the merge itself would.
	m, err := t.Attributes.MergeImpact(ctx, t.p, from.Key, into.Key)
	if err != nil {
		return nil, err
	}
	lost, err := t.Attributes.Impact(ctx, t.p, from.Key)
	if err != nil {
		return nil, err
	}
	words := fmt.Sprintf("Claude wants to merge the attribute %s into %s: %s %s %s filled in.%s What it holds moves to %s, and %s is deleted. Its rule is not kept.",
		shown(from.Name), shown(into.Name), counted(m.Documents), pick(m.Documents == 1, "has", "have"), shown(from.Name),
		kept(from, into, m), shown(into.Name), shown(from.Name))
	if lost.NamesAccounts {
		words += " Accounts named after their sender will show only their ID."
	}
	if res, err := t.agreed(ctx, "merge_attributes", in, []any{from.Key, from.Name, into.Key, into.Name, m, lost.NamesAccounts}, words); res != nil || err != nil {
		return res, err
	}
	batch, err := t.Attributes.Merge(ctx, t.p, from.Key, into.Key)
	if err != nil {
		return nil, err
	}
	t.logAttribute(ctx, "merge", from.Key, from.Name)
	return changedOut{OK: true, Batch: batch}, nil
}

type deleteAttributeIn struct {
	Attribute string `json:"attribute" jsonschema:"the attribute's key or name, from list_attributes"`
}

// lost says what the documents lose with an attribute.
func lost(a attributes.Attribute, im attrchange.Impact) string {
	var out string
	if im.Documents > 0 || im.InTrash > 0 {
		out = fmt.Sprintf(" %s %s what it holds", counted(im.Documents), pick(im.Documents == 1, "loses", "lose"))
		if im.InTrash > 0 {
			out += fmt.Sprintf(", and %d more in the Trash", im.InTrash)
		}
		if n := len(im.Samples); n > 0 {
			var titles []string
			for _, title := range im.Samples {
				titles = append(titles, shown(title))
			}
			if more := im.Documents - n; more > 0 {
				titles = append(titles, fmt.Sprintf("%d more", more))
			}
			out += " (" + every(titles) + ")"
		}
		out += "."
	} else {
		out = " No document loses anything."
	}
	if n := im.Values; n > 0 {
		what := "name"
		if a.Kind == attributes.ID {
			what = "account"
		}
		out += fmt.Sprintf(" %d %s%s.", n, what, pick(n == 1, " goes with it", "s go with it"))
	}
	if im.NamesAccounts {
		out += " Accounts named after their sender will show only their ID."
	}
	return out
}

func (t *tools) deleteAttribute(ctx context.Context, in deleteAttributeIn) (any, error) {
	if err := t.mayChange(ctx); err != nil {
		return nil, err
	}
	set, err := t.attrs(ctx)
	if err != nil {
		return nil, err
	}
	a, err := find(set, in.Attribute)
	if err != nil {
		return nil, err
	}
	// Unconfirmed, a delete changes nothing and says what it would take.
	err = t.Attributes.Delete(ctx, t.p, a.Key, false)
	var impact *attrchange.ImpactError
	if !errors.As(err, &impact) {
		return nil, cmp.Or(err, errors.New("the delete did not say what it takes"))
	}
	words := "Claude wants to delete the attribute " + shown(impact.Name) + "." + lost(a, impact.Impact) +
		" Turning it off instead keeps what it holds."
	if res, err := t.agreed(ctx, "delete_attribute", in, []any{impact.Key, impact.Name, impact.Impact}, words); res != nil || err != nil {
		return res, err
	}
	before, err := t.lastAttributeChange(ctx)
	if err != nil {
		return nil, err
	}
	if err := t.Attributes.Delete(ctx, t.p, a.Key, true); err != nil {
		return nil, err
	}
	t.logAttribute(ctx, "delete", a.Key, a.Name)
	return changedOut{OK: true, Batch: t.changeSince(ctx, before)}, nil
}

// lastAttributeChange is the person's newest attribute change made by Claude.
func (t *tools) lastAttributeChange(ctx context.Context) (batch string, err error) {
	err = t.DB.R.QueryRowContext(ctx, "SELECT batch FROM attribute_changes WHERE user_id = ? AND via_claude = 1 ORDER BY id DESC LIMIT 1", t.p.UserID).Scan(&batch)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return batch, err
}

// changeSince is the batch of an attribute change recorded after before, or
// nothing. The change is made: a failure to read it must not lose the answer.
func (t *tools) changeSince(ctx context.Context, before string) string {
	batch, err := t.lastAttributeChange(ctx)
	if err != nil || batch == before {
		return ""
	}
	return batch
}

// isAttributeChange reports whether batch is a change to an attribute.
func (t *tools) isAttributeChange(ctx context.Context, batch string) (yes bool, err error) {
	err = t.DB.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM attribute_changes WHERE batch = ?)", batch).Scan(&yes)
	return yes, err
}

// change is the recorded change of batch, among those the person may hear of.
func (t *tools) change(ctx context.Context, batch string) (attrchange.Change, error) {
	for _, claude := range []bool{true, false} {
		all, err := t.Attributes.Changes(ctx, t.p, claude, 0)
		if err != nil {
			return attrchange.Change{}, err
		}
		if i := slices.IndexFunc(all, func(c attrchange.Change) bool { return c.Batch == batch }); i >= 0 {
			return all[i], nil
		}
	}
	return attrchange.Change{}, store.ErrNotFound
}

// undoAttribute takes back a change to an attribute, once the person said yes.
func (t *tools) undoAttribute(ctx context.Context, in undoIn) (any, error) {
	if err := t.mayChange(ctx); err != nil {
		return nil, err
	}
	c, err := t.change(ctx, in.Batch)
	if err != nil {
		return nil, err
	}
	switch {
	case c.Action == "undo":
		return nil, badInput("an undo cannot be undone")
	case c.Undone:
		return undoneOut{true, "It was already undone."}, nil
	case !c.CanUndo:
		return nil, badInput("This can no longer be undone.")
	}
	set, err := t.attrs(ctx)
	if err != nil {
		return nil, err
	}
	a, _ := set.ByKey(c.Key)
	var what, loss string
	var impact attrchange.Impact
	switch c.Action {
	case "add", "put_back":
		what = "the adding of " + shown(c.Name) + ", which deletes it"
		if a.DeletedAt == 0 {
			if impact, err = t.Attributes.Impact(ctx, t.p, c.Key); err != nil {
				return nil, err
			}
			loss = lost(a, impact)
		}
	case "edit":
		clauses, err := t.patchWords(ctx, c.Old)
		if err != nil {
			return nil, err
		}
		what = "the change to " + shown(a.Name) + ", which would " + strings.Join(clauses, "; ")
	case "delete":
		what = "the deleting of " + shown(c.Name) + ", which brings it back with what it held"
	case "merge":
		what = fmt.Sprintf("the merge of %s into %s, which brings %s back and takes off %s what the merge put there",
			shown(c.Name), shown(c.Into), shown(c.Name), shown(c.Into))
	}
	words := fmt.Sprintf("Claude wants to undo a change %s made: %s.%s", t.madeBy(c.UserID, c.ViaClaude, c.Who), what, loss)
	if res, err := t.consent(ctx, "undo", in, []any{c.Batch, what, impact}, words); res != nil || err != nil {
		return res, err
	}
	// Only a loss the person has read is confirmed.
	_, err = t.Attributes.Undo(ctx, t.p, c.Batch, impact.Documents+impact.InTrash > 0)
	var unseen *attrchange.ImpactError
	if errors.As(err, &unseen) {
		return nil, badInput("Documents you were not told of hold values of “" + unseen.Name + "”, so nothing was changed. " + inSettings)
	}
	if err != nil {
		return nil, err
	}
	t.logAttribute(ctx, "undo", c.Key, c.Name)
	return undoneOut{true, "Undone."}, nil
}
