package ruleai

import (
	"regexp"
	"strings"
)

// settlement is how two rules may be settled, the first rule's wording first.
type settlement struct {
	Offer    Offer
	Rewrite  [2]string
	Merged   string
	Note     string
	Question string
	Answers  []string
}

// side is one of two rules that collide: the words that tell it, the longer quote
// to mark where the rule holds that too, and words with which it collides no more.
type side struct{ words, quote, unless string }

func (s side) is(rule string) bool {
	return holds(rule, s.words) && (s.unless == "" || !holds(rule, s.unless))
}

type collision struct {
	sides  [2]side
	kind   string
	reason string
	offer  func(rules [2]string, offer Offer) settlement
}

const (
	amountReason = "An amount in a note can’t follow both."

	amountQuestion = "How should a note give an amount?"
	spelledOut     = "With the currency spelled out"
	asDocument     = "The way the document writes it"
	noCurrency     = "Without the currency"
)

var (
	spellSide = side{words: "spell out the currency in a note", quote: "Spell out the currency in a note"}
	moneySide = side{words: "currency symbol or code the document uses",
		quote:  "keep the currency symbol or code the document uses and its own number format",
		unless: "when a title mentions"}
	leaveSide = side{words: "leave the currency out of notes", quote: "Leave the currency out of notes"}
	// However a rule asks for the currency in a note, it cannot also be left out.
	spelling = side{words: "spell out the currency", quote: "Spell out the currency in a note", unless: "in attributes"}
)

// titleOnly takes the notes out of what a rule asks about amounts.
var titleOnly = strings.NewReplacer("a title or note mentions", "a title mentions",
	"In a note, spell out the currency, such as 40 euros. In a title, keep", "When a title mentions an amount, keep")

var (
	capitalsRe   = regexp.MustCompile(`(?i)in capitals`)
	noCapitalsRe = regexp.MustCompile(`(?i)never use capitals`)
)

var collisions = []collision{
	{sides: [2]side{spellSide, moneySide}, kind: "clash", reason: amountReason, offer: amounts},
	{sides: [2]side{leaveSide, moneySide}, kind: "clash", reason: amountReason, offer: func(rules [2]string, _ Offer) settlement {
		return settlement{Offer: Change, Rewrite: [2]string{"", titleOnly.Replace(rules[1])},
			Note: "Titles then follow the document, and notes leave the currency out."}
	}},
	{sides: [2]side{leaveSide, spelling}, kind: "clash", reason: amountReason, offer: func([2]string, Offer) settlement {
		return settlement{Offer: Ask, Question: amountQuestion, Answers: []string{spelledOut, noCurrency}}
	}},
	{sides: [2]side{
		{words: "remind me a week before a bill is due", quote: "Remind me a week before a bill is due"},
		{words: "leave due dates out of everything", quote: "Leave due dates out of everything"},
	}, kind: "clash", reason: "A reminder needs the due date.", offer: func([2]string, Offer) settlement {
		return settlement{Offer: Merge, Merged: "When a bill has a due date, write it in the note, and leave it out of the title."}
	}},
	{sides: [2]side{
		{words: "keep titles short", quote: "Keep titles short and in plain words"},
		{words: "short plain title", quote: "Give each document a short plain title"},
	}, kind: "same", reason: "Both ask for the same thing, so one rule is enough.", offer: func(rules [2]string, _ Offer) settlement {
		return settlement{Offer: Merge, Merged: strings.Replace(rules[1], "a short plain title a person would search for",
			"a short title in plain words that a person would search for", 1)}
	}},
	{sides: [2]side{{words: "in capitals"}, {words: "never use capitals"}}, kind: "clash",
		reason: "One asks for capitals and the other forbids them.", offer: func(rules [2]string, _ Offer) settlement {
			return settlement{Offer: Change, Rewrite: [2]string{
				capitalsRe.ReplaceAllString(rules[0], "with a capital first letter"),
				noCapitalsRe.ReplaceAllString(rules[1], "Never write whole words as capital letters"),
			}}
		}},
}

