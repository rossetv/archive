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

func TestTheModelsReasonStandsWhereAnUndatedPaperWaitsWithNoQuestion(t *testing.T) {
	const noDate, both = "No date is printed", "Neither a date nor a total can be read"
	date, total := doubt("date", noDate), doubt("amount", "No total is printed")
	sender := doubt("sender", "The letterhead is torn")
	for name, c := range map[string]struct {
		reason string
		doubts []any
		want   string
	}{
		"a total that is not printed":   {both, []any{date, total}, both},
		"and a sender not to ask about": {both, []any{date, total, sender}, both},
		"the date's own complaint":      {noDate, []any{date, total}, ""},
	} {
		set := change(household(), "sender", func(a *attributes.Attribute) { a.Ask = false })
		r := filed(t, Input{Attributes: set}, "x", map[string]any{"confidence": "low", "reason": c.reason, "doubts": c.doubts})
		r.Undated = true
		if !r.Settle(everywhere, nobody) || len(r.Doubts) != 0 || r.Reason != c.want {
			t.Errorf("%s: %v, reason %q, %+v", name, r.NeedsLook, r.Reason, r.Doubts)
		}
	}
}
