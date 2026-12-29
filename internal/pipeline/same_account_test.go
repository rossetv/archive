package pipeline

import (
	"slices"
	"testing"
)

// Made up, with check digits that add up.
const (
	testIBAN   = "GB65 ACME 0000 0012 3456 78"
	sortIBAN   = "GB30 ACME 1122 3344 5566 77"
	branchIBAN = "GB62 ACME 1122 3388 7766 55"
	irishIBAN  = "IE03 ACME 1122 3344 5566 77"
	otherIBAN  = "BG60 ACME 1122 3344 5566 77"
)

func TestAnIBANAndTheNumberItEndsInAreOneAccount(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ids   []string
		held  string // "" where it asks
		offer []string
	}{
		"the number first":        {[]string{"12345678", testIBAN}, "12345678", nil},
		"the IBAN first":          {[]string{testIBAN, "12345678"}, testIBAN, nil},
		"with the sort code":      {[]string{"00-00-00 / 12345678", testIBAN}, "00-00-00 / 12345678", nil},
		"leading zeros":           {[]string{testIBAN, "0012345678"}, testIBAN, nil},
		"both forms and the IBAN": {[]string{"12345678", "00-00-00 12345678", testIBAN}, "12345678", nil},
		"another number":          {[]string{testIBAN, "87654321"}, "", []string{testIBAN, "87654321"}},
		"a third number":          {[]string{"12345678", testIBAN, "87654321"}, "", []string{"12345678", "87654321"}},
		"too short a tail":        {[]string{testIBAN, "45678"}, "", []string{testIBAN, "45678"}},
		"the sort code alone":     {[]string{sortIBAN, "11-22-33"}, sortIBAN, nil},
		"an Irish sort code":      {[]string{"11 22 33", irishIBAN}, "11 22 33", nil},
		"no sort code in it":      {[]string{otherIBAN, "11-22-33"}, "", []string{otherIBAN, "11-22-33"}},
		"another place in it":     {[]string{sortIBAN, "22-33-44"}, "", []string{sortIBAN, "22-33-44"}},
		"two numbers":             {[]string{"12345678", "345678"}, "", []string{"12345678", "345678"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.fake.set("account", idAnswer(c.ids[0], c.ids[1:]...))
			text := "Account"
			for _, id := range c.ids {
				text += " " + id + " and"
			}
			id := e.file(t, text)
			var offered []string
			if d := e.review(t, id).Doubts; len(d) == 1 && d[0].Guess != nil {
				offered = []string{d[0].Guess.ID}
				for _, o := range d[0].Others {
					offered = append(offered, o.ID)
				}
			}
			if got := e.held(t, id, "account"); got != c.held || !slices.Equal(offered, c.offer) {
				t.Errorf("held %q, offered %v", got, offered)
			}
		})
	}
}

func TestADoubtBetweenTheTwoWritingsOfOneAccountIsNoQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	doubt := func(others ...string) {
		offered := []any{}
		for _, o := range others {
			offered = append(offered, map[string]any{"value": o, "printed": o})
		}
		e.fake.set("doubts", []any{anID{"field": "account", "why": "Two numbers are printed", "printed": "", "others": offered}})
	}
	e.fake.set("account", idAnswer("12345678", testIBAN))
	doubt(testIBAN)
	e.status(t, e.file(t, "Account 12345678, or "+testIBAN), "ready")

	// The sort code is in both IBANs of the branch, so it settles nothing.
	e.fake.set("account", idAnswer("11-22-33"))
	doubt(sortIBAN, branchIBAN)
	e.status(t, e.file(t, "Branch 11-22-33, "+sortIBAN+" or "+branchIBAN), "needs_look")
}
