package classify

import (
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
	set := change(household(), "expires", func(a *attributes.Attribute) { a.Ask = true })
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
		"no doubt named":              {"The date line is blank, so the document date is unknown.", nil, false, "", ""},
		"a reason in other words":     {"No issue date is shown, and pages 4 and 5 are not in the text.", []any{date}, false, "", ""},
		"in capitals":                 {"Neither signed nor DATED", nil, false, "", ""},
		"the doubt's own words":       {"No issue day appears on the pages provided", []any{date}, false, "", ""},
		"no reason but the doubt":     {"", []any{date}, false, "", ""},
		"nothing said at all":         {"", nil, true, "", ""},
		"about something else":        {illegible, []any{date}, true, illegible, ""},
		"something not up to date":    {"The meter reading is not up to date", []any{date}, true, "The meter reading is not up to date", ""},
		"no word of its own":          {"The mandate is torn", nil, true, "The mandate is torn", ""},
		"a person doubted too":        {"The date is unclear", []any{date, person}, true, "", "person"},
		"a sender doubted, no date":   {"The date is unclear", []any{sender}, true, "", "sender"},
		"a type that is not asked of": {illegible, []any{date, doubt("type", "It may be a bill")}, true, illegible, ""},
	} {
		set := change(household(), "type", func(a *attributes.Attribute) { a.Ask = false })
		set = change(set, "person", func(a *attributes.Attribute) { a.Ask = true })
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

func TestALowReadingOverADetailThatIsNotPrintedIsFiled(t *testing.T) {
	const illegible = "Half of the page is illegible"
	total, end := doubt("amount", "No total is printed"), doubt("expires", "No end is printed")
	set := household()
	for _, key := range []string{"amount", "expires"} {
		set = change(set, key, func(a *attributes.Attribute) { a.Ask = true })
	}
	set = change(set, "tag", func(a *attributes.Attribute) { a.Ask = false })
	for name, c := range map[string]struct {
		reason string
		doubts []any
		waits  bool
	}{
		"an amount":                {"The amount is nowhere on it", []any{total}, false},
		"when it runs out":         {"No expiry date is shown", []any{end}, false},
		"no reason given":          {"", []any{total, end}, false},
		"about something else":     {illegible, []any{total, end}, true},
		"a word for a date of two": {"No expiry date is shown", []any{total}, true},
		"tags left empty too":      {"", []any{total, doubt("tag", "Two tags fit")}, true},
	} {
		r := filed(t, Input{Attributes: set}, "x", map[string]any{"confidence": "low", "reason": c.reason, "doubts": c.doubts})
		if got := r.Settle(everywhere, nobody); got != c.waits || len(r.Doubts) != 0 || got && r.Reason != c.reason {
			t.Errorf("%s: waits %v with %q, %+v", name, got, r.Reason, r.Doubts)
		}
	}
}
