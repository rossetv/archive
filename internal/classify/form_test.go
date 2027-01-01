package classify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
)

// household is the ready-made attributes, all on, and one the household added.
func household() attributes.Set {
	set := attributes.Ready()
	for i := range set {
		set[i].Enabled, set[i].Unsure = true, attributes.Leave
		if slices.Contains([]string{"sender", "type", "person", "account"}, set[i].Key) {
			set[i].Unsure = attributes.AskMe
		}
	}
	return append(set, attributes.Attribute{Key: "a14", Name: `The "club"`, Kind: attributes.Several, Rule: "Which clubs.", Enabled: true, Everywhere: true, Unsure: attributes.Leave})
}

func only(set attributes.Set, on ...string) attributes.Set {
	out := slices.Clone(set)
	for i := range out {
		out[i].Enabled = slices.Contains(on, out[i].Key)
	}
	return out
}

func change(set attributes.Set, key string, f func(*attributes.Attribute)) attributes.Set {
	out := slices.Clone(set)
	f(&out[slices.IndexFunc(out, func(a attributes.Attribute) bool { return a.Key == key })])
	return out
}

type formSchema struct {
	Type       string                `json:"type"`
	Required   []string              `json:"required"`
	Properties map[string]formSchema `json:"properties"`
	Items      *formSchema           `json:"items"`
	// Description is the hint the model reads.
	Description string   `json:"description"`
	Additional  *bool    `json:"additionalProperties"`
	Enum        []string `json:"enum"`
}

// strict checks what both providers ask of a form: every property required, no
// other allowed and no union.
func strict(t *testing.T, at string, s formSchema) {
	t.Helper()
	switch s.Type {
	case "object":
		var names []string
		for name, p := range s.Properties {
			names = append(names, name)
			strict(t, at+"."+name, p)
		}
		slices.Sort(names)
		required := slices.Sorted(slices.Values(s.Required))
		if !slices.Equal(names, required) || s.Additional == nil || *s.Additional {
			t.Errorf("%s: properties %v, required %v", at, names, required)
		}
	case "array":
		strict(t, at+"[]", *s.Items)
	case "string", "integer", "boolean":
	default:
		t.Errorf("%s: type %q", at, s.Type)
	}
}

func TestTheFormRequiresEveryPropertyAndNamesNoneByTheHouseholdsWords(t *testing.T) {
	set := change(household(), "sender", func(a *attributes.Attribute) { a.Name = "Zebra crossing" })
	var form formSchema
	if err := json.Unmarshal(Form(set), &form); err != nil {
		t.Fatal(err)
	}
	strict(t, "form", form)
	for _, name := range []string{"sender", "type", "people", "tags", "note", "account", "amount", "a14"} {
		if _, ok := form.Properties[name]; !ok {
			t.Errorf("no property %q", name)
		}
	}
	if len(form.Properties) != 2+12+5 {
		t.Errorf("%d properties: %v", len(form.Properties), form.Required)
	}
	if got := form.Properties["doubts"].Items.Properties["field"].Enum; !slices.Contains(got, "person") || !slices.Contains(got, "a14") || got[0] != "title" {
		t.Errorf("doubt fields %v", got)
	}
}

