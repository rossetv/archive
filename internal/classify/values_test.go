package classify

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/attributes"
)

func TestALongRunOfDigitGroupsIsSearchedQuickly(t *testing.T) {
	r := reading{text: "1" + strings.Repeat(" 234", 200_000) + "\nTotal 3 999 999 999 999,00"}
	// The run is long enough that trying every tail takes minutes and a linear
	// search a second or so, which leaves a slow machine room under the limit.
	start := time.Now()
	if !r.printsFigure(999_999_999_999_000, "") {
		t.Error("the longest amount after a count is not found")
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %v", took)
	}
}

// doubt is a doubt as the model writes one.
func doubt(field, why string, offered ...string) map[string]any {
	others := []any{}
	for _, v := range offered {
		others = append(others, map[string]any{"value": v, "printed": v})
	}
	return map[string]any{"field": field, "names": []any{}, "why": why, "printed": "", "others": others}
}

func TestADateDetailIsAskedAboutWhereTheModelGaveOrOfferedOne(t *testing.T) {
	set := change(household(), "expires", func(a *attributes.Attribute) { a.Unsure = attributes.AskMe })
	month := "Only a month is printed"
	for name, c := range map[string]struct {
		answer map[string]any
		asks   bool
	}{
		"given":        {map[string]any{"expires": "03/2027", "doubts": []any{doubt("expires", month)}}, true},
		"only offered": {map[string]any{"doubts": []any{doubt("expires", month, "03/2027")}}, true},
		"on a low reading of an undated paper": {map[string]any{"confidence": "low",
			"doubts": []any{doubt("date", "No date is printed"), doubt("expires", month, "03/2027")}}, true},
		"not there at all": {map[string]any{"doubts": []any{doubt("expires", "No end is printed", " ")}}, false},
	} {
		r := filed(t, Input{Attributes: set}, "Card 03/2027", c.answer)
		r.Undated = true
		if got := r.Settle(everywhere, nobody); got != c.asks || c.asks && (len(r.Doubts) != 1 || r.Doubts[0].Field != "expires") {
			t.Errorf("%s: asks %v, %+v", name, got, r.Doubts)
		}
	}
}

func TestAnUndatedPaperIsFiledUnlessSomethingBesideItsDateIsUnclear(t *testing.T) {
	const illegible = "Half of the page is illegible"
	date := doubt("date", "No issue day appears on the pages provided", "2026-02-03", "2026-03-04")
	person, sender := doubt("person", "Two people are named"), doubt("sender", "The letterhead is torn")
	for name, c := range map[string]struct {
		reason string
		doubts []any
		waits  bool
		want   string // the reason it waits with
		asks   string
	}{
		"the fixed sentence":          {"The date is missing", nil, false, "", ""},
		"unreadable, with the date":   {"Most of the page is unreadable, including the date", nil, true, "Most of the page is unreadable, including the date", ""},
		"a reason in other words":     {"No issue date is shown, and pages 4 and 5 are not in the text.", []any{date}, false, "", ""},
		"in capitals":                 {"Neither signed nor DATED", []any{date}, false, "", ""},
		"the doubt's own words":       {"No issue day appears on the pages provided", []any{date}, false, "", ""},
		"no reason but the doubt":     {"", []any{date}, false, "", ""},
		"nothing said at all":         {"", nil, true, "", ""},
		"about something else":        {illegible, []any{date}, true, illegible, ""},
		"something not up to date":    {"The meter reading is not up to date", []any{date}, true, "The meter reading is not up to date", ""},
		"something out of date":       {"The certificate is out-of-date and torn", []any{date}, true, "The certificate is out-of-date and torn", ""},
		"totals of the year to date":  {"The year-to-date totals are smudged", []any{date}, true, "The year-to-date totals are smudged", ""},
		"a person doubted too":        {"The date is unclear", []any{date, person}, true, "", "person"},
		"a sender doubted, no date":   {"The date is unclear", []any{sender}, true, "", "sender"},
		"a type that is not asked of": {illegible, []any{date, doubt("type", "It may be a bill")}, true, illegible, ""},
	} {
		set := change(household(), "type", func(a *attributes.Attribute) { a.Unsure = attributes.Leave })
		set = change(set, "person", func(a *attributes.Attribute) { a.Unsure = attributes.AskMe })
		answer := map[string]any{"confidence": "low", "reason": c.reason}
		if c.doubts != nil {
			answer["doubts"] = c.doubts
		}
		r := filed(t, Input{Attributes: set}, "x", answer)
		r.Undated = true
		waits, asks := r.Settle(everywhere, nobody), ""
		for _, d := range r.Doubts {
			asks += d.Field
		}
		if waits != c.waits || r.Reason != c.want || asks != c.asks {
			t.Errorf("%s: waits %v with %q, asking %q", name, waits, r.Reason, asks)
		}
	}
}

