// Package classify asks the AI model for a document's title, date, sender,
// type, tags, person and collection, following the classification rules and
// never changing a field a person has set.
package classify

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/limits"
)

// MaxTextChars caps the document text sent to the model, shared among the pages sent.
const MaxTextChars = 24000

// Field is a bit in a document's set_by_person mask. Claude's edits count as
// person-set.
type Field uint

// Fields a person can set.
const (
	FieldTitle Field = 1 << iota
	FieldDate
	FieldSender
	FieldType
	FieldTags
	FieldPerson
	FieldNote
	FieldCollection
)

// Page is one page of a document's text.
type Page struct {
	Number int
	Text   string
}

// Limits that keep the prompt and the stored values bounded.
const (
	maxNamesPerKind = 200  // more existing names than this stop helping the model and grow the prompt
	maxCharsPerKind = 6000 // keeps a kind's list from overflowing the context window
	maxTags         = 8    // a document with dozens of tags is noise
	maxNameRunes    = 200  // the taxonomy rejects longer names
	maxTitleRunes   = 300
	maxNoteRunes    = 500
)

// Name is an existing taxonomy name and how many documents use it.
type Name struct {
	Name string
	Uses int
}

// Taxonomy holds the names that exist, so the model reuses them. Only the
// most used names of each kind are sent.
type Taxonomy struct {
	Senders, Types, Tags, People []Name
}

// Input is everything one classification needs.
type Input struct {
	Filename    string
	Pages       []Page
	Taxonomy    Taxonomy
	Rules       RuleSet
	SetByPerson Field
	Candidates  []collections.Candidate
}

// Doubt is a detail the model was not sure of, with what else it could be.
type Doubt struct {
	Field string `json:"field"` // "title", "date", "sender", "type" or "person"
	Why   string `json:"why"`
	// Printed is the chosen value as the document words it.
	Printed string        `json:"printed,omitempty"`
	Others  []Alternative `json:"others,omitempty"`
}

// Alternative is another value a doubted field could take.
type Alternative struct {
	Value   string `json:"value"`
	Printed string `json:"printed,omitempty"`
}

// maxAlternatives keeps the choices to what fits under a field.
const maxAlternatives = 3

// Result holds the values the caller may apply: Fields says which are set,
// and it never includes a bit in Input.SetByPerson.
type Result struct {
	Fields       Field
	Title        string
	Date         string // YYYY-MM-DD
	Sender       string
	Type         string
	Tags         []string
	Person       string
	Note         string
	MatchedRules []int64 // plain-language collection rule ids that apply
	NeedsLook    bool
	Reason       string
	BadDate      bool    // the model gave a date that was not taken
	Doubts       []Doubt // set with NeedsLook, in the order to ask about
	Usage        ai.Usage
}

const instructions = `You file scanned and digital documents in a household archive. Read the document text and answer with its details. Follow the rules below. Leave a value empty when the document does not show it; never invent one.`

var schema = json.RawMessage(`{
 "type":"object","additionalProperties":false,
 "required":["title","date","sender","type","tags","person","note","matched_collection_rules","confidence","reason","doubts"],
 "properties":{
  "title":{"type":"string"},
  "date":{"type":"string","description":"YYYY-MM-DD or empty"},
  "sender":{"type":"string"},
  "type":{"type":"string"},
  "tags":{"type":"array","items":{"type":"string"}},
  "person":{"type":"string"},
  "note":{"type":"string","description":"One short line worth remembering, or empty"},
  "matched_collection_rules":{"type":"array","items":{"type":"integer"},"description":"Ids of the collection rules this document matches"},
  "confidence":{"type":"string","enum":["high","medium","low"]},
  "reason":{"type":"string","description":"What is unclear when confidence is low, else empty"},
  "doubts":{"type":"array","description":"When confidence is low, each detail you are unsure of, the least sure first; else empty","items":{"type":"object","additionalProperties":false,
   "required":["field","why","printed","others"],
   "properties":{
    "field":{"type":"string","enum":["title","date","sender","type","person"]},
    "why":{"type":"string","description":"One short plain line"},
    "printed":{"type":"string","description":"The words of the document your value comes from, exactly as written, or empty"},
    "others":{"type":"array","description":"Other values it could be, if the document shows any","items":{"type":"object","additionalProperties":false,
     "required":["value","printed"],
     "properties":{"value":{"type":"string","description":"A date is YYYY-MM-DD"},"printed":{"type":"string","description":"Exactly as written in the document, or empty"}}}}
   }}}
 }}`)