// Providers fill properties in the order they come.
func TestTheFormsPropertiesComeInTheOrderItRequiresThem(t *testing.T) {
	var form struct {
		Required   []string        `json:"required"`
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(Form(household()), &form); err != nil {
		t.Fatal(err)
	}
	last := 0
	for _, name := range form.Required {
		at := strings.Index(string(form.Properties), `"`+name+`":{`)
		if at < last {
			t.Fatalf("%s is out of order: %s", name, form.Properties)
		}
		last = at
	}
}

func TestBaseKeepsOnlyTheFiveThatAreOn(t *testing.T) {
	set := change(household(), "tag", func(a *attributes.Attribute) { a.Enabled = false })
	var form formSchema
	if err := json.Unmarshal(Form(Base(set)), &form); err != nil {
		t.Fatal(err)
	}
	want := []string{"title", "date", "sender", "type", "people", "note", "matched_collection_rules", "confidence", "reason", "doubts", "unreadable"}
	if !slices.Equal(form.Required, want) {
		t.Errorf("required %v", form.Required)
	}
	if !set.On("account") || FormHash(set) == FormHash(Base(set)) || FormHash(set) != FormHash(slices.Clone(set)) {
		t.Error("Base changed the set it was given, or the hashes do not tell the forms apart")
	}
	// With nothing left on, the form must not fall back to today's five.
	if strings.Contains(string(Form(Base(only(set, "account")))), `"sender"`) {
		t.Error("a sender that is off was asked for")
	}
}

// request is what Classify sent an Anthropic-shaped provider.
type request struct {
	system, rules, user, form string
}

func send(t *testing.T, in Input, answer string) (request, Result, error) {
	t.Helper()
	var got request
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System   []struct{ Text string }
			Messages []struct{ Content []struct{ Text string } }
			Output   struct {
				Format struct{ Schema json.RawMessage }
			} `json:"output_config"`
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &body); err != nil {
			t.Error(err)
		}
		got = request{body.System[0].Text, body.System[1].Text, body.Messages[0].Content[0].Text, string(body.Output.Format.Schema)}
		text, _ := json.Marshal(answer)
		_, _ = io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":`+string(text)+`}]}`)
	}))
	t.Cleanup(s.Close)
	res, err := Classify(context.Background(), ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL(s.URL)), "m", in)
	return got, res, err
}

// empty is an answer in the form's shape with nothing in it, changed by set.
func empty(t *testing.T, form json.RawMessage, set map[string]any) string {
	t.Helper()
	var s formSchema
	if err := json.Unmarshal(form, &s); err != nil {
		t.Fatal(err)
	}
	var zero func(formSchema) any
	zero = func(s formSchema) any {
		switch s.Type {
		case "array":
			return []any{}
		case "object":
			out := map[string]any{}
			for name, p := range s.Properties {
				out[name] = zero(p)
			}
			return out
		case "boolean":
			return false
		}
		return ""
	}
	answer := zero(s).(map[string]any)
	answer["confidence"] = "high"
	for k, v := range set {
		answer[k] = v
	}
	b, _ := json.Marshal(answer)
	return string(b)
}

// filed judges an answer to the household's form on a document with this text.
func filed(t *testing.T, in Input, text string, answer map[string]any) Result {
	t.Helper()
	in.Pages = []Page{{1, text}}
	if in.Attributes == nil {
		in.Attributes = household()
	}
	form, _ := makeForm(in.Attributes, in.Only)
	_, res, err := send(t, in, empty(t, form, answer))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestTheFormAndRulesAreTheSameForEveryDocumentAndCarryEachAttributesOwnRule(t *testing.T) {
	set := change(household(), "sender", func(a *attributes.Attribute) { a.Rule = "Who it is from, such as Acme Energy." })
	in := Input{Attributes: set, Rules: []string{"A rule of the household."}, Pages: []Page{{1, "one"}}}
	first, _, err := send(t, in, empty(t, Form(set), nil))
	if err != nil {
		t.Fatal(err)
	}
	in.Pages, in.Filename = []Page{{1, "another"}}, "b.pdf"
	second, _, err := send(t, in, empty(t, Form(set), nil))
	if err != nil {
		t.Fatal(err)
	}
	if first.form != second.form || first.rules != second.rules || first.system != second.system || first.form != string(Form(set)) {
		t.Error("what the provider could cache differs between two documents")
	}
	sender, _ := attributes.Ready().ByKey("sender")
	if strings.Contains(first.rules, sender.Rule) || !strings.Contains(first.rules, "Who it is from, such as Acme Energy.") {
		t.Errorf("the default came back in place of the attribute's rule: %s", first.rules)
	}
	if strings.Index(first.rules, "A rule of the household.") > strings.Index(first.rules, "Who it is from") {
		t.Error("the attributes' rules come before the classification rules")
	}
	if !strings.Contains(first.rules, "A rule in the numbered list wins over an attribute's own rule") {
		t.Errorf("nothing says which wins: %s", first.rules)
	}
}

func TestOnlyTheKnownIDsPassedInAreSentAndNoNamesForIDs(t *testing.T) {
	set := household()
	in := Input{Attributes: set, Pages: []Page{{1, "Policy 1234 5678"}},
		Names:    map[string][]Name{"account": {{"AE-20417", 3}}, "about": {{"Flat", 1}}, "a14": {{"Chess", 1}}},
		KnownIDs: map[string][]string{"account": {"1234 5678"}, "sender": {"9999 9999"}},
	}
	got, _, err := send(t, in, empty(t, Form(set), nil))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Names map[string][]string `json:"existing_names"`
		Known map[string][]string `json:"known_ids"`
	}
	if err := json.Unmarshal([]byte(got.user), &doc); err != nil {
		t.Fatal(err)
	}
	if want := map[string][]string{"account": {"1234 5678"}}; !reflect.DeepEqual(doc.Known, want) {
		t.Errorf("known_ids %v", doc.Known)
	}
	if want := map[string][]string{"about": {"Flat"}, "a14": {"Chess"}}; !reflect.DeepEqual(doc.Names, want) {
		t.Errorf("existing_names %v", doc.Names)
	}
	if whole := got.system + got.rules + got.user + got.form; strings.Contains(whole, "AE-20417") || strings.Contains(whole, "9999") {
		t.Error("an ID the document was not said to print was sent")
	}
}