// What a person showed on another document settles one doubt, and the reading is
// judged as if the model had not had it.
func TestAReadingWithoutADoubtIsJudgedAsOneThatNeverHadIt(t *testing.T) {
	const which, illegible = "It is unclear which one it is", "Most of the page is illegible"
	expires := doubt("expires", which, "03/2027")
	date := doubt("date", "No date is printed", "2026-02-03")
	person := doubt("person", "Two people are named")
	set := change(change(household(), "expires", func(a *attributes.Attribute) { a.Unsure = attributes.AskMe }),
		"person", func(a *attributes.Attribute) { a.Unsure = attributes.AskMe })
	for name, c := range map[string]struct {
		confidence, reason string
		rest               []any
		undated            bool
		waits              bool
		want               string
	}{
		"over it alone":                       {"low", which, nil, false, false, ""},
		"with nothing said":                   {"low", "", nil, false, false, ""},
		"not low":                             {"high", "", nil, false, false, ""},
		"illegible":                           {"low", illegible, nil, false, true, illegible},
		"illegible and undated":               {"low", illegible, nil, true, true, illegible},
		"undated":                             {"low", "No date is printed", []any{date}, true, false, ""},
		"undated, over it alone":              {"low", which, []any{date}, true, false, ""},
		"another question":                    {"low", which, []any{person}, false, true, ""},
		"another question, undated":           {"low", illegible, []any{person}, true, true, ""},
		"another question, not low":           {"medium", "", []any{person}, false, true, ""},
		"another question that is the reason": {"low", "Two people are named", []any{person}, false, true, "Two people are named"},
	} {
		judged := func(reason string, doubts []any) Result {
			r := filed(t, Input{Attributes: set}, "Card 03/2027, 3 February 2026", map[string]any{"confidence": c.confidence, "reason": reason, "doubts": doubts})
			r.Undated = c.undated
			r.Settle(everywhere, nobody)
			return r
		}
		got := judged(c.reason, append([]any{expires}, c.rest...))
		if len(got.Doubts) == 0 || got.Doubts[0].Field != "expires" {
			t.Fatalf("%s: it asks %+v at first", name, got.Doubts)
		}
		waits := got.Without(func(key string) bool { return key == "expires" }, everywhere, nobody)
		if waits != c.waits || got.NeedsLook != waits || got.Reason != c.want || len(got.Doubts) != 0 && got.Doubts[0].Field != "person" {
			t.Errorf("%s: waits %v with %q, asking %+v", name, waits, got.Reason, got.Doubts)
		}
		// So where nothing on the document could be asked about.
		silent := judged(c.reason, append([]any{doubt("expires", which)}, c.rest...))
		if waits := silent.Without(func(key string) bool { return key == "expires" }, everywhere, nobody); waits != c.waits || silent.Reason != c.want {
			t.Errorf("%s: with nothing to ask of it, waits %v with %q", name, waits, silent.Reason)
		}
		if c.reason == which || c.reason == "" {
			continue // said of the doubt itself
		}
		if never := judged(c.reason, append([]any{}, c.rest...)); never.NeedsLook != waits || never.Reason != got.Reason || !reflect.DeepEqual(never.Doubts, got.Doubts) || !reflect.DeepEqual(never.NoDate, got.NoDate) {
			t.Errorf("%s: %+v, and %+v without the doubt", name, got, never)
		}
	}
}

