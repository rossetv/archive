package redoai

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

type detail struct {
	Key string `json:"key"`
}

type turn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type stored struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Rule  string `json:"rule"`
	State string `json:"state"`
}

// question is the user message of any of the three requests.
type question struct {
	Rules      []string       `json:"rules"`
	Details    []detail       `json:"details"`
	Current    map[string]any `json:"current"`
	Request    string         `json:"request"`
	Asked      []turn         `json:"asked"`
	MayAsk     *bool          `json:"may_ask"`
	Attributes []stored       `json:"attributes"`
}

type property struct {
	Type       string         `json:"type"`
	Properties map[string]any `json:"properties"`
	Items      struct {
		Enum []string `json:"enum"`
	} `json:"items"`
}

type format struct {
	Schema struct {
		Properties map[string]property `json:"properties"`
	} `json:"schema"`
}

// request is what both providers are sent, as far as an answer needs it.
type request struct {
	Instructions string   `json:"instructions"`
	Input        []speech `json:"input"`
	System       []part   `json:"system"`
	Messages     []speech `json:"messages"`
	Text         struct {
		Format format `json:"format"`
	} `json:"text"`
	OutputConfig struct {
		Format format `json:"format"`
	} `json:"output_config"`
}

type part struct {
	Text string `json:"text"`
}

type speech struct {
	Content []part `json:"content"`
}

// Answer answers a request body of either provider when it is one of the three
// that reprocessing and suggestions send, told apart by the user message's shape.
func Answer(body []byte) (any, bool) {
	var r request
	_ = json.Unmarshal(body, &r)
	static := r.Instructions
	for _, p := range r.System {
		static += "\n" + p.Text
	}
	for _, s := range append(r.Input, r.Messages...) {
		for _, p := range s.Content {
			var q question
			if json.Unmarshal([]byte(p.Text), &q) != nil {
				continue
			}
			switch {
			case len(q.Details) > 0 && len(q.Rules) > 0:
				return scope(q), true
			case q.Current != nil:
				form := r.Text.Format.Schema.Properties
				if form == nil {
					form = r.OutputConfig.Format.Schema.Properties
				}
				return redo(q, form, static+"\n"+p.Text), true
			case q.Request != "" && q.MayAsk != nil:
				return suggest(q), true
			}
		}
	}
	return nil, false
}

var (
	britishRe = regexp.MustCompile(`(?i)british`)
	remindRe  = regexp.MustCompile(`(?i)remind|e-?mail me|notify`)
)

func scope(q question) any {
	touched, text := []string{}, false
	for _, rule := range q.Rules {
		keys := []string{"title", "tag"}
		switch {
		case britishRe.MatchString(rule):
			keys = []string{"title", "type", "tag", "note"}
		case remindRe.MatchString(rule):
			keys = nil
		default:
			text = true
		}
		for _, key := range keys {
			if slices.ContainsFunc(q.Details, func(d detail) bool { return d.Key == key }) && !slices.Contains(touched, key) {
				touched = append(touched, key)
			}
		}
	}
	return map[string]any{"details": touched, "needs_text": text}
}

var (
	american = strings.NewReplacer("center", "centre", "Center", "Centre", "jewelry", "jewellery", "Jewelry", "Jewellery",
		"color", "colour", "Color", "Colour", "tires", "tyres", "Tires", "Tyres")
	// Not "a short plain title", which the default rules say of every title.
	shortRe = regexp.MustCompile(`(?i)\bshort(er)? titles\b|\btitles? short(er)?\b`)
)

// keyOf is the attribute's key behind a property of the form.
var keyOf = map[string]string{"tags": "tag", "people": "person"}

func redo(q question, form map[string]property, asked string) any {
	out := map[string]any{"unsure": []string{}}
	enum := form["change"].Items.Enum
	changed := []string{}
	for name, p := range form {
		if name == "change" || name == "unsure" {
			continue
		}
		key := name
		if k, ok := keyOf[name]; ok {
			key = k
		}
		was, ok := q.Current[key]
		if !ok {
			was = q.Current[name]
		}
		value := shaped(p, was)
		now := british(value)
		if key == "title" && shortRe.MatchString(asked) {
			if s, _ := now.(string); len(strings.Fields(s)) > 4 {
				now = strings.Join(strings.Fields(s)[:4], " ")
			}
		}
		out[name] = now
		before, _ := json.Marshal(value)
		after, _ := json.Marshal(now)
		if string(before) != string(after) {
			if slices.Contains(enum, name) {
				key = name
			}
			changed = append(changed, key)
		}
	}
	slices.Sort(changed)
	out["change"] = changed
	return out
}