func TestSixListsShareTheNamesOffered(t *testing.T) {
	set := only(household(), "sender", "type", "person", "tag", "about", "a14")
	in := Input{Attributes: set, Names: map[string][]Name{}}
	for _, a := range asked(set, "") {
		for range 300 {
			in.Names[a.Key] = append(in.Names[a.Key], Name{Name: "x"})
		}
	}
	doc := decode(t, DocumentPrompt(in))
	if len(doc.Names) != 6 || len(doc.Names["a14"]) != 800/6 {
		t.Errorf("%d lists, %d names in one", len(doc.Names), len(doc.Names["a14"]))
	}
}

func TestEveryAttributeIsReadInItsKind(t *testing.T) {
	r := filed(t, Input{Names: map[string][]Name{"about": {{"Flat", 1}}}},
		"Acme Energy, account 1234-5678 and AE-20417. Total £132.08 due 2031-04-05. Invoice INV-77.",
		map[string]any{
			"sender": "Acme Energy", "people": []string{"Alex"}, "note": "Keep",
			"account": map[string]any{"id": "12345678", "others": []string{"ae 20417", "0000 0000", "1234 5678"}},
			"amount":  map[string]any{"figure": "132.08", "currency": "£"},
			"due":     "2031-04-05", "expires": "2200-01-01", "about": "flat", "number": "INV-77", "a14": []string{"Chess", "chess"},
		})
	if r.Sender != "Acme Energy" || r.Note != "Keep" || !slices.Equal(r.People, []string{"Alex"}) || r.Fields != FieldSender|FieldPerson|FieldNote {
		t.Errorf("the five: %+v", r)
	}
	want := map[string]Value{
		"account": {IDs: []string{"1234-5678", "AE-20417"}},
		"amount":  {Amount: 132080, Currency: "GBP"},
		"due":     {Text: "2031-04-05"},
		"about":   {Names: []string{"Flat"}},
		"number":  {Text: "INV-77"},
		"a14":     {Names: []string{"Chess"}},
	}
	if !reflect.DeepEqual(r.Values, want) {
		t.Errorf("values %+v", r.Values)
	}
}

