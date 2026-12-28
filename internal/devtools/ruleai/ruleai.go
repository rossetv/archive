// Package ruleai is the development stand-in's judge of rules: it answers what
// Archive asks an AI about them, by the words the rules hold.
package ruleai

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Offer is how the clash about amounts is to be settled.
type Offer string

// The offers: new wording, one rule in place of both, or a question.
const (
	Change Offer = "change"
	Merge  Offer = "merge"
	Ask    Offer = "ask"
)

// request is what either question about rules holds.
type request struct {
	List     string          `json:"list"`
	Rule     *string         `json:"rule_to_check"`
	Position int             `json:"position"`
	Rules    json.RawMessage `json:"rules"`
	Name     string          `json:"name"`
	Holds    string          `json:"what_goes_in_it"`
	// An answer to a question about two rules.
	Upper  int `json:"upper"`
	Lower  int `json:"lower"`
	Asked  []struct{ Answer string }
	MayAsk bool `json:"may_ask"`
}

type verdict struct {
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
	Rewrite string `json:"rewrite"`
	Note    string `json:"note"`
}

// Answer answers one request about rules, and reports false for anything else.
func Answer(message []byte, offer Offer) ([]byte, bool) {
	var q request
	if json.Unmarshal(message, &q) != nil {
		return nil, false
	}
	var out any
	switch {
	case q.Rule != nil:
		out = check(q, offer)
	case len(q.Asked) > 0:
		out = settle(q)
	default:
		return nil, false
	}
	b, _ := json.Marshal(out) // strings and numbers: cannot fail
	return b, true
}

// texts reads the rules of a request, which the numbered list gives with their
// numbers and a collection's as they are.
func texts(raw json.RawMessage) []string {
	var plain []string
	if json.Unmarshal(raw, &plain) == nil {
		return plain
	}
	var numbered []struct{ Text string }
	_ = json.Unmarshal(raw, &numbered)
	plain = nil
	for _, r := range numbered {
		plain = append(plain, r.Text)
	}
	return plain
}

func check(q request, offer Offer) any {
	rule, rules := *q.Rule, texts(q.Rules)
	if q.List == "attribute" {
		return struct {
			verdict
			AboutAnother bool `json:"about_another"`
		}{judgeAttribute(q.Name, q.Holds, rule), false}
	}
	collection := q.List == "collection"
	v := judge(rule, collection)
	if !collection {
		i := q.Position - 1
		if i < 0 || i >= len(rules) || rules[i] != rule {
			i = slices.Index(rules, rule)
		}
		return struct {
			verdict
			Pairs []pair `json:"pairs"`
		}{v, pairs(rules, i, rule, offer)}
	}
	about := false
	if other := slices.IndexFunc(rules, func(r string) bool { return holds(r, "never use capitals") }); holds(rule, "in capitals") && other >= 0 {
		v, about = verdict{Verdict: "improve", Reason: "Another rule says the opposite: “" + rules[other] + "”"}, true
	}
	return struct {
		verdict
		AboutAnother bool `json:"about_another"`
	}{v, about}
}

func holds(rule, words string) bool {
	return strings.Contains(strings.ToLower(rule), strings.ToLower(words))
}

var (
	remindRe    = regexp.MustCompile(`(?i)remind|e-?mail me|notify`)
	deleteRe    = regexp.MustCompile(`(?i)delete|duplicate`)
	addedRe     = regexp.MustCompile(`(?i)scanned|last week`)
	importantRe = regexp.MustCompile(`(?i)important|stuff`)
	allOfRe     = regexp.MustCompile(`(?i)\ball (of )?the\b`)
)

func judge(rule string, collection bool) verdict {
	switch {
	case collection && holds(rule, "read again"):
		return verdict{Verdict: "broken", Reason: "The AI sees only the document, so it can’t know what you mean to read again.",
			Rewrite: "Guides, manuals and instructions for things at home."}
	case !collection && holds(rule, "remind me a week before a bill is due"):
		return verdict{Verdict: "broken", Reason: "Archive can file a bill, but it can’t send you a reminder.",
			Rewrite: "When a bill has a due date, write “Due” and that date in the note, and add the tag “to pay”.",
			Note:    "Choose the tag “to pay” in the Library to see them all."}
	case remindRe.MatchString(rule):
		v := verdict{Verdict: "broken", Reason: "Archive can’t send reminders. A rule can only fill in a document’s details: its title, date, sender, type, people, tags and note."}
		if !collection {
			v.Rewrite = "Bills: When a bill shows a due date, write it in the note, such as “Due 14 March 2026”."
			v.Note = "You could then search for “due”."
		}
		return v
	case deleteRe.MatchString(rule):
		return verdict{Verdict: "broken", Reason: "Archive can’t delete or compare documents while it files one. Each document is read on its own."}
	case collection && addedRe.MatchString(rule):
		return verdict{Verdict: "broken", Reason: "The AI doesn’t see when a document was added, only what is printed on it.", Rewrite: "Documents dated in the last seven days"}
	case holds(rule, "identifier") && !holds(rule, "note"):
		return verdict{Verdict: "improve", Reason: "It doesn’t say where identifiers go, so they may end up in titles, which are better free of numbers.",
			Rewrite: "Identifiers: Put the main identifiers in the note, never in the title or tags, each with a label, such as “Reg 12-D-3456, Policy 998877”. Copy them exactly as printed.",
			Note:    "Notes are searchable, so you will find a document by any of them."}
	case importantRe.MatchString(rule):
		return verdict{Verdict: "improve", Reason: "“Important” means something different for every document, so the AI has to guess. Say which papers you mean.",
			Rewrite: "Passports, birth and marriage certificates, wills, and property deeds"}
	}
	return verdict{Verdict: "works"}
}

// vagueRules are the attribute rules that "Could be better", by why and what for.
var vagueRules = map[string][2]string{
	"the team.": {"It doesn’t say which team, so the AI may also pick a company’s support team or a football club in the news.",
		"The sports team or school club the document is about, such as Under-12s or Chess club. Leave it empty for anything else."},
	"the trip.": {"It doesn’t say what counts as a trip, so the AI may also pick a bus fare or a drive to work.",
		"The holiday or journey the document is for, such as Lisbon in May or Ski week. Leave it empty for anything else."},
}

// judgeAttribute judges the rule of an attribute that holds what holding says.
func judgeAttribute(name, holding, rule string) verdict {
	low := strings.ToLower(strings.TrimSpace(rule))
	if low == "the team or club a document is about" {
		low = "the team."
	}
	if v, ok := vagueRules[low]; ok {
		return verdict{Verdict: "improve", Reason: v[0], Rewrite: v[1]}
	}
	if holds(rule, "place in the league") {
		return verdict{Verdict: "broken", Reason: "The AI sees only the document, so it can’t look up a league table.",
			Rewrite: "The team the document is about, by its short everyday name."}
	}
	if strings.HasPrefix(holding, "one name") && allOfRe.MatchString(rule) {
		return verdict{Verdict: "broken",
			Reason:  "It asks for several names, but this attribute holds one name from a list. Ask for the main one. To hold several, make a new attribute for them.",
			Rewrite: "The one " + strings.ToLower(name) + " the document is mainly about. Leave it empty for anything else."}
	}
	return verdict{Verdict: "works"}
}
