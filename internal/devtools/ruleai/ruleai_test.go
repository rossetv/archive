package ruleai

import (
	"encoding/json"
	"regexp"
	"slices"
	"testing"
)

const (
	letters = "When one letter covers several people, name the first one it lists."
	spell   = "Spell out the currency in a note, such as 40 euros, and never use the sign there."
	money   = "Money: When a title or note mentions an amount, keep the currency symbol or code the document uses and its own number format. Never convert currencies, never add up totals the document does not print, and never guess a missing amount."
	titles  = "Titles: Give each document a short plain title a person would search for: what it is and who it is from."
	brief   = "Keep titles short and in plain words, so that they are easy to search for."
	remind  = "Remind me a week before a bill is due."
	noDue   = "Leave due dates out of everything."
	leave   = "Leave the currency out of notes."
	upCase  = "Write titles in capitals."
	noCase  = "Never use capitals."
)

type given struct {
	Verdict, Reason, Rewrite, Note string
	Pairs                          []pair
}

var byNumber = regexp.MustCompile(`(?i)\brules?\s*\d`)

// ask sends one message and reads the answer into out.
func ask(t *testing.T, message any, offer Offer, out any) {
	t.Helper()
	b, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := Answer(b, offer)
	if !ok {
		t.Fatalf("not answered: %s", b)
	}
	if byNumber.Match(raw) {
		t.Errorf("a rule named by its number: %s", raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatal(err)
	}
}

func numbered(rules []string) []map[string]any {
	out := make([]map[string]any, len(rules))
	for i, r := range rules {
		out[i] = map[string]any{"n": i + 1, "text": r}
	}
	return out
}

func checked(t *testing.T, offer Offer, rules []string, i int) (got given) {
	t.Helper()
	ask(t, map[string]any{"list": "filing", "rule_to_check": rules[i], "position": i + 1, "rules": numbered(rules)}, offer, &got)
	return got
}

// taken is rules once what a pair offers is accepted, and a merged rule in the
// place of the first of the two.
func taken(rules []string, i, j int, newI, newJ, merged string) []string {
	out := slices.Clone(rules)
	if merged != "" {
		out[min(i, j)] = merged
		return slices.Delete(out, max(i, j), max(i, j)+1)
	}
	if newI != "" {
		out[i] = newI
	}
	if newJ != "" {
		out[j] = newJ
	}
	return out
}

func TestTwoRulesThatCollideAreOfferedAWayThatEndsIt(t *testing.T) {
	for _, c := range []struct {
		name, a, b, kind     string
		offer, want          Offer
		rewritesA, rewritesB bool
	}{
		{"amounts, new wording", spell, money, "clash", Change, Change, true, true},
		{"amounts, one rule", spell, money, "clash", Merge, Merge, false, false},
		{"amounts, a question", spell, money, "clash", Ask, Ask, false, false},
		{"notes, spelled out", leave, spell, "clash", Change, Ask, false, false},
		{"notes, as printed", leave, money, "clash", Ask, Change, false, true},
		{"a reminder without its date", remind, noDue, "clash", Change, Merge, false, false},
		{"titles twice", brief, titles, "same", Ask, Merge, false, false},
		{"capitals", upCase, noCase, "clash", Merge, Change, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Whichever of the two is checked, and wherever each stands.
			for _, rules := range [][]string{{c.a, letters, c.b}, {c.b, letters, c.a}} {
				for _, i := range []int{0, 2} {
					j := 2 - i
					got := checked(t, c.offer, rules, i).Pairs
					if len(got) != 1 {
						t.Fatalf("checking %q: %+v", rules[i], got)
					}
					p := got[0]
					newA, newB := p.NewHere, p.NewThere
					if rules[i] != c.a {
						newA, newB = newB, newA
					}
					if p.With != j+1 || p.Kind != c.kind || p.Offer != c.want || p.Reason == "" ||
						(newA != "") != c.rewritesA || (newB != "") != c.rewritesB || (p.Merged != "") != (c.want == Merge) ||
						(p.Question != "" && len(p.Answers) == 2) != (c.want == Ask) {
						t.Errorf("checking %q: %+v", rules[i], p)
					}
					for _, q := range [][2]string{{p.QuoteHere, rules[i]}, {p.QuoteThere, rules[j]}} {
						if q[0] == "" || !holds(q[1], q[0]) {
							t.Errorf("%q is not quoted from %q", q[0], q[1])
						}
					}
					if c.want == Ask {
						continue
					}
					after := taken(rules, i, j, p.NewHere, p.NewThere, p.Merged)
					for k := range after {
						if left := checked(t, c.offer, after, k).Pairs; len(left) != 0 {
							t.Errorf("accepted, %q still collides: %+v", after[k], left)
						}
					}
				}
			}
		})
	}
}