// shaped puts a current value into the form filing answers with.
func shaped(p property, was any) any {
	s, _ := was.(string)
	switch {
	case p.Type == "array":
		if l, ok := was.([]any); ok {
			return l
		}
		if s != "" {
			return []any{s}
		}
		return []any{}
	case p.Type == "object":
		if m, ok := was.(map[string]any); ok {
			return m
		}
		if p.Properties["figure"] != nil {
			return map[string]any{"figure": s, "currency": ""}
		}
		return map[string]any{"id": s, "others": []any{}}
	}
	return s
}

func british(v any) any {
	switch x := v.(type) {
	case string:
		return american.Replace(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = british(e)
		}
		return out
	}
	return v
}

type attribute struct {
	Do   string `json:"do"`
	Key  string `json:"key"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Rule string `json:"rule"`
}

type suggestion struct {
	Cannot      string    `json:"cannot"`
	Question    string    `json:"question"`
	Answers     []string  `json:"answers"`
	Attribute   attribute `json:"attribute"`
	Instruction string    `json:"instruction"`
}

const (
	carQuestion = "What would help you most with the car documents?"
	carWhich    = "Say which car each one is about"
	carTagged   = "Give them all the same tag"
	carTag      = "Tag every document about a car with Car, whether it is insurance, tax, a repair or a parking fine."
)

var (
	countryRe = regexp.MustCompile(`(?i)countr`)
	dueRe     = regexp.MustCompile(`(?i)\b(due|pay by|to be paid|deadline)\b`)
	invoiceRe = regexp.MustCompile(`(?i)\binvoices?\b`)
	scanRe    = regexp.MustCompile(`(?i)digital|scan`)
	carRe     = regexp.MustCompile(`(?i)sort out|\bstuff\b|\bcars?\b`)
	whichRe   = regexp.MustCompile(`(?i)which car`)
)

// suggest makes the suggestions the screens were drawn with.
func suggest(q question) suggestion {
	out := suggestion{Answers: []string{}, Attribute: attribute{Do: "none"}}
	find := func(key string) stored {
		if i := slices.IndexFunc(q.Attributes, func(a stored) bool { return a.Key == key }); i >= 0 {
			return q.Attributes[i]
		}
		return stored{Key: key}
	}
	known := func(do, key, rule string) attribute {
		a := find(key)
		return attribute{Do: do, Key: a.Key, Name: a.Name, Kind: a.Kind, Rule: rule}
	}
	switch text := strings.TrimSpace(q.Request); {
	case remindRe.MatchString(text):
		out.Cannot = "Archive can’t send reminders. It can record when something is due, so that you can look it up."
		if find("due").State != "on" {
			out.Attribute = known("turn_on", "due", "")
		}
	case countryRe.MatchString(text):
		out.Attribute = attribute{Do: "add", Name: "Country of issue", Kind: "one",
			Rule: "The country of the authority or company that issued the document, by its everyday English name, such as Ireland or Portugal. " +
				"Use the address of the issuer, not of the person it was sent to. Leave it empty when the document does not show it."}
	case dueRe.MatchString(text):
		out.Attribute = known("turn_on", "due", "")
	case invoiceRe.MatchString(text):
		out.Attribute = known("change", "type", strings.TrimSpace(find("type").Rule+" Call every bill an Invoice."))
	case scanRe.MatchString(text):
		out.Attribute = known("turn_on", "origin", "")
	case britishRe.MatchString(text):
		out.Instruction = "Write titles, types, tags and notes in British English. Keep names as the document prints them."
	case carRe.MatchString(text):
		switch {
		case len(q.Asked) == 0 && *q.MayAsk:
			out.Question, out.Answers = carQuestion, []string{carWhich, carTagged}
		case len(q.Asked) > 0 && whichRe.MatchString(q.Asked[len(q.Asked)-1].Answer):
			out.Attribute = attribute{Do: "add", Name: "Car", Kind: "one",
				Rule: "The car the document is about, by a short everyday name or its number plate. Leave it empty when it is about no car."}
			out.Instruction = carTag
		default:
			out.Instruction = carTag
		}
	default:
		out.Instruction = strings.TrimRight(text, ".!?") + "."
	}
	return out
}
