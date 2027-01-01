package classify

import (
	"bytes"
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

// asked lists the attributes a form holds: those on, or the one asked for alone,
// but never one Archive fills in itself.
func asked(set attributes.Set, only string) attributes.Set {
	out := attributes.Set{} // Settle takes nil for a household with none given
	for _, a := range set {
		if a.On() && !a.ByArchive() && (only == "" || a.Key == only) {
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

// object is a JSON object that keeps the order of its members: providers fill
// properties in the order the form gives them.
type object []member

type member struct {
	name  string
	value any
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		name, err := json.Marshal(m.name)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(m.value)
		if err != nil {
			return nil, err
		}
		b.Write(name)
		b.WriteByte(':')
		b.Write(value)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (o object) names() []string {
	names := make([]string, len(o))
	for i, m := range o {
		names[i] = m.name
	}
	return names
}

// typed is the schema of one type, with what else it says.
func typed(kind string, more ...member) object {
	return append(object{{"type", kind}}, more...)
}

// closed is the schema of an object that holds all these properties and no other.
func closed(properties object, more ...member) object {
	return append(typed("object", member{"additionalProperties", false},
		member{"required", properties.names()}, member{"properties", properties}), more...)
}

func described(s string) member { return member{"description", s} }

// shape is the schema of one attribute's value, and what it says of it.
func shape(a attributes.Attribute) object {
	name := cleantext.Line(a.Name, maxNewNameRunes)
	hint := func(s string) member { return described(name + ": " + s) }
	str := typed("string")
	list := typed("array", member{"items", str})
	switch a.Kind {
	case attributes.Several:
		return append(list, hint("as many as the rules say, one name each; empty when none"))
	case attributes.ID:
		what := "the main one as printed, or empty, and any others that are printed"
		if a.Builtin == "account" {
			what += ". A direct debit mandate reference (UMR) is not an account"
		}
		return closed(object{{"id", str}, {"others", list}}, hint(what))
	case attributes.Amount:
		return closed(object{{"figure", str}, {"currency", str}},
			hint("the figure as printed, without its currency, or empty; the currency as its three-letter ISO 4217 code, from the sign or word printed and, "+
				"for a shared sign such as $ or kr, where the sender is, or empty if unclear"))
	case attributes.Date:
		return typed("string", hint("YYYY-MM-DD, or empty"))
	case attributes.Text:
		return typed("string", hint("one short line, or empty"))
	}
	return typed("string", hint("one name, or empty"))
}

// makeForm builds the form, and lists the properties an answer must have.
func makeForm(set attributes.Set, only string) (json.RawMessage, []string) {
	var properties object
	add := func(name string, schema object) { properties = append(properties, member{name, schema}) }
	str := typed("string")
	var fields []string
	if only == "" {
		add("title", str)
		add("date", typed("string", described("YYYY-MM-DD, or empty where the document prints no date of its own. Then doubt nothing about the date and never call confidence low for it. A doubt about the date lists only dates that could be the document's own")))
		fields = []string{"title", "date"}
	}
	for _, a := range asked(set, only) {
		add(property(a), shape(a))
		fields = append(fields, a.Key)
	}
	if only == "" {
		add("matched_collection_rules", typed("array", member{"items", typed("integer")},
			described("Ids of the collection rules this document matches")))
	}
	add("confidence", typed("string", member{"enum", []string{"high", "medium", "low"}}))
	if only == "" {
		add("reason", typed("string", described("When confidence is low, one short sentence saying what is unclear, else empty")))
	}
	alternative := object{
		{"value", typed("string", described("A date is YYYY-MM-DD; an amount is its figure then its ISO 4217 currency code"))},
		{"printed", typed("string", described("Exactly as written in the document, or empty"))},
	}
	if only == "" {
		alternative = append(alternative, member{"as_likely", typed("boolean", described("True where this is about as likely as the value you gave"))})
	}
	other := closed(alternative)
	doubt := object{{"field", typed("string", member{"enum", fields})}}
	// Whoever asks for one attribute alone leaves it empty at any doubt.
	if only == "" && slices.ContainsFunc(asked(set, only), func(a attributes.Attribute) bool { return a.Kind == attributes.Several }) {
		doubt = append(doubt, member{"names", typed("array", member{"items", str},
			described("Where the detail holds several names, those of them you are unsure of, written the same; else empty"))})
	}
	doubt = append(doubt, object{
		{"why", typed("string", described("One short plain line"))},
		{"printed", typed("string", described("The words of the document your value comes from, exactly as written, or empty"))},
		{"others", typed("array",
			described("Other values it could be, if the document shows any. Where the detail holds several names, each is one name it does not already hold"),
			member{"items", other})},
	}...)
	if only == "" {
		doubt = append(doubt, member{"wrong_id", typed("boolean", described("For an ID: its characters may be misread, or it may be somebody else's. Else false"))})
	}
	add("doubts", typed("array", described("Each detail you are unsure of, whatever the confidence, the least sure first; else empty. Not one that the document settles"), member{"items", closed(doubt)}))
	if only == "" {
		add("unreadable", typed("boolean", described("True where most of the text can't be read, is cut off or is in a language you can't read well, so that the details can't be taken from it. False where only some detail is unsure")))
	}
	form, _ := json.Marshal(closed(properties)) // strings and lists into memory: cannot fail
	return form, properties.names()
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