func TestOneRuleCanCollideWithTwo(t *testing.T) {
	rules := []string{spell, money, leave}
	for i := range rules {
		if got := checked(t, Change, rules, i).Pairs; len(got) != 2 {
			t.Errorf("%q: %+v", rules[i], got)
		}
	}
	// New wording for the first two leaves the one still colliding with the third.
	p := checked(t, Change, rules, 0).Pairs[0]
	if left := checked(t, Change, taken(rules, 0, 1, p.NewHere, p.NewThere, ""), 2).Pairs; len(left) != 1 || left[0].With != 1 {
		t.Errorf("after the new wording: %+v", left)
	}
	// One rule in place of the first two still collides, and can still be settled.
	merged := checked(t, Merge, rules, 0).Pairs[0].Merged
	left := checked(t, Change, []string{merged, leave}, 1).Pairs
	if len(left) != 1 || left[0].NewThere == "" {
		t.Fatalf("after the merge: %+v", left)
	}
	if again := checked(t, Change, []string{left[0].NewThere, leave}, 1).Pairs; len(again) != 0 {
		t.Errorf("settled twice and still colliding: %+v", again)
	}
}

func TestAnAnswerIsFollowedWhicheverRuleIsUpper(t *testing.T) {
	for _, c := range []struct {
		name, other, answer  string
		mayAsk               bool
		want                 Offer
		newSpell, newAnother bool
	}{
		{"as printed", money, asDocument, true, Change, true, false},
		{"spelled out", money, spelledOut, true, Change, true, true},
		{"own words", money, "In words, please", true, Change, true, true},
		{"not sure", money, "I am not sure", true, Ask, false, false},
		{"still not sure", money, "I am not sure", false, Change, true, true},
		{"notes without", leave, noCurrency, true, Change, true, false},
		{"notes with", leave, spelledOut, true, Merge, false, false},
	} {
		for _, rules := range [][]string{{spell, c.other}, {c.other, spell}} {
			var got answered
			ask(t, map[string]any{"list": "filing", "rules": numbered(rules), "upper": 1, "lower": 2, "may_ask": c.mayAsk,
				"asked": []map[string]string{{"question": "first", "answer": "not sure"}, {"question": "last", "answer": c.answer}}}, Ask, &got)
			newSpell, newAnother := got.NewUpper, got.NewLower
			if rules[0] != spell {
				newSpell, newAnother = newAnother, newSpell
			}
			if got.Offer != c.want || (newSpell != "") != c.newSpell || (newAnother != "") != c.newAnother ||
				(got.Merged != "") != (c.want == Merge) || (got.Question != "" && len(got.Answers) == 2) != (c.want == Ask) {
				t.Errorf("%s, upper %q: %+v", c.name, rules[0], got)
			}
		}
	}
}

func TestARuleIsJudgedByItself(t *testing.T) {
	for _, c := range []struct {
		list, rule, verdict string
		rewrite             bool
	}{
		{"filing", remind, "broken", true},
		{"filing", letters, "works", false},
		{"filing", spell, "works", false},
		{"collection", "Things I should read again next year.", "broken", true},
	} {
		var got given
		var rules any = []string{c.rule}
		if c.list == "filing" {
			rules = numbered([]string{c.rule})
		}
		ask(t, map[string]any{"list": c.list, "rule_to_check": c.rule, "position": 1, "rules": rules}, Change, &got)
		if got.Verdict != c.verdict || (got.Rewrite != "") != c.rewrite || (got.Reason != "") != (c.verdict != "works") {
			t.Errorf("%s, %q: %+v", c.list, c.rule, got)
		}
	}
}

// A collection's rules have no pairs: the collision is told in the verdict.
func TestCollectionRulesThatSayTheOppositeFaultEachOther(t *testing.T) {
	var got struct {
		Verdict string
		About   bool `json:"about_another"`
	}
	ask(t, map[string]any{"list": "collection", "rule_to_check": upCase, "position": 1, "rules": []string{upCase, noCase}}, Change, &got)
	if got.Verdict != "improve" || !got.About {
		t.Errorf("%+v", got)
	}
}

func TestAnAttributesRuleIsJudgedByWhatItSays(t *testing.T) {
	for _, c := range []struct{ holds, rule, verdict string }{
		{"one name", "The team.", "improve"},
		{"one name", "The trip.", "improve"},
		{"one name", "The team or club a document is about", "improve"},
		{"one name", "All the teams and clubs the document names.", "broken"},
		{"several names", "All the teams and clubs the document names.", "works"},
		{"one name", "The club a letter or a fee comes from", "works"},
		{"one name", "The team the document is about, and its place in the league.", "broken"},
	} {
		var got given
		ask(t, map[string]any{"list": "attribute", "name": "Team", "what_goes_in_it": c.holds, "rule_to_check": c.rule}, Change, &got)
		if got.Verdict != c.verdict || (got.Rewrite != "") != (c.verdict != "works") {
			t.Errorf("%s, %q: %+v", c.holds, c.rule, got)
		}
	}
}

func TestWhatIsNotAboutRulesIsNotAnswered(t *testing.T) {
	for _, message := range []string{"REF-0001", `{"file_name":"a.pdf"}`} {
		if raw, ok := Answer([]byte(message), Change); ok {
			t.Errorf("%q: %s", message, raw)
		}
	}
}