// A sign such as Fr. or kr cannot be read back, so the model is asked for the code.
func TestAnAmountIsAskedForWithItsCurrencyCode(t *testing.T) {
	var form formSchema
	if err := json.Unmarshal(Form(household()), &form); err != nil {
		t.Fatal(err)
	}
	others := form.Properties["doubts"].Items.Properties["others"].Items
	for at, hint := range map[string]string{
		"amount": form.Properties["amount"].Description, "a doubt's value": others.Properties["value"].Description,
	} {
		if !strings.Contains(hint, "ISO 4217") {
			t.Errorf("%s: %q", at, hint)
		}
	}
	for text, code := range map[string]string{"Att betala 450,00 kr": "SEK", "Total Fr. 450.00": "CHF", "Total \u20b9 450.00": "INR"} {
		r := filed(t, Input{}, text, map[string]any{"amount": map[string]any{"figure": "450.00", "currency": code}})
		if got := r.Values["amount"]; got.Amount != 450000 || got.Currency != code {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestAnAmountOrNumberTheTextDoesNotPrintIsDroppedWithoutAQuestion(t *testing.T) {
	for text, kept := range map[string]bool{
		"Summe 1.234,56 EUR": true,
		"Total 1 234.56":     true,
		"CHF 1'234.56":       true,
		"2 items 1 234,56":   true,
		"Total 1,234.57":     false,
		"Ref 11234.560":      false,
		"no figures":         false,
	} {
		r := filed(t, Input{}, text, map[string]any{
			"amount": map[string]any{"figure": "1234.56", "currency": ""}, "number": "INV-9",
			"doubts": []any{
				map[string]any{"field": "number", "why": "w", "printed": "", "others": []any{}},
				map[string]any{"field": "amount", "why": "w", "printed": "", "others": []any{}},
			},
		})
		if _, ok := r.Values["amount"]; ok != kept {
			t.Errorf("%q: kept %v", text, ok)
		}
		if _, ok := r.Values["number"]; ok {
			t.Errorf("%q: an unprinted number was kept", text)
		}
		asks := 0
		if kept {
			asks = 1
		}
		if len(r.Doubts) != asks {
			t.Errorf("%q: doubts %+v", text, r.Doubts)
		}
	}
}

func TestADoubtHoldsTheAnswerAndOnlyPrintedAlternatives(t *testing.T) {
	r := filed(t, Input{}, "Account 1234 5678 or AE-20417. £20.00 or £25.00", map[string]any{
		"account": map[string]any{"id": "1234 5678", "others": []string{}},
		"amount":  map[string]any{"figure": "20.00", "currency": "£"},
		"doubts": []any{
			map[string]any{"field": "ACCOUNT", "why": "two", "printed": "", "others": []any{
				map[string]any{"value": "AE20417", "printed": ""}, map[string]any{"value": "7777 7777", "printed": ""},
			}},
			map[string]any{"field": "Amount", "why": "two", "printed": "", "others": []any{
				map[string]any{"value": "25.00", "printed": ""}, map[string]any{"value": "99.00", "printed": ""},
			}},
		},
	})
	want := []Doubt{
		{Field: "account", Why: "two", Value: "1234 5678", Others: []Alternative{{Value: "AE-20417"}}},
		{Field: "amount", Why: "two", Value: "£20.00", Others: []Alternative{{Value: "£25.00"}}},
	}
	if !reflect.DeepEqual(r.Doubts, want) {
		t.Errorf("doubts %+v", r.Doubts)
	}
}

func everywhere(string) bool { return true }
func nobody(string) bool     { return false }

func TestSettleAsksOnlyWhereTheAttributeAsksAndApplies(t *testing.T) {
	doubt := func(fields ...string) []any {
		out := []any{}
		for _, f := range fields {
			out = append(out, map[string]any{"field": f, "why": "w", "printed": "", "others": []any{}})
		}
		return out
	}
	set := change(household(), "person", func(a *attributes.Attribute) { a.Unsure = attributes.Leave })
	set = change(set, "a14", func(a *attributes.Attribute) { a.Unsure = attributes.AskMe })
	all := everywhere
	for name, c := range map[string]struct {
		confidence string
		doubts     []any
		applies    func(string) bool
		asks       bool
	}{
		"sure of everything":              {"high", doubt(), all, false},
		"low naming no doubt":             {"low", doubt(), all, true},
		"high on one of the five":         {"high", doubt("type"), all, true},
		"medium on the title and date":    {"medium", doubt("title", "date"), all, false},
		"high on an ID":                   {"high", doubt("account"), all, true},
		"medium on one of the home's":     {"medium", doubt("a14"), all, true},
		"low on one of the five":          {"low", doubt("sender"), all, true},
		"low on the title":                {"low", doubt("title"), all, false},
		"high on one that does not apply": {"high", doubt("sender"), func(k string) bool { return k != "sender" }, false},
		"high on ones that never ask":     {"high", doubt("tag", "note", "person"), all, false},
		"the date":                        {"low", doubt("date"), func(string) bool { return false }, false},
	} {
		r := filed(t, Input{Attributes: set}, "Account 1234 5678", map[string]any{"confidence": c.confidence, "doubts": c.doubts, "sender": "Acme Energy",
			"account": map[string]any{"id": "1234 5678", "others": []string{}}})
		if got := r.Settle(c.applies, nobody); got != c.asks || got != r.NeedsLook || !got && len(r.Doubts) != 0 {
			t.Errorf("%s: asks %v, doubts %+v", name, got, r.Doubts)
		}
	}
}

func TestALowReadingWaitsUntilAPersonHasSettledAllItDoubts(t *testing.T) {
	set := change(household(), "person", func(a *attributes.Attribute) { a.Unsure = attributes.Leave })
	settled := func(keys ...string) func(string) bool { return func(k string) bool { return slices.Contains(keys, k) } }
	for name, c := range map[string]struct {
		fields   []string
		byPerson func(string) bool
		waits    bool
	}{
		"only what is left empty":            {[]string{"tag", "person"}, nobody, true},
		"only what does not apply":           {[]string{"sender"}, nobody, true},
		"an account the text does not print": {[]string{"account"}, nobody, true},
		"one of two settled by a person":     {[]string{"title", "tag"}, settled("title"), true},
		"all settled by a person":            {[]string{"title", "date", "tag"}, settled("title", "date", "tag"), false},
	} {
		doubts := []any{}
		for _, f := range c.fields {
			doubts = append(doubts, map[string]any{"field": f, "why": "w", "printed": "", "others": []any{}})
		}
		r := filed(t, Input{Attributes: set}, "x", map[string]any{"confidence": "low", "unreadable": true, "reason": "Most of it is unreadable", "tags": []string{"Travel"}, "doubts": doubts})
		got := r.Settle(func(k string) bool { return k != "sender" }, c.byPerson)
		if got != c.waits || got != r.NeedsLook || len(r.Doubts) != 0 || r.Reason != "Most of it is unreadable" {
			t.Errorf("%s: waits %v, %+v", name, got, r)
		}
	}
}

func TestADoubtIsAskedAloneHoweverSureTheAIIsOfTheRest(t *testing.T) {
	for _, confidence := range []string{"high", "medium"} {
		r := filed(t, Input{}, "x", map[string]any{
			"confidence": confidence, "reason": "Nothing much", "sender": "Acme Energy", "type": "Bill",
			"doubts": []any{
				map[string]any{"field": "date", "why": "It is faint", "printed": "", "others": []any{}},
				map[string]any{"field": "sender", "why": "Two names are printed", "printed": "", "others": []any{}},
			},
		})
		if !r.Settle(everywhere, nobody) || r.Sender != "Acme Energy" || r.Type != "Bill" || r.Fields != FieldSender|FieldType ||
			len(r.Doubts) != 1 || r.Doubts[0].Field != "sender" || r.Reason != "" {
			t.Errorf("%s: %+v", confidence, r)
		}
	}
}

func TestADoubtSetToLeaveItEmptyDoesSoHoweverSureTheAIIsOfTheRest(t *testing.T) {
	set := household()
	for _, key := range []string{"sender", "type", "person", "tag", "note"} {
		set = change(set, key, func(a *attributes.Attribute) { a.Unsure = attributes.Leave })
	}
	for _, confidence := range []string{"high", "medium"} {
		doubt := func(field string, names ...string) any {
			return map[string]any{"field": field, "names": append([]string{}, names...), "why": "w", "printed": "", "others": []any{}}
		}
		settled := func(doubts ...any) Result {
			r := filed(t, Input{Attributes: set}, "x", map[string]any{
				"confidence": confidence, "sender": "Acme Energy", "type": "Bill", "note": "n",
				"people": []string{"Alex", "Sam"}, "tags": []string{"Utilities"}, "doubts": doubts,
			})
			if r.Settle(everywhere, nobody) || len(r.Doubts) != 0 {
				t.Errorf("%s: asks %+v", confidence, r.Doubts)
			}
			return r
		}
		if r := settled(doubt("sender"), doubt("type"), doubt("note"), doubt("person", "Sam"), doubt("tag")); r.Sender != "" || r.Type != "" || r.Note != "" ||
			!slices.Equal(r.People, []string{"Alex"}) || !slices.Equal(r.Tags, []string{"Utilities"}) || r.Fields != FieldPerson|FieldTags {
			t.Errorf("%s: %+v", confidence, r)
		}
		if r := settled(doubt("tag", "Travel")); !slices.Equal(r.Tags, []string{"Utilities"}) {
			t.Errorf("%s: a name it does not hold emptied the tags: %+v", confidence, r)
		}
		if r := settled(doubt("tag", "Utilities")); r.Tags != nil || r.Fields&FieldTags != 0 {
			t.Errorf("%s: the only tag, doubted by name, was kept: %+v", confidence, r)
		}
	}
}

func TestSettleEmptiesWhatIsNotToBeAskedOrDoesNotApply(t *testing.T) {
	r := filed(t, Input{}, "x", map[string]any{
		"confidence": "low",
		"sender":     "Acme Energy", "tags": []string{"Utilities"}, "note": "n", "due": "2031-04-05", "about": "Flat", "a14": []string{"Chess"},
		"doubts": []any{
			map[string]any{"field": "tag", "why": "w", "printed": "", "others": []any{}},
			map[string]any{"field": "due", "why": "w", "printed": "", "others": []any{}},
		},
	})
	r.Settle(func(k string) bool { return k != "note" && k != "a14" }, nobody)
	if r.Fields != FieldSender || r.Tags != nil || r.Note != "" || r.Sender != "Acme Energy" {
		t.Errorf("the five: %+v", r)
	}
	if want := map[string]Value{"about": {Names: []string{"Flat"}}}; !reflect.DeepEqual(r.Values, want) {
		t.Errorf("values %+v", r.Values)
	}
}

func TestADoubtOfSeveralNamesNotAskedAboutTakesAwayOnlyTheNamesItGives(t *testing.T) {
	set := household()
	for _, key := range []string{"person", "tag", "a14"} {
		set = change(set, key, func(a *attributes.Attribute) { a.Unsure = attributes.Leave })
	}
	names := []string{"Sam's", "Robin", "Alex"}
	for name, c := range map[string]struct {
		others, want []string
	}{
		"one of them": {[]string{"robin"}, []string{"Sam's", "Alex"}},
		"none":        {[]string{"Globex Water"}, names},
		"all":         {[]string{"Sam\u2019s", "Robin", "Alex"}, nil},
	} {
		others := []any{}
		for _, o := range c.others {
			others = append(others, map[string]any{"value": o, "printed": ""})
		}
		var doubts []any
		for _, f := range []string{"person", "tag", "a14"} {
			doubts = append(doubts, map[string]any{"field": f, "why": "w", "printed": "", "others": others})
		}
		r := filed(t, Input{Attributes: set}, "x", map[string]any{"confidence": "low", "unreadable": true, "people": names, "tags": names, "a14": names, "doubts": doubts})
		asks := r.Settle(everywhere, nobody)
		for key, got := range map[string][]string{"person": r.People, "tag": r.Tags, "a14": r.Values["a14"].Names} {
			if !slices.Equal(got, c.want) {
				t.Errorf("%s, %s: %v", name, key, got)
			}
		}
		_, held := r.Values["a14"]
		var fields Field
		if c.want != nil {
			fields = FieldPerson | FieldTags
		}
		if !asks || len(r.Doubts) != 0 || r.Fields != fields || held != (c.want != nil) {
			t.Errorf("%s: asks %v, fields %v, %+v", name, asks, r.Fields, r)
		}
	}
}

func TestADoubtThatNamesSomeOfSeveralNamesIsAboutThoseAlone(t *testing.T) {
	keys := []string{"person", "tag", "a14"}
	held := []string{"Sam's", "Robin", "Alex"}
	const why = "It may be a neighbour"
	for name, c := range map[string]struct {
		named, left []string
		asked       string
	}{
		"one of three":          {[]string{"robin"}, []string{"Sam's", "Alex"}, "Not sure about Robin. " + why},
		"two of three":          {[]string{"Sam\u2019s", "Alex", "Acme Energy"}, []string{"Robin"}, "Not sure about Sam's, Alex. " + why},
		"all":                   {held, nil, why},
		"none":                  {nil, held, why},
		"one it does not hold":  {[]string{"Acme Energy"}, held, why},
		"no part for the names": {[]string{"absent"}, held, why},
	} {
		for _, how := range []attributes.Unsure{attributes.Leave, attributes.AskMe, attributes.Guess} {
			ask := how == attributes.AskMe
			set := household()
			var doubts []any
			for _, key := range keys {
				set = change(set, key, func(a *attributes.Attribute) { a.Unsure = how })
				d := map[string]any{"field": key, "names": c.named, "why": why, "printed": "", "others": []any{map[string]any{"value": "Globex Water", "printed": ""}}}
				if name == "no part for the names" {
					delete(d, "names")
				}
				doubts = append(doubts, d)
			}
			r := filed(t, Input{Attributes: set}, "x", map[string]any{"confidence": "low", "unreadable": true, "reason": why, "people": held, "tags": held, "a14": held, "doubts": doubts})
			asks := r.Settle(everywhere, nobody)
			// A guess keeps the names given.
			want := c.left
			if how != attributes.Leave {
				want = held
			}
			for key, got := range map[string][]string{"person": r.People, "tag": r.Tags, "a14": r.Values["a14"].Names} {
				if !slices.Equal(got, want) {
					t.Errorf("%s, asks %v, %s: %v", name, ask, key, got)
				}
			}
			if !asks || ask && len(r.Doubts) != len(keys) || !ask && len(r.Doubts) != 0 {
				t.Errorf("%s, asks %v: %v, %+v", name, ask, asks, r.Doubts)
			}
			for _, d := range r.Doubts {
				if d.Why != c.asked || len(d.Others) != 1 {
					t.Errorf("%s: %+v", name, d)
				}
			}
			if ask && r.Reason != c.asked {
				t.Errorf("%s: reason %q", name, r.Reason)
			}
		}
	}
}

func TestTwoDoubtsOfOneAttributeTakeAwayTheNamesOfBoth(t *testing.T) {
	doubt := func(name string) any {
		return map[string]any{"field": "tag", "names": []string{name}, "why": "w", "printed": "", "others": []any{}}
	}
	r := filed(t, Input{}, "x", map[string]any{"confidence": "low", "unreadable": true, "tags": []string{"Home", "Water", "Tax"}, "doubts": []any{doubt("Home"), doubt("Tax")}})
	if !r.Settle(everywhere, nobody) || len(r.Doubts) != 0 || !slices.Equal(r.Tags, []string{"Water"}) {
		t.Errorf("%+v", r)
	}
}

func TestASecondDoubtOfOneDetailStillSaysWhatItHasAgainstIt(t *testing.T) {
	set := change(household(), "account", func(a *attributes.Attribute) { a.Unsure = attributes.Guess })
	set = change(set, "person", func(a *attributes.Attribute) { a.Unsure = attributes.Guess })
	doubt := func(field string, wrong bool, others ...any) any {
		return map[string]any{"field": field, "why": "w", "printed": "", "wrong_id": wrong, "others": append([]any{}, others...)}
	}
	leo := map[string]any{"value": "Leo", "printed": "", "as_likely": true}
	r := filed(t, Input{Attributes: set}, "Account 1234 5678", map[string]any{
		"account": map[string]any{"id": "1234 5678", "others": []string{}}, "people": []string{"Mia"},
		"doubts": []any{doubt("account", false), doubt("person", false), doubt("account", true), doubt("person", false, leo)},
	})
	r.Settle(everywhere, nobody)
	if len(r.Unasked) != 1 || !r.Unasked[0].WrongID || !slices.Equal(r.People, []string{"Mia", "Leo"}) {
		t.Errorf("unasked %+v, people %v", r.Unasked, r.People)
	}
}

func TestAnUnreadablePaperWaitsOnceEveryDoubtItNamedIsSettled(t *testing.T) {
	r := filed(t, Input{}, "Account 1234 5678", map[string]any{
		"confidence": "low", "unreadable": true, "account": map[string]any{"id": "1234 5678", "others": []string{}},
		"doubts": []any{map[string]any{"field": "account", "why": "w", "printed": "", "others": []any{}}},
	})
	r.Settle(everywhere, nobody)
	if !r.Without(func(key string) bool { return key == "account" }, everywhere, nobody) {
		t.Errorf("filed: %+v", r)
	}
}

func TestADoubtHasRoomForNamesOnlyWhereAnAttributeHoldsSeveral(t *testing.T) {
	for want, set := range map[bool]attributes.Set{true: household(), false: only(household(), "sender", "account")} {
		var form formSchema
		if err := json.Unmarshal(Form(set), &form); err != nil {
			t.Fatal(err)
		}
		if _, ok := form.Properties["doubts"].Items.Properties["names"]; ok != want {
			t.Errorf("room for names %v, want %v", ok, want)
		}
	}
}

func TestWithEveryAttributeOffADoubtfulDocumentIsStillAskedAbout(t *testing.T) {
	for name, doubts := range map[string][]any{
		"a date read two ways": {map[string]any{"field": "date", "why": "w", "printed": "", "others": []any{map[string]any{"value": "2026-04-02", "printed": ""}}}},
		"no doubt named":       {},
	} {
		r := filed(t, Input{Attributes: only(household())}, "x", map[string]any{"confidence": "low", "date": "2026-02-04", "doubts": doubts})
		if !r.Settle(everywhere, nobody) || !r.NeedsLook || len(r.Doubts) != len(doubts) {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestWhatAPersonSetIsNeitherFilledNorDoubted(t *testing.T) {
	r := filed(t, Input{SetByPerson: FieldSender, ByHand: []string{"about"}}, "x", map[string]any{
		"sender": "Acme Energy", "about": "Flat",
		"doubts": []any{
			map[string]any{"field": "sender", "why": "w", "printed": "", "others": []any{}},
			map[string]any{"field": "about", "why": "w", "printed": "", "others": []any{}},
		},
	})
	if r.Sender != "" || len(r.Values) != 0 || len(r.Doubts) != 0 {
		t.Errorf("%+v", r)
	}
}

func TestAFillAsksForOneAttributeAndLeavesEmptyWhatItIsNotSureOf(t *testing.T) {
	set := household()
	in := Input{Attributes: set, Only: "about", Pages: []Page{{1, "x"}}}
	form, _ := makeForm(set, "about")
	var s formSchema
	if err := json.Unmarshal(form, &s); err != nil {
		t.Fatal(err)
	}
	if want := []string{"about", "confidence", "doubts"}; !slices.Equal(s.Required, want) {
		t.Fatalf("required %v", s.Required)
	}
	for name, c := range map[string]struct {
		answer map[string]any
		filled bool
	}{
		"sure":    {map[string]any{"about": "Flat"}, true},
		"low":     {map[string]any{"about": "Flat", "confidence": "low"}, false},
		"doubted": {map[string]any{"about": "Flat", "doubts": []any{map[string]any{"field": "about", "why": "w", "printed": "", "others": []any{}}}}, false},
	} {
		_, r, err := send(t, in, empty(t, form, c.answer))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.Values["about"]; ok != c.filled || r.Settle(everywhere, nobody) || len(r.Doubts) != 0 || r.Fields != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
	in.Only = "gone"
	if _, _, err := send(t, in, "{}"); err == nil {
		t.Error("an attribute that is not on was asked for")
	}
}

func TestAnAnswerMustHaveWhatTheFormAskedForAndNothingMore(t *testing.T) {
	all := household()
	five := []string{"sender", "type", "person", "tag", "note"}
	sets := map[string]attributes.Set{"none on": only(all)}
	for _, off := range five {
		sets[off+" off"] = only(all, slices.DeleteFunc(slices.Clone(five), func(k string) bool { return k == off })...)
	}
	for name, set := range sets {
		answer := empty(t, Form(set), nil)
		if _, _, err := send(t, Input{Attributes: set, Pages: []Page{{1, "x"}}}, answer); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, answer := range map[string]map[string]any{
		"no people": {"people": nil}, "no amount": {"amount": nil}, "text for an ID": {"account": "1234"},
	} {
		if _, _, err := send(t, Input{Attributes: all, Pages: []Page{{1, "x"}}}, empty(t, Form(all), answer)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestTheTrialSendsTheFormWithMadeUpText(t *testing.T) {
	set := household()
	var body string
	c := fake(t, `{}`, &body)
	if err := Try(context.Background(), c, "m", set); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "Water bill") || !strings.Contains(body, `"a14"`) {
		t.Errorf("sent %s", body)
	}
}