// amounts settles the clash about amounts as offer says.
func amounts(rules [2]string, offer Offer) settlement {
	switch offer {
	case Merge:
		return settlement{Offer: Merge, Merged: "Money: In a note, spell out the currency, such as 40 euros. In a title, keep the currency symbol or code the document uses and its own number format. Never convert currencies, never add up totals the document does not print, and never guess a missing amount."}
	case Ask:
		return settlement{Offer: Ask, Question: amountQuestion, Answers: []string{spelledOut, asDocument}}
	}
	return settlement{Offer: Change,
		Rewrite: [2]string{"In a note, spell out the currency, such as 40 euros, whatever the document uses.", titleOnly.Replace(rules[1])},
		Note:    "Notes then spell out the currency, and titles follow the document."}
}

type pair struct {
	With       int      `json:"with"`
	Kind       string   `json:"kind"`
	QuoteHere  string   `json:"quote_here"`
	QuoteThere string   `json:"quote_there"`
	Reason     string   `json:"reason"`
	Offer      Offer    `json:"offer"`
	NewHere    string   `json:"new_here"`
	NewThere   string   `json:"new_there"`
	Merged     string   `json:"merged"`
	Note       string   `json:"note"`
	Question   string   `json:"question"`
	Answers    []string `json:"answers"`
}

func (c collision) quote(k int, rule string) string {
	if s := c.sides[k]; s.quote != "" && holds(rule, s.quote) {
		return s.quote
	}
	return c.sides[k].words
}

// pairs lists what rule, which is rules[i], makes with the others.
func pairs(rules []string, i int, rule string, offer Offer) []pair {
	out := []pair{}
	for j, other := range rules {
		if j == i {
			continue
		}
		for _, c := range collisions {
			here := 0 // which side the rule checked is
			if !c.sides[0].is(rule) || !c.sides[1].is(other) {
				here = 1
				if !c.sides[1].is(rule) || !c.sides[0].is(other) {
					continue
				}
			}
			there := 1 - here
			var both [2]string
			both[here], both[there] = rule, other
			s := c.offer(both, offer)
			out = append(out, pair{With: j + 1, Kind: c.kind, QuoteHere: c.quote(here, rule), QuoteThere: c.quote(there, other),
				Reason: c.reason, Offer: s.Offer, NewHere: s.Rewrite[here], NewThere: s.Rewrite[there],
				Merged: s.Merged, Note: s.Note, Question: s.Question, Answers: append([]string{}, s.Answers...)})
			break
		}
	}
	return out
}

type answered struct {
	Offer    Offer    `json:"offer"`
	NewUpper string   `json:"new_upper"`
	NewLower string   `json:"new_lower"`
	Merged   string   `json:"merged"`
	Note     string   `json:"note"`
	Question string   `json:"question"`
	Answers  []string `json:"answers"`
}

// settle follows the last answer to a question about two rules.
func settle(q request) answered {
	rules := texts(q.Rules)
	answer := q.Asked[len(q.Asked)-1].Answer
	at := func(n int) string {
		if n < 1 || n > len(rules) {
			return ""
		}
		return rules[n-1]
	}
	upper, lower := at(q.Upper), at(q.Lower)
	spellUpper := holds(upper, spelling.words)
	spell, other := upper, lower
	if !spellUpper {
		spell, other = lower, upper
	}
	// first is the rule that spells the currency out, second the other.
	var first, second, merged, note string
	switch {
	case q.MayAsk && holds(answer, "not sure"):
		return answered{Offer: Ask, Question: "Should a title give an amount the same way as a note?",
			Answers: []string{"The same way", "A title may differ"}}
	case holds(other, leaveSide.words) && answer == noCurrency:
		first, note = "Spell out the currency in attributes, such as 40 euros, and never use the sign there.", "Notes then leave the currency out."
	case holds(other, leaveSide.words):
		merged = spell
	case answer == asDocument:
		first, note = "In a note, write an amount the way the document writes it.", "Titles and notes then follow the document."
	default:
		s := amounts([2]string{spell, other}, Change)
		first, second, note = s.Rewrite[0], s.Rewrite[1], s.Note
	}
	out := answered{Offer: Change, NewUpper: first, NewLower: second, Merged: merged, Note: note, Answers: []string{}}
	if !spellUpper {
		out.NewUpper, out.NewLower = second, first
	}
	if merged != "" {
		out.Offer = Merge
	}
	return out
}