// StaticPrompt is the instructions and rules: the same for every document, so
// the provider can cache it.
func StaticPrompt(rs RuleSet) (system, rules string) {
	var b strings.Builder
	b.WriteString("Rules:\n")
	n := 0
	for _, r := range rs.Builtin {
		n++
		fmt.Fprintf(&b, "\n%d. %s: %s\n", n, r.Title, r.Text)
	}
	if len(rs.User) > 0 {
		b.WriteString("\nThe household's own rules; they win over the ones above:\n")
		for _, r := range rs.User {
			n++
			fmt.Fprintf(&b, "\n%d. %s\n", n, r.Text)
		}
	}
	return instructions, b.String()
}

// pickPages returns the first head and last tail pages, once each.
func pickPages(pages []Page) []Page {
	h, t := limits.ClassifyHeadPages, limits.ClassifyTailPages
	if len(pages) <= h+t {
		return pages
	}
	return append(append([]Page{}, pages[:h]...), pages[len(pages)-t:]...)
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// list writes the most used names first, within the name and character caps.
func list(b *strings.Builder, label string, names []Name) {
	sorted := append([]Name{}, names...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Uses > sorted[j].Uses })
	var kept []string
	chars := 0
	for _, n := range sorted {
		name := clean(n.Name, maxNameRunes)
		if name == "" {
			continue
		}
		chars += utf8.RuneCountInString(name) + 2
		if len(kept) >= maxNamesPerKind || chars > maxCharsPerKind {
			break
		}
		kept = append(kept, name)
	}
	if len(kept) > 0 {
		fmt.Fprintf(b, "%s: %s\n", label, strings.Join(kept, "; "))
	}
}

// clean trims s and cuts it to n runes.
func clean(s string, n int) string {
	return strings.TrimSpace(truncate(strings.TrimSpace(s), n))
}

// DocumentPrompt is the per-document part.
func DocumentPrompt(in Input) string {
	var b strings.Builder
	b.WriteString("Existing names to reuse when they fit:\n")
	list(&b, "Senders", in.Taxonomy.Senders)
	list(&b, "Types", in.Taxonomy.Types)
	list(&b, "Tags", in.Taxonomy.Tags)
	list(&b, "People", in.Taxonomy.People)
	if in.SetByPerson&FieldCollection == 0 && len(in.Candidates) > 0 {
		b.WriteString("\nCollection rules; list the ids of those that match this document:\n")
		for _, c := range in.Candidates {
			fmt.Fprintf(&b, "- id %d: %s\n", c.RuleID, c.Text)
		}
	}
	fmt.Fprintf(&b, "\nFile name: %s\n", in.Filename)
	pages := pickPages(in.Pages)
	for _, p := range pages {
		fmt.Fprintf(&b, "\n--- page %d ---\n%s\n", p.Number, truncate(p.Text, MaxTextChars/len(pages)))
	}
	return b.String()
}

type answer struct {
	Title      string   `json:"title"`
	Date       string   `json:"date"`
	Sender     string   `json:"sender"`
	Type       string   `json:"type"`
	Tags       []string `json:"tags"`
	Person     string   `json:"person"`
	Note       string   `json:"note"`
	Matched    []int64  `json:"matched_collection_rules"`
	Confidence string   `json:"confidence"`
	Reason     string   `json:"reason"`
	Doubts     []Doubt  `json:"doubts"`
}

