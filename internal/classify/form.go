package classify

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/cleantext"
)

// Names of all the lists together that the model is offered, shared equally once
// there are more lists than would fit at their own cap.
const (
	maxNamesInAll = 4 * maxNamesPerKind
	maxCharsInAll = 4 * maxCharsPerKind
)

// property is the name the form gives an attribute. The household's own name for
// it is never used: it may change, and may be anything.
func property(a attributes.Attribute) string {
	switch a.Builtin {
	case "person":
		return "people"
	case "tag":
		return "tags"
	}
	return a.Key
}

// asked lists the attributes a form holds: those on, or the one asked for alone.
func asked(set attributes.Set, only string) attributes.Set {
	out := attributes.Set{} // Settle takes nil for a household with none given
	for _, a := range set {
		if a.On() && (only == "" || a.Key == only) {
			out = append(out, a)
		}
	}
	return out
}

// five are the attributes every document had before the household could choose.
func five() attributes.Set {
	return slices.DeleteFunc(attributes.Ready(), func(a attributes.Attribute) bool { return !isFive(a) })
}

func isFive(a attributes.Attribute) bool {
	switch a.Builtin {
	case "sender", "type", "person", "tag", "note":
		return true
	}
	return false
}

// Form is the form of the answer asked of the model for a household's
// attributes. With none given it is Schema.
func Form(set attributes.Set) json.RawMessage {
	if set == nil {
		return Schema
	}
	form, _ := makeForm(set, "")
	return form
}

// Base returns the attributes with all but today's five turned off, for a
// provider that refuses the form holding the others.
func Base(set attributes.Set) attributes.Set {
	out := slices.Clone(set)
	for i := range out {
		if !isFive(out[i]) {
			out[i].Enabled = false
		}
	}
	return out
}

// FormHash tells one form from another.
func FormHash(set attributes.Set) string {
	return fmt.Sprintf("%x", sha256.Sum256(Form(set)))
}

// Try sends the form of the attributes with a line of made-up text, to see
// whether the provider takes it.
func Try(ctx context.Context, c *ai.Client, model string, set attributes.Set) error {
	in := Input{Attributes: set, Pages: []Page{{1, "Water bill\nAmount due: 10.00"}}, Now: time.Now()}
	system, rules := prompt(in)
	_, _, err := c.Classify(ctx, model, system, rules, DocumentPrompt(in), Form(set))
	return err
}

func quoted(v any) string {
	b, _ := json.Marshal(v) // strings into memory: cannot fail
	return string(b)
}

// shape is the schema of one attribute's value, and what it says of it.
func shape(a attributes.Attribute) string {
	name := cleantext.Line(a.Name, maxNewNameRunes)
	text := func(hint string) string { return `{"type":"string","description":` + quoted(name+": "+hint) + `}` }
	object := func(hint, required, properties string) string {
		return `{"type":"object","additionalProperties":false,"required":` + required + `,"properties":` + properties +
			`,"description":` + quoted(name+": "+hint) + `}`
	}
	switch a.Kind {
	case attributes.Several:
		return `{"type":"array","items":{"type":"string"},"description":` +
			quoted(name+": as many as the rules say, one name each; empty when none") + `}`
	case attributes.ID:
		return object("the main one as printed, or empty, and any others that are printed", `["id","others"]`,
			`{"id":{"type":"string"},"others":{"type":"array","items":{"type":"string"}}}`)
	case attributes.Amount:
		return object("the figure as printed, without its currency, or empty; the currency as its three-letter ISO 4217 code, from the sign or word printed and, "+
			"for a shared sign such as $ or kr, where the sender is, or empty if unclear", `["figure","currency"]`,
			`{"figure":{"type":"string"},"currency":{"type":"string"}}`)
	case attributes.Date:
		return text("YYYY-MM-DD, or empty")
	case attributes.Text:
		return text("one short line, or empty")
	}
	return text("one name, or empty")
}

// makeForm builds the form, and lists the properties an answer must have.
func makeForm(set attributes.Set, only string) (json.RawMessage, []string) {
	var names, properties []string
	add := func(name, schema string) {
		names = append(names, name)
		properties = append(properties, quoted(name)+":"+schema)
	}
	var fields []string
	if only == "" {
		add("title", `{"type":"string"}`)
		add("date", `{"type":"string","description":"YYYY-MM-DD or empty"}`)
		fields = []string{"title", "date"}
	}
	for _, a := range asked(set, only) {
		add(property(a), shape(a))
		fields = append(fields, a.Key)
	}
	if only == "" {
		add("matched_collection_rules", `{"type":"array","items":{"type":"integer"},"description":"Ids of the collection rules this document matches"}`)
	}
	add("confidence", `{"type":"string","enum":["high","medium","low"]}`)
	if only == "" {
		add("reason", `{"type":"string","description":"When confidence is low, one short sentence saying what is unclear, else empty"}`)
	}
	add("doubts", `{"type":"array","description":"Each detail you are unsure of, the least sure first; else empty","items":{"type":"object","additionalProperties":false,`+
		`"required":["field","why","printed","others"],"properties":{`+
		`"field":{"type":"string","enum":`+quoted(fields)+`},`+
		`"why":{"type":"string","description":"One short plain line"},`+
		`"printed":{"type":"string","description":"The words of the document your value comes from, exactly as written, or empty"},`+
		`"others":{"type":"array","description":"Other values it could be, if the document shows any. Where the detail holds several names, each is one name it does not already hold","items":{"type":"object","additionalProperties":false,`+
		`"required":["value","printed"],"properties":{"value":{"type":"string","description":"A date is YYYY-MM-DD; an amount is its figure then its ISO 4217 currency code"},`+
		`"printed":{"type":"string","description":"Exactly as written in the document, or empty"}}}}}}}`)
	return json.RawMessage(`{"type":"object","additionalProperties":false,"required":` + quoted(names) +
		`,"properties":{` + strings.Join(properties, ",") + `}}`), names
}

var kindWords = map[attributes.Kind]string{
	attributes.One:     "one name",
	attributes.Several: "several names",
	attributes.ID:      "an ID that comes back",
	attributes.Text:    "text",
	attributes.Date:    "a date",
	attributes.Amount:  "an amount of money",
}

// prompt is the static part for in: the same for every document of a household
// until it changes its rules or attributes.
func prompt(in Input) (system, rules string) {
	if in.Attributes == nil {
		return StaticPrompt(in.Rules)
	}
	var b strings.Builder
	if len(in.Rules) > 0 {
		b.WriteString(numbered(in.Rules))
		b.WriteString("\n")
	}
	b.WriteString("Attributes: more values to give. Each is listed by its property in the answer, with its name, what it holds and its own rule. A rule in the numbered list wins over an attribute's own rule.\n")
	ids := false
	for _, a := range asked(in.Attributes, in.Only) {
		ids = ids || a.Kind == attributes.ID
		fmt.Fprintf(&b, "\n%s (%s; %s): %s\n", property(a), cleantext.Line(a.Name, maxNewNameRunes), kindWords[a.Kind], strings.TrimSpace(a.Rule))
	}
	if ids {
		b.WriteString("\nWhere the user message has known_ids, they are IDs the household already has that this document prints.\n")
	}
	return instructions + followRules + neverInvent + asData, b.String()
}