func TestALowReadingOverADetailThatIsNotPrintedIsFiled(t *testing.T) {
	const illegible = "Half of the page is illegible"
	total, end := doubt("amount", "No total is printed"), doubt("expires", "No end is printed")
	set := household()
	for _, key := range []string{"amount", "expires"} {
		set = change(set, key, func(a *attributes.Attribute) { a.Unsure = attributes.AskMe })
	}
	set = change(set, "tag", func(a *attributes.Attribute) { a.Unsure = attributes.Leave })
	for name, c := range map[string]struct {
		reason string
		doubts []any
		waits  bool
	}{
		"the doubt's own words": {"No total is printed", []any{total, end}, false},
		"its name in passing":   {"Unreadable, including the amount", []any{total}, true},
		"a date in passing":     {"Unreadable, including the date it expires", []any{end}, true},
		"no reason given":       {"", []any{total, end}, false},
		"about something else":  {illegible, []any{total, end}, true},
		"tags left empty too":   {"", []any{total, doubt("tag", "Two tags fit")}, true},
	} {
		r := filed(t, Input{Attributes: set}, "x", map[string]any{"confidence": "low", "reason": c.reason, "doubts": c.doubts})
		if got := r.Settle(everywhere, nobody); got != c.waits || len(r.Doubts) != 0 || got && r.Reason != c.reason {
			t.Errorf("%s: waits %v with %q, %+v", name, got, r.Reason, r.Doubts)
		}
	}
}

func TestAnUnreadablePaperWaitsThoughOnlyItsDateIsSaidToBeMissing(t *testing.T) {
	r := filed(t, Input{}, "x", map[string]any{"confidence": "low", "unreadable": true, "reason": DateMissing})
	r.Undated = true
	if !r.Settle(everywhere, nobody) {
		t.Errorf("filed: %+v", r)
	}
}

// Settled by the best guess, a date would be wrong half the time without a word.
func TestADatePrintedSoThatItReadsTwoWaysIsAskedThoughTheModelNamesNoOther(t *testing.T) {
	for name, c := range map[string]struct {
		date, printed string
		offered       []string
		other         string // "" where it is not asked about
	}{
		"day first":                    {"2026-02-04", "04/02/2026", nil, "2026-04-02"},
		"month first":                  {"2026-04-02", "04/02/2026", nil, "2026-02-04"},
		"among words, with dots":       {"2026-02-04", "Received on 4.2.26.", nil, "2026-04-02"},
		"beside three other dates":     {"2026-02-04", "04-02-2026", []string{"2026-02-05", "2026-02-06", "2026-02-07"}, "2026-04-02"},
		"the same day either way":      {"2026-03-03", "03/03/2026", nil, ""},
		"no month either way":          {"2025-12-25", "25/12/2025", nil, ""},
		"in words":                     {"2026-02-04", "4 February 2026", nil, ""},
		"year first":                   {"2026-02-04", "2026-02-04", nil, ""},
		"words of another date":        {"2026-02-04", "05/06/2026", nil, ""},
		"no words of the paper quoted": {"2026-02-04", "", nil, ""},
	} {
		unsure := doubt("date", "It may be either", c.offered...)
		unsure["printed"] = c.printed
		r := filed(t, Input{}, "Dated "+c.printed, map[string]any{"date": c.date, "sender": "Acme Energy", "confidence": "low", "doubts": []any{unsure}})
		if asks := r.Settle(everywhere, nobody); asks != (c.other != "") {
			t.Errorf("%s: asks %v, %+v", name, asks, r.Doubts)
		} else if asks && r.Doubts[0].Others[0].Value != c.other {
			t.Errorf("%s: offers %+v", name, r.Doubts[0].Others)
		}
	}
}
