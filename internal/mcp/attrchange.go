package mcp

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

// What Claude changes in the attributes themselves. A rule it writes reaches
// every later filing and a document could ask for one, so each change is put to
// the person first, and refused where it cannot be.

const (
	inSettings = "Do this in Archive, Settings, Filing."
	undoable   = " You can undo this in Activity for 30 days."
	noFill     = "Nothing is filled in on documents already filed: fill_attribute does that, if the person asks for it."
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

// consentAlone is consent under the guard's lock, which is let go before the
// change: a change may ask the AI, and nobody else's calls wait for that.
func (t *tools) consentAlone(ctx context.Context, tool string, args, what any, words string) (*sdk.CallToolResult, error) {
	t.g.mu.Lock()
	defer t.g.mu.Unlock()
	return t.consent(ctx, tool, args, what, words)
}

// agreed asks about a change that can be undone.
func (t *tools) agreed(ctx context.Context, tool string, args, what any, words string) (*sdk.CallToolResult, error) {
	// The words too: a yes is to what was read, not to what has changed since.
	return t.consentAlone(ctx, tool, args, []any{what, words}, words+undoable)
}

// oneLine is text as it is shown and kept: one line, holding nothing the person
// cannot see.
func oneLine(s string) string { return cleantext.Line(cleantext.Blanks(s), math.MaxInt) }

func ruleLine(rule string) (string, error) {
	rule = oneLine(rule)
	switch {
	case rule == "":
		return "", badInput("Say what goes in it: write a rule.")
	case utf8.RuneCountInString(rule) > limits.AttributeRuleRunes:
		return "", badInput(fmt.Sprintf("A rule can be %d characters at most.", limits.AttributeRuleRunes))
	}
	return rule, nil
}

func wholeRule(rule string) string { return "‘" + cleantext.PlainQuotes(oneLine(rule)) + "’" }

// label is how a question about documents names an attribute: bare while a
// ready-made one has its own name, else quoted, as a person chose the words.
func label(a attributes.Attribute) string {
	if slices.ContainsFunc(attributes.Ready(), func(r attributes.Attribute) bool { return r.Builtin == a.Builtin && r.Name == a.Name }) {
		return a.Name
	}
	return shown(a.Name)
}

// noun is label for a history field, with the plain word of the first few.
func noun(set attributes.Set, field string) string {
	word := set.Word(field)
	if a, ok := set.ByKey(attributes.KeyOfHistoryField(field)); ok && word == a.Name {
		return label(a)
	}
	return word
}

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
	n := attrchange.New{Name: oneLine(in.Name), Kind: attributes.Kind(in.Kind), Rule: rule}
	if n.Name == "" || utf8.RuneCountInString(n.Name) > limits.AttributeNameRunes {
		return nil, badInput(fmt.Sprintf("Give it a name of at most %d characters.", limits.AttributeNameRunes))
	}
	what, ok := kindWords[n.Kind]
	if !ok {
		return nil, badInput("kind must be one, several, id, text, date or amount")
	}
	set, err := t.attrs(ctx)
	if err != nil {
		return nil, err
	}
	on := true
	if err := attrchange.Check(set, attributes.Attribute{}, attrchange.Patch{Name: &n.Name, On: &on}); err != nil {
		return nil, err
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
	Unsure      *string  `json:"unsure,omitempty" jsonschema:"what an unsure AI does: guess (use its best guess), ask (ask in Activity) or leave (leave it empty)"`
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
	if p.Unsure != nil && *p.Unsure == a.Unsure {
		p.Unsure = nil
	}
	same(a.OnRows, &p.OnRows)
	same(a.Everywhere, &p.Everywhere)
	if p.Collections != nil && slices.Equal(*p.Collections, a.Collections) {
		p.Collections = nil
	}
	return p
}

// places says which collections these are, naming only those the person sees.
func (t *tools) places(ctx context.Context, ids []int64) (string, error) {
	var names []string
	var others bool
	for _, id := range ids {
		name, err := t.collectionName(ctx, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return "", err
		case query.SeesCollection(t.p, id):
			names = append(names, shown(name))
		default:
			others = true
		}
	}
	if others {
		names = append(names, "another collection")
	}
	return cmp.Or(every(names), "no collection"), nil
}

// onRows is the attribute other than id that shows on the Library's rows.
func onRows(set attributes.Set, id int64) (attributes.Attribute, bool) {
	i := slices.IndexFunc(set, func(o attributes.Attribute) bool { return o.OnRows && o.DeletedAt == 0 && o.ID != id })
	if i < 0 {
		return attributes.Attribute{}, false
	}
	return set[i], true
}

// full reports whether no further attribute can be on.
func full(set attributes.Set) bool {
	on := true
	return attrchange.Check(set, attributes.Attribute{}, attrchange.Patch{On: &on}) != nil
}

// patchWords says what a patch does to a, one clause a member. An undo gives
// way where an edit is refused or takes a place from another.
func (t *tools) patchWords(ctx context.Context, set attributes.Set, a attributes.Attribute, p attrchange.Patch, undo bool) ([]string, error) {
	var out []string
	if p.Name != nil {
		out = append(out, "call it "+shown(*p.Name))
	}
	if p.Rule != nil {
		out = append(out, "change its rule, which in full becomes "+wholeRule(*p.Rule)+", followed on documents filed from now on")
	}
	if p.On != nil {
		switch {
		case !*p.On:
			words := "turn it off, which hides what it holds until it is on again"
			impact, err := t.Attributes.Impact(ctx, t.p, a.Key)
			if err != nil {
				return nil, err
			}
			if impact.NamesAccounts {
				words += ", and has accounts named after their sender show only their ID"
			}
			out = append(out, words)
		case undo && full(set):
			out = append(out, "leave it off, as twelve are on already")
		case p.Rule != nil:
			out = append(out, "turn it on")
		default:
			out = append(out, "turn it on, so that the AI follows its rule again, which in full is "+wholeRule(a.Rule))
		}
	}
	if p.Unsure != nil {
		switch *p.Unsure {
		case attributes.Guess:
			out = append(out, "have an unsure AI use its best guess")
		case attributes.AskMe:
			out = append(out, "have an unsure AI ask in Review")
		case attributes.Leave:
			out = append(out, "have an unsure AI leave it empty")
		}
	}
	if p.OnRows != nil {
		other, taken := onRows(set, a.ID)
		switch {
		case *p.OnRows && !taken:
			out = append(out, "show it on each row of the Library")
		case *p.OnRows && undo:
			out = append(out, "leave the Library's rows to "+label(other))
		case *p.OnRows:
			out = append(out, "show it on each row of the Library, in place of "+label(other))
		default:
			words := "take it off the Library's rows"
			i := slices.IndexFunc(set, func(o attributes.Attribute) bool { return o.ID == p.RowsFrom && o.DeletedAt == 0 })
			if undo && !taken && i >= 0 {
				words += ", and show " + label(set[i]) + " there again"
			}
			out = append(out, words)
		}
	}
	if p.Everywhere == nil && p.Collections == nil {
		return out, nil
	}
	everywhere, collections := a.Everywhere, a.Collections
	if p.Everywhere != nil {
		everywhere = *p.Everywhere
	}
	if p.Collections != nil {
		collections = *p.Collections
	}
	switch {
	case !everywhere:
		places, err := t.places(ctx, collections)
		if err != nil {
			return nil, err
		}
		out = append(out, "use it only in "+places)
	case p.Everywhere != nil:
		out = append(out, "use it in every collection")
	default:
		out = append(out, "put back which collections it would keep to if it were limited")
	}
	return out, nil
}

// followed says what bringing back a deleted attribute has the AI do again.
func (t *tools) followed(ctx context.Context, set attributes.Set, a attributes.Attribute) (string, error) {
	if !a.Enabled || full(set) {
		return "; it comes back turned off, with its rule, in full: " + wholeRule(a.Rule), nil
	}
	where := "every collection"
	if !a.Everywhere {
		var err error
		if where, err = t.places(ctx, a.Collections); err != nil {
			return "", err
		}
	}
	return "; the AI follows its rule again on documents filed from now on in " + where + ", in full: " + wholeRule(a.Rule), nil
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
	patch := attrchange.Patch{On: in.On, Unsure: (*attributes.Unsure)(in.Unsure), OnRows: in.OnRows, Everywhere: in.Everywhere}
	if in.Name != nil {
		name := oneLine(*in.Name)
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
		if patch.Everywhere == nil && len(ids) > 0 {
			everywhere := false
			patch.Everywhere = &everywhere
		}
		ids = attrchange.Collections(t.p, a, ids)
		patch.Collections = &ids
	}
	if patch.Everywhere != nil || patch.Collections != nil {
		everywhere, collections := a.Everywhere, a.Collections
		if patch.Everywhere != nil {
			everywhere = *patch.Everywhere
		}
		if patch.Collections != nil {
			collections = *patch.Collections
		}
		switch {
		case everywhere:
			// A choice of collections changes nothing while it applies in all.
			patch.Collections = nil
		case len(collections) == 0:
			return nil, badInput("Choose at least one collection, or choose all of them.")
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
	if err := attrchange.Check(set, a, patch); err != nil {
		return nil, err
	}
	clauses, err := t.patchWords(ctx, set, a, patch, false)
	if err != nil {
		return nil, err
	}
	words := "Claude wants to change the attribute " + shown(a.Name) + ": " + strings.Join(clauses, "; ") + "."
	// Where the clauses leave the place unsaid, a change still reaches unseen ones.
	if patch.Everywhere == nil && patch.Collections == nil && !a.Everywhere && len(attrchange.Collections(t.p, a, nil)) > 0 {
		words += " It also applies in another collection."
	}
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

type fillAttributeIn struct {
	Attribute string `json:"attribute" jsonschema:"the attribute's key or name, from list_attributes"`
}

type filledOut struct {
	// Documents is how many of those being filled in the person can see.
	Documents int    `json:"documents"`
	Message   string `json:"message"`
}

// unseenToo stands for the documents of a fill that the person cannot see:
// Settings never says how many there are, or whether there are any.
const unseenToo = "any in collections you can’t see"

// costWords says what filling in takes, as the person is asked before they
// agree. all is whether they see every collection, and so what the cost covers.
func costWords(e api.Estimate, all bool) string {
	if e.Rate == "free" {
		return "This costs nothing."
	}
	slow := ""
	switch e.Within {
	case "day":
		slow = "up to two days"
	case "usually_day":
		slow = "usually within a day"
	}
	if !e.Known {
		words := "Cost not known: Archive has no price for the model you use. It would send about " + aboutTokens(e.Tokens) + " tokens on your own AI key"
		if slow != "" {
			words += ", and can take " + slow
		}
		if !all {
			words += ". That counts any in collections you can’t see"
		}
		return words + "."
	}
	amount := "About " + e.Cost
	if strings.HasPrefix(e.Cost, "less") {
		amount = "Less than $0.01"
	}
	if !all {
		amount += " in all, including any in collections you can’t see,"
	}
	words := amount + " on your own AI key. This is an estimate"
	if slow != "" {
		words += ", at the provider’s half price, which can take " + slow
	}
	return words + "."
}

// aboutTokens is n rounded up to two digits.
func aboutTokens(n int) string {
	step := 1
	for step*100 <= n {
		step *= 10
	}
	digits := strconv.Itoa((n + step - 1) / step * step)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// fillAttribute asks about, then starts, what Settings calls "Fill in older
// documents".
func (t *tools) fillAttribute(ctx context.Context, in fillAttributeIn) (any, error) {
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
	if !a.On() {
		return nil, badInput("“" + a.Name + "” is off. Turn it on in Settings first.")
	}
	subjects := []reprocess.Subject{{Key: a.Key, Way: "fill"}}
	est, err := t.Reprocess.Estimate(ctx, t.p, subjects)
	if err != nil {
		return nil, err
	}
	all := t.p.AllCollections && t.p.Has(authz.View)
	n := est.Documents
	none := filledOut{Message: "No document is waiting for " + shown(a.Name) + "."}
	if all && n == 0 {
		return none, nil
	}
	if est.NoKey {
		return nil, badInput("No AI key works, so older documents cannot be filled in. Set one up in Settings, AI.")
	}
	does := "The AI goes through "
	if est.Rate == "free" {
		does = "Archive looks, without AI, at "
	}
	var read string
	switch {
	case all && n == 1:
		read = does + "the 1 document without it that is already filed"
	case all:
		read = does + fmt.Sprintf("the %d documents without it that are already filed", n)
	case n > 0:
		read = does + "the " + counted(n) + " you can see without it, and " + unseenToo
	default:
		read = "You can see no document without it. " + does + unseenToo
	}
	words := "Claude wants to fill in the attribute " + shown(a.Name) + " on older documents. " + read +
		", in the background. " + costWords(est, all) + " Nothing else on them changes."
	if res, err := t.consentAlone(ctx, "fill_attribute", in, []any{a.Key, words}, words); res != nil || err != nil {
		return res, err
	}
	runs, err := t.Reprocess.Start(ctx, t.p, subjects, est.Agreed)
	var changed *reprocess.EstimateChanged
	switch {
	case errors.Is(err, reprocess.ErrAlreadyRunning):
		return nil, badInput(shown(a.Name) + " is being filled in already.")
	case errors.As(err, &changed):
		return nil, badInput("What this would cost changed just now. Ask again.")
	case err != nil:
		return nil, err
	}
	figure := ""
	switch {
	case strings.HasPrefix(est.Cost, "less"):
		figure = est.Cost
	case est.Cost != "":
		figure = "about " + est.Cost
	case est.Rate != "free":
		figure = "about " + aboutTokens(est.Tokens) + " tokens"
	}
	t.audit(ctx, seclog.SettingChanged, map[string]any{"setting": "reprocess", "action": "started", "name": a.Name, "figure": figure, "actor": "Claude"})
	n = runs[0].Documents
	on := counted(n)
	switch {
	case !all && n > 0:
		on += " you can see, and " + unseenToo
	case !all:
		on = unseenToo
	}
	return filledOut{n, "Filling in " + shown(a.Name) + " on " + on + ". It goes on by itself in the background, and can be stopped or undone in Archive."}, nil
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
	words := fmt.Sprintf("Claude wants to merge the attribute %s into %s: %s %s %s filled in.%s What it holds, in the Trash too, moves to %s, and %s is deleted. Its rule is not kept.",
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

// lost says what the documents lose with an attribute. Who may not see the Trash
// is told the same whatever it holds.
func lost(a attributes.Attribute, im attrchange.Impact, seesTrash bool) string {
	var out string
	switch {
	case im.Documents > 0 || im.InTrash > 0:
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
		if !seesTrash {
			out += ", and any in the Trash " + pick(im.Documents == 1, "does", "do") + " too"
		}
		out += "."
	case !seesTrash:
		out = " No document outside the Trash loses anything, and any in the Trash loses what it holds."
	default:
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
	words := "Claude wants to delete the attribute " + shown(impact.Name) + "." + lost(a, impact.Impact, attrchange.SeesTrash(t.p)) +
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
			loss = lost(a, impact, attrchange.SeesTrash(t.p))
		}
	case "edit":
		clauses, err := t.patchWords(ctx, set, a, c.Old, true)
		if err != nil {
			return nil, err
		}
		what = "the change to " + shown(a.Name) + ", which would " + strings.Join(clauses, "; ")
	case "delete", "merge":
		what = "the deleting of " + shown(c.Name) + ", which brings it back with what it held"
		if c.Action == "merge" {
			what = fmt.Sprintf("the merge of %s into %s, which brings %s back and takes off %s what the merge put there",
				shown(c.Name), shown(c.Into), shown(c.Name), shown(c.Into))
		}
		rule, err := t.followed(ctx, set, a)
		if err != nil {
			return nil, err
		}
		what += rule
		if _, taken := onRows(set, a.ID); c.Old.OnRows != nil && !taken {
			what += "; it shows on each row of the Library again"
		}
	}
	words := fmt.Sprintf("Claude wants to undo a change %s made: %s.%s", t.madeBy(c.UserID, c.ViaClaude, c.Who), what, loss)
	if res, err := t.consent(ctx, "undo", in, []any{c.Batch, words, impact}, words); res != nil || err != nil {
		return res, err
	}
	// Only a loss the person has read is confirmed, the Trash's unseen included.
	confirm := loss != "" && (impact.Documents+impact.InTrash > 0 || !attrchange.SeesTrash(t.p))
	_, err = t.Attributes.Undo(ctx, t.p, c.Batch, confirm)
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