// PlausibleDate reports whether date is a real YYYY-MM-DD day from 1900 to a
// year after now: anything else is a typing or reading mistake.
func PlausibleDate(date string, now time.Time) bool {
	t, err := time.Parse("2006-01-02", date)
	return err == nil && t.Year() >= 1900 && !t.After(now.AddDate(1, 0, 0))
}

// Classify asks the model and returns only the fields a person has not set.
func Classify(ctx context.Context, c *ai.Client, model string, in Input) (Result, error) {
	if len(pickPages(in.Pages)) == 0 {
		return Result{}, fmt.Errorf("classify: no text")
	}
	system, rules := StaticPrompt(in.Rules)
	raw, usage, err := c.Classify(ctx, model, system, rules, DocumentPrompt(in), schema)
	if err != nil {
		return Result{Usage: usage}, err
	}
	var a answer
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{Usage: usage}, fmt.Errorf("classify: bad answer: %w", err)
	}
	return build(a, in, usage), nil
}

func build(a answer, in Input, usage ai.Usage) Result {
	r := Result{Usage: usage}
	allow := func(f Field, ok bool) bool { return ok && in.SetByPerson&f == 0 }
	set := func(f Field, ok bool) bool {
		if allow(f, ok) {
			r.Fields |= f
			return true
		}
		return false
	}
	if t := clean(a.Title, maxTitleRunes); set(FieldTitle, t != "") {
		r.Title = t
	}
	d := strings.TrimSpace(a.Date)
	plausible := PlausibleDate(d, time.Now())
	if set(FieldDate, plausible) {
		r.Date = d
	}
	r.BadDate = allow(FieldDate, d != "" && !plausible)
	if v := clean(a.Sender, maxNameRunes); set(FieldSender, v != "") {
		r.Sender = v
	}
	if v := clean(a.Type, maxNameRunes); set(FieldType, v != "") {
		r.Type = v
	}
	var tags []string
	seen := map[string]bool{}
	for _, t := range a.Tags {
		t = clean(t, maxNameRunes)
		if k := strings.ToLower(t); t != "" && !seen[k] && len(tags) < maxTags {
			seen[k] = true
			tags = append(tags, t)
		}
	}
	if set(FieldTags, len(tags) > 0) {
		r.Tags = tags
	}
	if v := clean(a.Person, maxNameRunes); set(FieldPerson, v != "") {
		r.Person = v
	}
	if v := clean(a.Note, maxNoteRunes); set(FieldNote, v != "") {
		r.Note = v
	}
	if in.SetByPerson&FieldCollection == 0 {
		offered := map[int64]bool{}
		for _, c := range in.Candidates {
			offered[c.RuleID] = true
		}
		for _, id := range a.Matched {
			if offered[id] {
				r.MatchedRules = append(r.MatchedRules, id)
			}
		}
	}
	r.Reason = strings.TrimSpace(a.Reason)
	r.NeedsLook = a.Confidence == "low"
	if r.NeedsLook {
		r.Doubts = cleanDoubts(a.Doubts, in.SetByPerson)
	}
	return r
}

// cleanDoubts keeps one doubt for each field no person has set, bounded like
// the values themselves.
func cleanDoubts(in []Doubt, byPerson Field) []Doubt {
	fields := map[string]Field{"title": FieldTitle, "date": FieldDate, "sender": FieldSender, "type": FieldType, "person": FieldPerson}
	var out []Doubt
	for _, d := range in {
		f, ok := fields[d.Field]
		if !ok || byPerson&f != 0 {
			continue
		}
		delete(fields, d.Field)
		clipped := Doubt{Field: d.Field, Why: clean(d.Why, maxNameRunes), Printed: clean(d.Printed, maxNameRunes)}
		for _, o := range d.Others {
			v := clean(o.Value, maxTitleRunes)
			if v == "" || (f == FieldDate && !PlausibleDate(v, time.Now())) || len(clipped.Others) == maxAlternatives {
				continue
			}
			clipped.Others = append(clipped.Others, Alternative{Value: v, Printed: clean(o.Printed, maxNameRunes)})
		}
		out = append(out, clipped)
	}
	return out
}
