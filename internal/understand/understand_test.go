package understand

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

type doc struct{ sender, kind, person, year, text, collection string }

// shelf is an archive of a few made-up papers. near holds the word it would
// offer for one that is on no page.
type shelf struct {
	docs  []doc
	names []Name
	near  map[string]string
	hand  map[string][]string // the filters set by hand
}

func (s shelf) ByHand(key string) []string { return s.hand[key] }

func (s shelf) Names(context.Context) ([]Name, error) {
	names := slices.Clone(s.names)
	seen := map[Name]bool{}
	for _, d := range s.docs {
		for _, n := range []Name{{"sender", d.sender, d.sender}, {"type", d.kind, d.kind}, {"person", d.person, d.person}} {
			if n.Name != "" && !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	return names, nil
}

func (s shelf) Find(_ context.Context, words string, filters []Name) ([]int64, int, error) {
	var ids []int64
	for id, d := range s.docs {
		have := map[string]string{"sender": d.sender, "type": d.kind, "person": d.person, "year": d.year, "collection": d.collection}
		page := split(d.sender + " " + d.kind + " " + d.text)
		outside := false
		for key, values := range s.hand {
			outside = outside || !slices.Contains(values, have[key])
		}
		if !outside && !slices.ContainsFunc(filters, func(f Name) bool { return have[f.Key] != f.Value }) &&
			!slices.ContainsFunc(split(words), func(w word) bool {
				return !slices.ContainsFunc(page, func(p word) bool { return strings.HasPrefix(p.text, w.text) })
			}) {
			ids = append(ids, int64(id))
		}
	}
	return ids, len(ids), nil
}

func (s shelf) Nearest(_ context.Context, w string) (string, bool, error) {
	to, ok := s.near[w]
	return to, ok, nil
}

func (s shelf) Says(_ context.Context, w string) (bool, error) {
	return slices.ContainsFunc(s.docs, func(d doc) bool {
		return slices.ContainsFunc(split(d.sender+" "+d.kind+" "+d.text), func(p word) bool { return p.text == w })
	}), nil
}

func (s shelf) Types(ctx context.Context, words string, filters []Name) ([]Name, error) {
	ids, _, err := s.Find(ctx, words, filters)
	count := map[string]int{}
	var out []Name
	for _, id := range ids {
		k := s.docs[id].kind
		if count[k] == 0 {
			out = append(out, Name{"type", k, k})
		}
		count[k]++
	}
	slices.SortStableFunc(out, func(a, b Name) int { return count[b.Value] - count[a.Value] })
	return out, err
}

var home = shelf{
	docs: []doc{
		{"Globex Water", "Bill", "Sam", "2025", "Water bill. Amount due. How much water was used", ""},
		{"Globex Water", "Bill", "Sam", "2024", "Water bill. Amount due", ""},
		{"Initech Insurance", "Insurance", "Alex", "2026", "Home insurance. The boiler and heating cover", ""},
		{"O'Example Plumbing", "Certificate", "", "2025", "Boiler service record, heating system", ""},
		{"Umbrella Bank", "Statement", "Alex", "2025", "Salary credit", ""},
		{"Umbrella Bank", "Statement", "Alex", "2024", "Salary credit", ""},
		{"Soylent Foods Ltd", "Payslip", "Alex", "2025", "Net pay", ""},
		{"Soylent Foods Ltd", "Letter", "Alex", "2025", "Your payslip is online", ""},
		{"Beispiel & Söhne Büro", "Contract", "", "2025", "Dishwasher appliance warranty, a guarantee of five years", ""},
	},
	near: map[string]string{"insurence": "insurance", "garantie": "guarantee", "boilers": "boiler"}, //nolint:misspell // a slip to mend
}

// show writes a choice as its kind, words and filters on one line.
func show(c Choice) string {
	s := c.Kind + " " + fmt.Sprintf("%q", c.Words)
	for _, f := range c.Filters {
		s += " " + f.Key + "=" + f.Value
	}
	return s
}

func TestRead(t *testing.T) {
	for _, tt := range []struct {
		typed   string
		noKey   bool
		want    []string
		ask     string
		mended  []Mend
		apart   bool // no document has all the words
		archive *shelf
	}{
		{typed: "boiler", want: []string{`words "boiler"`, `filters "boiler" type=Insurance`, `filters "boiler" type=Certificate`}, ask: "boiler"},
		{typed: "how much did I pay for water last year", want: []string{
			`filters "" sender=Globex Water year=2025`, `filters "" sender=Globex Water`}},
		{typed: "cover if the heating breaks", apart: true, ask: "cover if the heating breaks", want: []string{
			`meaning "cover if the heating breaks"`, `words "cover"`, `words "heating"`}},
		{typed: "cover if the heating breaks", noKey: true, apart: true, want: []string{`words "cover"`, `words "heating"`}},
		{typed: "insurence", want: []string{ //nolint:misspell // a slip to mend
			`words "insurance"`, `filters "" type=Insurance`}, ask: "insurence", mended: []Mend{{"insurence", "insurance"}}, //nolint:misspell // a slip to mend
			archive: &shelf{docs: append(slices.Clone(home.docs), doc{"Hooli Mobile", "Invoice", "", "2025", "Phone insurance", ""}), near: home.near}},
		{typed: "payslip", want: []string{`words "payslip"`, `filters "" type=Payslip`}, ask: "payslip"},
		{typed: "Garantie Spülmaschine", apart: true, ask: "Garantie Spülmaschine", want: []string{`meaning "Garantie Spülmaschine"`}},
		{typed: "salary 2025", want: []string{`words "salary" year=2025`}, ask: "salary"},

		// A plural is not a slip, so nothing says that it was changed.
		{typed: "boilers service", want: []string{`words "boiler service"`}, ask: "boilers service"},
		// A word is left alone where mending it would still find nothing.
		{typed: "insurence pizza", apart: true, ask: "insurence pizza", want: []string{`meaning "insurence pizza"`}}, //nolint:misspell // a slip to mend
		// What became a filter is cut from the question, and the rest is left letter for letter.
		{typed: "Alex’s  Salary, from LAST year?", want: []string{
			`filters "Salary" person=Alex year=2025`, `filters "Salary" person=Alex`}, ask: "Salary, from?"},
		{typed: "Alex pizza in 2025", apart: true, ask: "pizza in", want: []string{
			`meaning "Alex pizza in 2025" person=Alex year=2025`, `filters "" person=Alex year=2025`}},
		// Two letters and some figures are too few to ask about.
		{typed: "zz 4471 2025", apart: true, want: []string{}},
		{typed: "Alex ok", want: []string{}, apart: true, noKey: true, archive: &shelf{names: []Name{{"person", "Alex", "Alex"}}}},
		// A year inside a reference is no year.
		{typed: "GW-2025-K", apart: true, ask: "GW-2025-K", want: []string{`meaning "GW-2025-K"`}},
	} {
		t.Run(tt.typed, func(t *testing.T) {
			a := home
			if tt.archive != nil {
				a = *tt.archive
			}
			got, err := Read(context.Background(), a, tt.typed, now, !tt.noKey)
			if err != nil {
				t.Fatal(err)
			}
			shown := []string{}
			for _, c := range got.Choices {
				shown = append(shown, show(c))
			}
			if !slices.Equal(shown, tt.want) {
				t.Errorf("choices:\n got %q\nwant %q", shown, tt.want)
			}
			if got.Ask != tt.ask {
				t.Errorf("ask %q, want %q", got.Ask, tt.ask)
			}
			if !slices.Equal(got.Mended, tt.mended) {
				t.Errorf("mended %v, want %v", got.Mended, tt.mended)
			}
			if got.Whole == tt.apart {
				t.Errorf("whole %v, want %v", got.Whole, !tt.apart)
			}
		})
	}
}

func TestNames(t *testing.T) {
	s := shelf{
		docs: []doc{
			{sender: "Acme Office", text: "Acme Office", collection: "2"},
			{sender: "Acme Energy", text: "Hoover repair"},
			{sender: "Globex Office", text: "Globex Office"},
			{sender: "Hooli Office", text: "Hooli Office, the car"},
			{sender: "Initech", text: "Prescription", collection: "3"},
		},
		names: []Name{{"collection", "2", "Car"}, {"collection", "3", "Medical"}},
	}
	for typed, want := range map[string][]string{
		// A word in three senders' names names none of them.
		"office":  {`words "office"`},
		"hoo":     {`words "hoo"`, `filters "" sender=Hooli Office`},
		"car":     {`words "car"`, `filters "" collection=2`},
		"medical": {`filters "" collection=3`},
		// A collection is offered beside a single word only.
		"hooli car": {`words "hooli car"`},
	} {
		got, err := Read(context.Background(), s, typed, now, false)
		if err != nil {
			t.Fatal(err)
		}
		var shown []string
		for _, c := range got.Choices {
			shown = append(shown, show(c))
		}
		if !slices.Equal(shown, want) {
			t.Errorf("%s: got %q, want %q", typed, shown, want)
		}
	}
}

// check reads typed against s without search by meaning and compares the choices.
func check(t *testing.T, s shelf, typed string, want ...string) {
	t.Helper()
	got, err := Read(context.Background(), s, typed, now, false)
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, c := range got.Choices {
		shown = append(shown, show(c))
	}
	if !slices.Equal(shown, want) {
		t.Errorf("%s:\n got %q\nwant %q", typed, shown, want)
	}
}

func TestANameOfSeveralWordsIsTheOneThatMatchesMostOfThem(t *testing.T) {
	s := shelf{docs: []doc{
		{sender: "Acme Insurance", kind: "Letter", person: "Sam", text: "Bank details"},
		{sender: "Acme Bank", kind: "Letter", person: "Sam"},
		{sender: "Zenith Gas", kind: "Bill", person: "Sam", text: "Airways"},
		{sender: "Zenith Airways", kind: "Ticket", person: "Sam"},
	}}
	check(t, s, "Acme Bank letter", `filters "" sender=Acme Bank type=Letter`, `words "Acme Bank letter"`)
	check(t, s, "Sam Zenith Airways", `filters "" person=Sam sender=Zenith Airways`)
	// Where two match equally, both stay on offer, after every sender's papers.
	check(t, s, "Acme letter", `filters "Acme" type=Letter`, `filters "" sender=Acme Insurance type=Letter`,
		`filters "" sender=Acme Bank type=Letter`)
}

func TestAFillerWordThatNamesAPersonOrATypeIsRead(t *testing.T) {
	people := shelf{docs: []doc{
		{sender: "Globex Water", kind: "Passport", person: "Will"},
		{sender: "Globex Water", kind: "Passport", person: "Sam"},
		{sender: "Initech", kind: "Record", person: "Will", text: "boiler serviced"},
		{sender: "Initech", kind: "Record", person: "Sam", text: "boiler serviced"},
	}}
	check(t, people, "Will passport", `filters "" type=Passport person=Will`, `filters "" type=Passport`)
	check(t, people, "Will's passport", `filters "" type=Passport person=Will`, `filters "" type=Passport`)
	// The word may be no name at all, so everybody's papers stay on offer.
	check(t, people, "when will the boiler be serviced",
		`filters "boiler serviced" person=Will`, `words "boiler serviced"`)
	// A name that was plainly typed wins over one a filler word spells.
	check(t, people, "will Sam's passport", `filters "" person=Sam type=Passport`)

	// Nor is the question asked by meaning held to them.
	got, err := Read(context.Background(), people, "when will the chimney be swept", now, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Choices) == 0 || show(got.Choices[0]) != `meaning "when will the chimney be swept"` {
		t.Errorf("by meaning: %v", got.Choices)
	}

	types := shelf{docs: []doc{
		{sender: "Initech", kind: "Will", person: "Sam", text: "Last will"},
		{sender: "Williams Office", kind: "Letter", person: "Sam", text: "Nothing"},
	}}
	check(t, types, "will", `words "will"`, `filters "" type=Will`)
	check(t, types, "what is in the will", `filters "" type=Will`, `words "will"`)
}

func TestFillerWordsAloneAreLookedForAndAsked(t *testing.T) {
	s := shelf{docs: []doc{{sender: "Acme", text: "Files you asked for. How much do I pay"}}}
	for _, typed := range []string{"files", "how much do I pay"} {
		got, err := Read(context.Background(), s, typed, now, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Choices) != 1 || show(got.Choices[0]) != fmt.Sprintf("words %q", typed) || got.Ask != typed {
			t.Errorf("%s: got %v, ask %q", typed, got.Choices, got.Ask)
		}
	}
	// A sender's name that starts with one is not offered for it.
	check(t, shelf{docs: []doc{{sender: "Payne Ltd", text: "Pay"}, {sender: "Acme", text: "Pay"}}}, "pay", `words "pay"`)
}

func TestAYearRunsFrom1950ToTheNextOne(t *testing.T) {
	for value, is := range map[string]bool{"1949": false, "1950": true, "2008": true, "2027": true, "2028": false} {
		s := shelf{docs: []doc{{sender: "Acme", year: value, text: "passport " + value}}}
		want := fmt.Sprintf("words %q", "passport "+value)
		if is {
			want = `words "passport" year=` + value
		}
		check(t, s, "passport "+value, want)
	}
}

func TestAConnectiveNamesNothingOnItsOwn(t *testing.T) {
	s := shelf{docs: []doc{
		{kind: "Proof of Address", year: "2025", text: "boiler"},
		{kind: "Terms and Conditions", year: "2025", text: "boiler"},
		{kind: "Invoice", text: "boiler cost"},
	}}
	check(t, s, "what is the cost of the boiler", `words "boiler"`,
		`filters "boiler" type=Proof of Address`, `filters "boiler" type=Terms and Conditions`)
	// With the rest of the name typed, it is part of the name and nothing is left to ask.
	for _, c := range []struct{ typed, want, ask string }{
		{"proof of address 2025", `filters "" type=Proof of Address year=2025`, ""},
		{"boiler terms and conditions 2025", `filters "boiler" type=Terms and Conditions year=2025`, "boiler"},
	} {
		got, err := Read(context.Background(), s, c.typed, now, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Choices) == 0 || show(got.Choices[0]) != c.want || got.Ask != c.ask {
			t.Errorf("%s: got %v, ask %q", c.typed, got.Choices, got.Ask)
		}
	}
}

func TestAFilterSetByHandStaysWhateverIsTyped(t *testing.T) {
	docs := []doc{
		{sender: "Globex", kind: "Bill", year: "2025", text: "Boiler bill, see our letter of last year"},
		{sender: "Globex", kind: "Bill", year: "2024", text: "Boiler bill. 2025 charges"},
		{sender: "Globex", kind: "Letter", year: "2025", text: "Boiler letter"},
	}
	bills := map[string][]string{"type": {"Bill"}}
	for _, tt := range []struct {
		typed string
		hand  map[string][]string
		first string
		ask   string
	}{
		{"boiler letter", nil, `words "boiler letter"`, "boiler letter"},
		// Another type than the one set is no name: it is looked for within the bills.
		{"boiler letter", bills, `words "boiler letter"`, "boiler letter"},
		// The type already set is read, and is not looked for.
		{"boiler bill", bills, `filters "boiler" type=Bill`, "boiler"},
		// Where two are set, reading one of them would switch the other off.
		{"boiler letter", map[string][]string{"type": {"Bill", "Letter"}}, `words "boiler letter"`, "boiler letter"},
		{"boiler 2025", map[string][]string{"year": {"2024"}}, `words "boiler 2025"`, "boiler 2025"},
		{"boiler 2025", map[string][]string{"year": {"2025"}}, `words "boiler" year=2025`, "boiler"},
		{"boiler last year", map[string][]string{"year": {"2024"}}, `meaning "boiler last year"`, "boiler last year"},
		{"boiler last year", map[string][]string{"year": {"2025"}}, `words "boiler" year=2025`, "boiler"},
	} {
		got, err := Read(context.Background(), shelf{docs: docs, hand: tt.hand}, tt.typed, now, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Choices) == 0 || show(got.Choices[0]) != tt.first || got.Ask != tt.ask {
			t.Errorf("%s with %v: got %v, ask %q", tt.typed, tt.hand, got.Choices, got.Ask)
		}
		for _, c := range got.Choices {
			for _, f := range c.Filters {
				if set := tt.hand[f.Key]; set != nil && !slices.Equal(set, []string{f.Value}) {
					t.Errorf("%s with %v: offered %s", tt.typed, tt.hand, show(c))
				}
			}
		}
	}
}

func TestAFigureIsNotAlwaysAYear(t *testing.T) {
	s := shelf{docs: []doc{
		{kind: "Receipt", year: "2025", text: "A deposit of £2000"},
		{kind: "Letter", year: "2025", text: "Your PIN 1984. Balance 1950"},
		{kind: "Letter", year: "2000", text: "An old deposit"},
	}}
	// Money is never a year, though papers of that year have the word too.
	for _, typed := range []string{"deposit £2000", "deposit 2000€", "deposit ($2000)"} {
		got, err := Read(context.Background(), s, typed, now, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Choices) == 0 || slices.ContainsFunc(got.Choices, func(c Choice) bool { return hasKey(c.Filters, "year") }) {
			t.Errorf("%s: got %v", typed, got.Choices)
		}
	}
	// A figure that finds nothing as a year is looked for as it stands.
	check(t, s, "PIN 1984", `words "PIN 1984"`)
	check(t, s, "balance 1950", `words "balance 1950"`)
	check(t, s, "1984", `words "1984"`)
	// One that finds something as a year stays one, and "last year" is never a figure.
	check(t, s, "deposit 2000", `words "deposit" year=2000`)
	check(t, s, "PIN last year", `words "PIN" year=2025`)
	// Where neither reading finds anything, the question is still held to the year.
	got, err := Read(context.Background(), s, "snowfall 2025", now, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Choices) != 1 || show(got.Choices[0]) != `meaning "snowfall 2025" year=2025` || got.Ask != "snowfall" {
		t.Errorf("by meaning: got %v, ask %q", got.Choices, got.Ask)
	}
}

// counted is a shelf that counts the searches made of it.
type counted struct {
	shelf
	finds *int
}

func (c counted) Find(ctx context.Context, words string, filters []Name) ([]int64, int, error) {
	*c.finds++
	return c.shelf.Find(ctx, words, filters)
}

func TestNoMoreNamesAreSearchedThanCanBeShown(t *testing.T) {
	var s shelf
	for i := range 30 {
		kind := fmt.Sprintf("Policy %d", i)
		s.docs = append(s.docs, doc{kind: kind, text: "home"})
	}
	// One word goes to each name in turn, and two go through the names that match as well.
	for _, typed := range []string{"policy", "home policy"} {
		finds := 0
		got, err := Read(context.Background(), counted{s, &finds}, typed, now, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Choices) != maxChoices || finds > 5 {
			t.Errorf("%s: %d choices after %d searches", typed, len(got.Choices), finds)
		}
	}
}

func TestTheBeginningOfASendersNameIsReadOnlyWhileItMayBeBeingTyped(t *testing.T) {
	const tenants = "Initech Association of Homeowners and Tenants"
	s := shelf{docs: []doc{
		{sender: tenants, kind: "Insurance", text: "Contents cover"},
		{sender: "Acme Cover", kind: "Insurance", text: "Home insurance"},
		{sender: "Globex Water", kind: "Bill", text: "Water used at home"},
	}}
	// A word before the last is finished, so it is looked for on the pages.
	check(t, s, "home insurance", `words "home insurance"`)
	check(t, s, "globe bill", `words "globe bill"`)
	// So is a last word that other papers have too.
	check(t, s, "insurance home", `words "insurance home"`)
	check(t, s, "home", `words "home"`, `filters "home" type=Insurance`, `filters "home" type=Bill`)
	// One that only the sender's own papers have may still be half typed.
	check(t, s, "bill globe", `filters "" type=Bill sender=Globex Water`)
	check(t, s, "insurance homeown", `filters "" type=Insurance sender=`+tenants)
	// A whole word or its plural names the sender wherever it stands.
	check(t, s, "tenant insurance", `filters "" sender=`+tenants+` type=Insurance`)
}

func TestPartOfASendersNameIsFirstLookedForOnEveryPage(t *testing.T) {
	s := shelf{docs: []doc{
		{sender: "Umbrella Bank", kind: "Statement", year: "2025", text: "Account"},
		{sender: "Hooli Credit", kind: "Statement", year: "2025", text: "Your bank account"},
		{sender: "Hooli Credit", kind: "Statement", year: "2024", text: "Your bank account"},
		{sender: "Globex Water", kind: "Invoice", year: "2025", text: "Water"},
	}}
	check(t, s, "bank statement", `filters "bank" type=Statement`, `filters "" sender=Umbrella Bank type=Statement`)
	check(t, s, "bank statement 2025", `filters "bank" type=Statement year=2025`,
		`filters "" sender=Umbrella Bank type=Statement year=2025`)
	check(t, s, "bank statement last year", `filters "bank" type=Statement year=2025`,
		`filters "" sender=Umbrella Bank type=Statement year=2025`)
	// Where the pages hold nobody else's, the sender says more.
	check(t, s, "globex invoice", `filters "" sender=Globex Water type=Invoice`)
	check(t, s, "umbrella bank statement", `filters "" sender=Umbrella Bank type=Statement`)
	check(t, s, "my bank statement", `filters "" sender=Umbrella Bank type=Statement`, `words "bank statement"`)
	s.hand = map[string][]string{"sender": {"Umbrella Bank"}}
	check(t, s, "bank statement", `filters "" sender=Umbrella Bank type=Statement`)
}

func TestASenderWithNothingUnderTheFiltersLeavesTheWordsAsTyped(t *testing.T) {
	s := shelf{docs: []doc{
		{sender: "Acme Energy", kind: "Bill", text: "Your statement"},
		{sender: "Umbrella Bank", kind: "Statement", text: "Acme Energy direct debit"},
	}}
	check(t, s, "energy statement", `words "energy statement"`,
		`filters "energy statement" type=Bill`, `filters "energy statement" type=Statement`)
}

func TestWordsInQuotesAreReadAsOneThingToLookFor(t *testing.T) {
	// Neither the sender, the type, the year nor the filler words in them are read.
	s := shelf{docs: []doc{
		{sender: "Acme Energy", kind: "Letter", person: "Sam", year: "2025", text: "terms of service of 2025"},
		{sender: "Acme Energy", kind: "Bill", person: "Sam", year: "2025", text: "service bill"},
	}, near: map[string]string{"terms": "forms"}}
	check(t, s, `"terms of service"`, `words "\"terms of service\""`)
	check(t, s, `Sam “terms of service 2025”`, `filters "“terms of service 2025”" person=Sam`)
	check(t, s, `Sam and "Acme Energy letter"`, `filters "\"Acme Energy letter\"" person=Sam`)
}

func TestAWordThatNothingHasIsNamed(t *testing.T) {
	for _, tt := range []struct {
		typed, first string
		missing      []string
	}{
		{"Priya payslip", `filters "" type=Payslip`, []string{"Priya"}},
		{"Xu's payslip", `filters "" type=Payslip`, []string{"Xu"}},
		{"Priya boiler", `words "boiler"`, []string{"Priya"}},
		{"Priya payslip 2024", `filters "" type=Payslip year=2024`, []string{"Priya"}},
		// Each is on some paper, only not together.
		{"dishwasher payslip", `filters "" type=Payslip`, []string{}},
		{"dishwasher salary 2024", `words "salary" year=2024`, []string{}},
		{"payslip", `words "payslip"`, []string{}},
		{`"net gain"`, "", []string{`"net gain"`}},
	} {
		s := home
		s.docs = append(slices.Clone(home.docs), doc{"Soylent Foods Ltd", "Payslip", "Alex", "2024", "Net pay", ""})
		got, err := Read(context.Background(), s, tt.typed, now, false)
		if err != nil {
			t.Fatal(err)
		}
		first := ""
		if len(got.Choices) > 0 {
			first = show(got.Choices[0])
		}
		if first != tt.first || !slices.Equal(got.Missing, tt.missing) {
			t.Errorf("%s: got %v, missing %q, want %s, %q", tt.typed, got.Choices, got.Missing, tt.first, tt.missing)
		}
	}
}
