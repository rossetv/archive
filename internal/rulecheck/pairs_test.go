package rulecheck

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
)

const (
	spell = "Money: Spell out the currency in a note."
	sign  = "Notes: Keep the currency sign the document uses."
	bare  = "Tidy: Leave the currency out of notes."

	spellTitle = "Money: Spell out the currency in a title."
	signTitle  = "Notes: Keep the currency sign the document uses in a title."
	oneRule    = "Money: Spell out the currency the document uses."

	cannotBoth = "An amount in a note can't follow both."
)

var both = []string{spell, sign, bare}

// clashing is a pair with the rule numbered with, offering new wording.
func clashing(with int, here, there string) rawPair {
	return rawPair{With: with, Kind: kindClash, Reason: cannotBoth, Offer: offerChange, NewHere: here, NewThere: there}
}

func asking(with int) rawPair {
	return rawPair{With: with, Kind: kindClash, Reason: cannotBoth, Offer: offerQuestion,
		Question: "How should an amount be written?", Answers: []string{"In words", "As printed"}}
}

func checkAt(t *testing.T, d *db.DB, c *ai.Client, rules []string, i int) Advice {
	t.Helper()
	a, err := Check(context.Background(), d, c, "m", Filing, rules, i)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func pairsOf(t *testing.T, d *db.DB, rules []string) []Pair {
	t.Helper()
	pairs, err := Pairs(context.Background(), d, rules)
	if err != nil {
		t.Fatal(err)
	}
	return pairs
}

func prune(t *testing.T, d *db.DB, rules []string) {
	t.Helper()
	if err := Prune(context.Background(), d, Filing, func(*sql.Tx) ([]string, error) { return rules, nil }); err != nil {
		t.Fatal(err)
	}
}

// save is what a save of the numbered list does to the advice.
func save(t *testing.T, d *db.DB, before, after []string) {
	t.Helper()
	if err := Added(context.Background(), d, before, after); err != nil {
		t.Fatal(err)
	}
	prune(t, d, after)
}

func advised(t *testing.T, d *db.DB, rules []string) []Advice {
	t.Helper()
	a, err := ForRules(context.Background(), d, Filing, rules)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAPairFoundFromEitherRuleIsHeldOnceAsFirstFound(t *testing.T) {
	d, p := open(t), &provider{answer: Judgement{Verdict: Works}, pairs: []rawPair{clashing(2, spellTitle, "")}}
	c := p.client(t)
	rules := []string{spell, sign}
	checkAt(t, d, c, rules, 0)
	p.pairs = []rawPair{clashing(1, signTitle, "")}
	checkAt(t, d, c, rules, 1)
	got := pairsOf(t, d, rules)
	if len(got) != 1 || got[0].Upper != 0 || got[0].Lower != 1 || got[0].Rewrite != [2]string{spellTitle, ""} {
		t.Fatalf("pairs = %+v", got)
	}
	if a := advised(t, d, []string{signTitle})[0]; a.Verdict != "" {
		t.Errorf("words never offered to anyone are vouched for: %+v", a)
	}
}

func TestAPairFollowsItsRulesWhenTheyMoveAndGoesWhenOneIsReworded(t *testing.T) {
	pair := clashing(2, spellTitle, signTitle)
	pair.QuoteHere, pair.QuoteThere = "spell out", "currency sign"
	d, p := open(t), &provider{answer: Judgement{Verdict: Works}, pairs: []rawPair{pair}}
	checkAt(t, d, p.client(t), []string{spell, sign}, 0)

	moved := []string{sign, "Another rule.", spell}
	got := pairsOf(t, d, moved)
	want := [2][2]string{{sign, spell}, {signTitle, spellTitle}}
	if len(got) != 1 || got[0].Upper != 0 || got[0].Lower != 2 || got[0].Texts != want[0] || got[0].Rewrite != want[1] ||
		got[0].Quotes != [2]string{"currency sign", "Spell out"} {
		t.Fatalf("moved = %+v", got)
	}
	prune(t, d, moved)
	if len(pairsOf(t, d, moved)) != 1 || advised(t, d, []string{signTitle})[0].Verdict != Works {
		t.Error("a move forgot the pair or what it offers")
	}
	for _, edited := range [][]string{{spell, sign + " Always."}, {spell}} {
		if got := pairsOf(t, d, edited); len(got) != 0 {
			t.Errorf("%q: %+v", edited, got)
		}
	}
	prune(t, d, []string{spell, sign + " Always."})
	if got := pairsOf(t, d, []string{spell, sign}); len(got) != 0 {
		t.Errorf("after a prune: %+v", got)
	}
}

func TestAKeptPairStaysKeptThroughAMoveAndAnotherCheck(t *testing.T) {
	d, p := open(t), &provider{answer: broken(), pairs: []rawPair{clashing(2, spellTitle, "")}}
	c := p.client(t)
	rules := []string{spell, sign}
	checkAt(t, d, c, rules, 0)
	kept, ok, err := KeepPair(context.Background(), d, rules, [2]string{" " + sign, spell})
	if err != nil || !ok || !kept.Kept || kept.Upper != 0 {
		t.Fatalf("keep = %+v, %v, %v", kept, ok, err)
	}
	if _, ok, err := KeepPair(context.Background(), d, rules, [2]string{spell, bare}); ok || err != nil {
		t.Errorf("two rules that are no pair: %v, %v", ok, err)
	}
	outdate(t, d)
	moved := []string{sign, spell}
	checkAt(t, d, c, moved, 0)
	if got := pairsOf(t, d, moved); len(got) != 1 || !got[0].Kept {
		t.Errorf("%+v", got)
	}
}

func TestAnAnswerIsCleanedOfWhatCannotBeShown(t *testing.T) {
	quoting := func(here, there string) rawPair {
		p := clashing(2, spellTitle, "")
		p.QuoteHere, p.QuoteThere = here, there
		return p
	}
	with := func(f func(*rawPair)) rawPair {
		p := clashing(2, spellTitle, "")
		p.Note = "Titles carry it."
		f(&p)
		return p
	}
	rules := []string{`Money: Spell out  the "currency" in a note.`, sign, bare}
	plain := Offer{Rewrite: [2]string{spellTitle, ""}}
	noted := Offer{Rewrite: plain.Rewrite, Note: "Titles carry it."}
	oneSpaced := `Money: Spell out the "currency" in a note.`
	quotesAsked := Offer{Question: whichOfTheTwo, Answers: []string{oneSpaced, sign}}
	long := strings.Repeat("word ", 100)
	for name, tc := range map[string]struct {
		raw  rawPair
		want Found // With 0 for a pair dropped
	}{
		"itself":          {with(func(p *rawPair) { p.With = 1 }), Found{}},
		"no such rule":    {with(func(p *rawPair) { p.With = 4 }), Found{}},
		"an unknown kind": {with(func(p *rawPair) { p.Kind = "near" }), Found{}},
		"quotes in the rule's own spelling": {quoting("SPELL out the “currency”", "Currency   sign"),
			Found{With: 1, Quotes: [2]string{`Spell out  the "currency"`, "currency sign"}, Reason: cannotBoth, Offer: plain}},
		"a quote of another rule": {quoting("a note", "out of notes"),
			Found{With: 2, Quotes: [2]string{"a note", "out of notes"}, Reason: cannotBoth, Offer: plain}},
		"a quote found nowhere": {quoting(long, "the symbol"),
			Found{With: 1, Quotes: [2]string{strings.TrimSpace(long[:maxQuoteRunes]), "the symbol"}, Reason: cannotBoth, Offer: plain}},
		"a reason and a note naming a rule": {with(func(p *rawPair) { p.Reason, p.Note = "Rules 1 and 2 clash.", "Then rule 2 applies." }),
			Found{With: 1, Quotes: [2]string{rules[0], sign}, Reason: clashReason, Offer: plain}},
		"new wording that changes nothing": {with(func(p *rawPair) { p.NewHere = " " + rules[0] + "\n" }),
			Found{With: 1, Quotes: [2]string{rules[0], sign}, Reason: cannotBoth, Offer: quotesAsked}},
		"new wording too long": {with(func(p *rawPair) { p.NewHere = strings.Repeat("a", maxRule+1) }),
			Found{With: 1, Quotes: [2]string{rules[0], sign}, Reason: cannotBoth, Offer: quotesAsked}},
		"new wording for both, one too long": {with(func(p *rawPair) { p.NewHere, p.NewThere = strings.Repeat("a", maxRule+1), signTitle }),
			Found{With: 1, Quotes: [2]string{rules[0], sign}, Reason: cannotBoth, Offer: quotesAsked}},
		"a question naming a rule": {with(func(p *rawPair) { p.Offer, p.Question = offerQuestion, "Should rule 2 win?" }),
			Found{With: 1, Quotes: [2]string{rules[0], sign}, Reason: cannotBoth, Offer: quotesAsked}},
		"a question with too many answers": {with(func(p *rawPair) {
			p.Offer, p.Question, p.Answers = offerQuestion, "Which?", []string{"a", " ", "b", "c", "d"}
		}), Found{With: 1, Quotes: [2]string{rules[0], sign}, Reason: cannotBoth,
			Offer: Offer{Question: "Which?", Answers: []string{"a", "b", "c"}}}},
		"the same words quoted from both": {with(func(p *rawPair) { p.Offer, p.QuoteHere, p.QuoteThere = "", "the symbol", "The symbol" }),
			Found{With: 1, Quotes: [2]string{"the symbol", "The symbol"}, Reason: cannotBoth, Offer: Offer{Question: whichOfTheTwo}}},
		"a question with one answer": {with(func(p *rawPair) { p.Offer, p.Question, p.Answers = offerQuestion, "Which?", []string{"a"} }),
			Found{With: 1, Quotes: [2]string{rules[0], sign}, Reason: cannotBoth, Offer: Offer{Question: "Which?", Answers: []string{oneSpaced, sign}}}},
		"new wording with its note": {with(func(*rawPair) {}), Found{With: 1, Quotes: [2]string{rules[0], sign}, Reason: cannotBoth, Offer: noted}},
		"the same without one rule": {with(func(p *rawPair) { p.Kind = kindSame }), Found{}},
		"the same, merged": {with(func(p *rawPair) { p.Kind, p.Merged, p.Note, p.Reason = kindSame, oneRule, "", "" }),
			Found{With: 1, Same: true, Quotes: [2]string{rules[0], sign}, Reason: sameReason, Offer: Offer{Merged: oneRule}}},
	} {
		got := cleanPairs([]rawPair{tc.raw}, rules, 0)
		var want []Found
		if tc.want.With != 0 {
			want = []Found{tc.want}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}

	many := []string{spell}
	var raw []rawPair
	// Every other rule of a full list, each named twice: the last is a clash that
	// must not be lost behind the others.
	for i := range 39 {
		many = append(many, strings.Repeat("x", i+1))
		raw = append(raw, clashing(i+2, spellTitle, ""), clashing(i+2, signTitle, ""))
	}
	if got := cleanPairs(raw, many, 0); len(got) != 39 || got[38].With != 39 || got[38].Rewrite[0] != spellTitle {
		t.Errorf("of many: %d pairs", len(got))
	}
}

func TestTwoRulesWithTheSameWordsPair(t *testing.T) {
	d, p := open(t), &provider{answer: Judgement{Verdict: Works}, pairs: []rawPair{{With: 3, Kind: kindSame, Merged: spell}}}
	rules := []string{spell, sign, spell}
	checkAt(t, d, p.client(t), rules, 0)
	if got := pairsOf(t, d, rules); len(got) != 1 || got[0].Upper != 0 || got[0].Lower != 2 {
		t.Fatalf("%+v", got)
	}
	prune(t, d, []string{spell, sign})
	if got := pairsOf(t, d, rules); len(got) != 0 {
		t.Errorf("one of the two left: %+v", got)
	}
}

func TestAnOfferTakenNeedsNoCheckUnlessAThirdRuleClashed(t *testing.T) {
	for name, tc := range map[string]struct {
		third, keep bool
		after       []string
		calls       int
	}{
		"both changed":                           {false, false, []string{spellTitle, signTitle}, 0},
		"merged":                                 {false, false, []string{oneRule}, 0},
		"both changed, a third clashed":          {true, false, []string{spellTitle, signTitle, bare}, 1},
		"merged, a third clashed":                {true, false, []string{oneRule, bare}, 1},
		"both changed, a kept third had clashed": {true, true, []string{spellTitle, signTitle, bare}, 1},
	} {
		pair := clashing(2, spellTitle, signTitle)
		if strings.HasPrefix(name, "merged") {
			pair.Offer, pair.Merged = offerMerge, oneRule
		}
		d, p := open(t), &provider{answer: Judgement{Verdict: Works}, pairs: []rawPair{pair}}
		c := p.client(t)
		before := []string{spell, sign}
		if tc.third {
			p.pairs = append(p.pairs, clashing(3, "Money: Put amounts in a title.", ""))
			before = both
		}
		checkAt(t, d, c, before, 0)
		if tc.keep {
			if _, ok, err := KeepPair(context.Background(), d, before, [2]string{spell, bare}); !ok || err != nil {
				t.Fatalf("%s: keep = %v, %v", name, ok, err)
			}
		}
		save(t, d, before, tc.after)

		var waiting []int
		for i, a := range advised(t, d, tc.after) {
			if a.Due && a.Text != bare {
				waiting = append(waiting, i)
			}
			if a.Text != bare && (a.Verdict != Works || a.Failed) {
				t.Errorf("%s: %+v", name, a)
			}
		}
		// Whatever the AI says of the rule itself now, the verdict stands.
		p.answer, p.pairs, p.calls = broken(), []rawPair{clashing(len(tc.after), spellTitle+" Always.", "")}, 0
		for _, i := range waiting {
			if a := checkAt(t, d, c, tc.after, i); a.Verdict != Works || a.Due || a.Failed {
				t.Errorf("%s: after the check %+v", name, a)
			}
		}
		if p.calls != tc.calls || len(pairsOf(t, d, tc.after)) != tc.calls {
			t.Errorf("%s: %d calls, pairs %+v", name, p.calls, pairsOf(t, d, tc.after))
		}
	}
}

// Each rule's own suggestion was written without the other's in view.
func TestTwoClashingRulesEachRewordedByItsOwnSuggestionAreComparedAgain(t *testing.T) {
	for name, offered := range map[string]rawPair{
		"a question was offered":       asking(2),
		"one side was offered wording": clashing(2, spellTitle, ""),
	} {
		d, p := open(t), &provider{answer: Judgement{Verdict: Improve, Reason: "Vague.", Rewrite: spellTitle}, pairs: []rawPair{offered}}
		c := p.client(t)
		before, after := []string{spell, sign}, []string{spellTitle, signTitle}
		checkAt(t, d, c, before, 0)
		p.answer.Rewrite, p.pairs = signTitle, nil
		checkAt(t, d, c, before, 1)
		save(t, d, before, after)

		p.pairs = []rawPair{asking(2)}
		if a := advised(t, d, after)[0]; !a.Wanted(time.Now()) {
			t.Fatalf("%s: not looked at again: %+v", name, a)
		}
		checkAt(t, d, c, after, 0)
		if got := pairsOf(t, d, after); len(got) != 1 {
			t.Errorf("%s: pairs = %+v", name, got)
		}
	}
}

func TestARuleAddedInTheWordsOfOneInTheListIsComparedWithIt(t *testing.T) {
	for name, tc := range map[string]struct {
		rule    string
		verdict Verdict
	}{
		"a rule that works":      {spell, Works},
		"a rule found wanting":   {spell, Improve},
		"a shipped rule, itself": {classify.Defaults()[0], Works},
	} {
		d, p := open(t), &provider{answer: Judgement{Verdict: tc.verdict, Reason: "Vague."}}
		c := p.client(t)
		before, after := []string{tc.rule}, []string{tc.rule, tc.rule}
		checkAt(t, d, c, before, 0)
		save(t, d, before, after)

		p.pairs = []rawPair{{With: 2, Kind: kindSame, Merged: oneRule}}
		if a := advised(t, d, after)[0]; !a.Wanted(time.Now()) {
			t.Fatalf("%s: not looked at: %+v", name, a)
		}
		checkAt(t, d, c, after, 0)
		if got := pairsOf(t, d, after); len(got) != 1 || !got[0].Same {
			t.Errorf("%s: pairs = %+v", name, got)
		}
		// A further save with both still there asks nothing.
		save(t, d, after, append(after, bare))
		if a := advised(t, d, after)[0]; a.Wanted(time.Now()) {
			t.Errorf("%s: asked again: %+v", name, a)
		}
	}
}

func TestADefaultPutBackBesideTheHouseholdsRulesIsLookedAtForClashes(t *testing.T) {
	shippedRule := classify.Defaults()[0]
	d, p := open(t), &provider{answer: broken(), pairs: []rawPair{clashing(1, "", spellTitle)}}
	c := p.client(t)
	save(t, d, nil, []string{shippedRule})
	if a := advised(t, d, []string{shippedRule})[0]; a.Due {
		t.Errorf("among shipped rules alone: %+v", a)
	}
	after := []string{spell, shippedRule}
	save(t, d, []string{spell}, after)
	if a := advised(t, d, after)[1]; !a.Due || a.Failed || a.Verdict != Works {
		t.Fatalf("waiting: %+v", a)
	}

	// An unusable answer leaves it waiting, and failed until its next try.
	p.reply = `{}`
	a, err := Check(context.Background(), d, c, "m", Filing, after, 1)
	if err == nil || a.Due || !a.Failed || a.Verdict != Works || a.Wanted(time.Now()) || !a.Wanted(time.Now().Add(61*time.Minute)) {
		t.Fatalf("after a failure: %+v, %v", a, err)
	}
	p.reply = ""
	if a := checkAt(t, d, c, after, 1); a.Due || a.Failed || a.Verdict != Works {
		t.Errorf("checked: %+v", a)
	}
	if got := pairsOf(t, d, after); len(got) != 1 || got[0].Rewrite != [2]string{spellTitle, ""} {
		t.Errorf("pairs = %+v", got)
	}
}

func TestAFailureOfTheRulesOwnIsTriedLaterAndLeftAfterFive(t *testing.T) {
	d, p := open(t), &provider{reply: `{}`}
	c := p.client(t)
	ctx := context.Background()
	fail := func() Advice {
		t.Helper()
		a, err := Check(ctx, d, c, "m", Filing, reminder, 0)
		if err == nil || ProviderTrouble(err) {
			t.Fatalf("err = %v", err)
		}
		return a
	}
	for n, wait := range []time.Duration{time.Hour, 4 * time.Hour, 12 * time.Hour, 24 * time.Hour} {
		a := fail()
		if a.Wanted(time.Now().Add(wait-time.Minute)) || !a.Wanted(time.Now().Add(wait+time.Minute)) {
			t.Errorf("try %d does not wait %v", n+1, wait)
		}
	}
	if a := fail(); a.Wanted(time.Now().Add(1000 * time.Hour)) {
		t.Errorf("a sixth try: %+v", a)
	}

	if err := Forgive(ctx, d); err != nil {
		t.Fatal(err)
	}
	if a := one(t, d, reminder[0]); !a.Wanted(time.Now()) {
		t.Errorf("forgiven: %+v", a)
	}
	fail()
	if err := d.Write(ctx, func(tx *sql.Tx) error { return Recheck(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	if a := one(t, d, reminder[0]); !a.Wanted(time.Now()) {
		t.Errorf("after a recheck: %+v", a)
	}
	if a := fail(); !a.Wanted(time.Now().Add(61 * time.Minute)) {
		t.Errorf("the count did not start anew: %+v", a)
	}
	fail()
	p.reply, p.answer = "", broken()
	check(t, d, c, reminder)
	var attempts, retryAt int
	if err := d.R.QueryRow(`SELECT attempts, retry_at FROM rule_advice WHERE verdict = 'broken'`).Scan(&attempts, &retryAt); err != nil || attempts+retryAt != 0 {
		t.Errorf("after a success: %d, %d, %v", attempts, retryAt, err)
	}
}

func TestACheckThatRanOutOfTimeCountsAgainstTheRule(t *testing.T) {
	d := open(t)
	release := make(chan struct{})
	p := &provider{during: func() { <-release }}
	c := p.client(t)
	t.Cleanup(func() { close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	a, err := Check(ctx, d, c, "m", Filing, reminder, 0)
	if !errors.Is(err, context.DeadlineExceeded) || ProviderTrouble(err) || a.Wanted(time.Now()) || !a.Wanted(time.Now().Add(61*time.Minute)) {
		t.Errorf("%+v, %v", a, err)
	}
}

func TestTheProvidersTroubleCountsNothingAgainstARule(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for name, status := range map[string]int{
		"a refused key": 401, "a refused model": 403, "no such model": 404,
		"rate limited": 429, "a server error": 500, "overloaded": 529, "not reached": 0,
	} {
		d, p := open(t), &provider{status: status}
		c := p.client(t)
		if status == 0 {
			c = ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL(gone.URL))
		}
		for range 6 {
			a, err := Check(context.Background(), d, c, "m", Filing, reminder, 0)
			if err == nil || !ProviderTrouble(err) || !a.Wanted(time.Now()) {
				t.Errorf("%s: %+v, %v", name, a, err)
				break
			}
		}
	}
	if !ProviderTrouble(&ai.Error{Kind: ai.Billing}) {
		t.Error("no credit counts against the rule")
	}
	d, p := open(t), &provider{status: 400}
	if _, err := Check(context.Background(), d, p.client(t), "m", Filing, reminder, 0); ProviderTrouble(err) {
		t.Errorf("a request refused as bad is the provider's trouble: %v", err)
	}
}

func TestAnAnswerLostAfterTheRequestWentIsPaidForAtMostFiveTimes(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(w http.ResponseWriter, call int)
		calls  int
	}{
		"hung up on before the headers": {func(http.ResponseWriter, int) { panic(http.ErrAbortHandler) }, 5},
		"cut off in the body":           {func(w http.ResponseWriter, _ int) { cutShort(w, 200) }, 5},
		"asked again, then an error": {func(w http.ResponseWriter, call int) {
			if call%2 == 1 {
				_, _ = io.WriteString(w, `{"stop_reason":"schema_enforcement_failed"}`)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		}, 10},
		// The provider said it had trouble, however little of the rest arrived.
		"an error cut off in the body": {func(w http.ResponseWriter, _ int) { cutShort(w, 500) }, 8},
	} {
		var calls atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			tc.answer(w, int(calls.Add(1)))
		}))
		d := open(t)
		c := ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL(s.URL))
		// Each look comes long after the wait that follows a failure.
		for range 8 {
			if one(t, d, reminder[0]).Wanted(time.Now().Add(1000 * time.Hour)) {
				_, _ = Check(context.Background(), d, c, "m", Filing, reminder, 0)
			}
		}
		if got := int(calls.Load()); got != tc.calls {
			t.Errorf("%s: %d calls, want %d", name, got, tc.calls)
		}
		s.Close()
	}
}

// cutShort answers with status and less of a body than it promised.
func cutShort(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Length", "100")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{`)
	_ = http.NewResponseController(w).Flush()
	panic(http.ErrAbortHandler)
}

// reply is an answer to what a household answered.
func reply(offer, upper, lower, question string) string {
	b, _ := json.Marshal(map[string]any{"offer": offer, "new_upper": upper, "new_lower": lower, "merged": "", "note": "",
		"question": question, "answers": []string{"Yes", "No"}}) // strings: cannot fail
	return string(b)
}

func TestAnAnsweredQuestionLeadsToAnOfferOrOneMoreQuestion(t *testing.T) {
	ctx := context.Background()
	d, p := open(t), &provider{answer: Judgement{Verdict: Works}, pairs: []rawPair{asking(2)}}
	c := p.client(t)
	rules := []string{spell, sign}
	checkAt(t, d, c, rules, 0)
	first := Question{"How should an amount be written?", []string{"In words", "As printed"}}
	texts := [2]string{spell, sign}
	answer := func(rules []string, text string, again bool) (Pair, error) {
		return Answer(ctx, d, c, "m", rules, texts, text, again)
	}

	p.reply = reply(offerQuestion, "", "", "In titles too?")
	got, err := answer(rules, "In words", false)
	if err != nil || got.Question != "In titles too?" || got.Said != "In words" || got.First == nil || !reflect.DeepEqual(*got.First, first) ||
		!slices.Equal(got.Answers, []string{"Yes", "No"}) {
		t.Fatalf("one more question: %+v, %v", got, err)
	}
	asked := got

	p.reply = reply(offerQuestion, "", "", "And in notes?")
	if _, err := answer(rules, "Yes", false); err == nil {
		t.Error("a second question was taken")
	}
	p.reply, p.status = "", 500
	if _, err := answer(rules, "Yes", false); err == nil {
		t.Error("no failure")
	}
	p.status = 0
	if now := pairsOf(t, d, rules); !reflect.DeepEqual(now, []Pair{asked}) {
		t.Errorf("a failure changed the pair: %+v", now)
	}

	// Moved, so that the upper rule's new wording is the other one's.
	moved := []string{sign, spell}
	p.reply = reply(offerChange, signTitle, spellTitle, "")
	got, err = answer(moved, "Yes", false)
	if err != nil || got.Question != "" || len(got.Answers) != 0 || got.Said != "Yes" || got.Rewrite != [2]string{signTitle, spellTitle} {
		t.Fatalf("offer: %+v, %v", got, err)
	}
	if a := advised(t, d, []string{signTitle, spellTitle}); a[0].Verdict != Works || a[1].Verdict != Works {
		t.Errorf("what is offered is not vouched for: %+v", a)
	}
	if _, err := answer(moved, "No", false); !errors.Is(err, ErrNotAsked) {
		t.Errorf("an answer to nothing: %v", err)
	}

	p.reply = reply(offerQuestion, "", "", "In titles too?")
	got, err = answer(rules, "As printed", true)
	if err != nil || got.Question != "In titles too?" || got.Said != "As printed" || got.Rewrite != [2]string{} {
		t.Fatalf("answered again: %+v, %v", got, err)
	}
	_, message := sentTo(t, p)
	var sent struct {
		Upper, Lower int
		Asked        []exchange
		MayAsk       bool `json:"may_ask"`
	}
	if err := json.Unmarshal([]byte(message), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Upper != 1 || sent.Lower != 2 || !sent.MayAsk || !slices.Equal(sent.Asked, []exchange{{first.Question, "As printed"}}) {
		t.Errorf("sent %+v", sent)
	}

	if _, err := Answer(ctx, d, nil, "m", rules, texts, "No", false); !errors.Is(err, ErrNotReady) {
		t.Errorf("without a client: %v", err)
	}
	if _, err := answer([]string{spell, bare}, "No", false); !errors.Is(err, ErrNoPair) {
		t.Errorf("a reworded rule: %v", err)
	}
}

func TestAnExceptionClashesOnlyWhileItStandsBelowTheBroaderRule(t *testing.T) {
	const (
		titles    = "Write titles in English."
		school    = "Letters from the school keep their own language in the title."
		excepting = "Write titles in English, except letters from the school."
	)
	above, below := []string{school, titles}, []string{titles, school}
	for name, found := range map[string]struct {
		checked int // of above
		pair    rawPair
	}{
		"the exception checked":    {0, rawPair{With: 2, Kind: "exception_here", Offer: offerChange, NewThere: excepting}},
		"the broader rule checked": {1, rawPair{With: 1, Kind: "exception_there", Offer: offerChange, NewHere: excepting}},
	} {
		d, p := open(t), &provider{answer: Judgement{Verdict: Works}, pairs: []rawPair{found.pair}}
		ctx, texts := context.Background(), [2]string{titles, school}
		checkAt(t, d, p.client(t), above, found.checked)
		if got := pairsOf(t, d, above); len(got) != 0 {
			t.Errorf("%s: shown above: %+v", name, got)
		}
		if _, ok, err := KeepPair(ctx, d, above, texts); ok || err != nil {
			t.Errorf("%s: kept while it is no clash: %v, %v", name, ok, err)
		}
		if _, err := Answer(ctx, d, nil, "m", above, texts, "Both", false); !errors.Is(err, ErrNoPair) {
			t.Errorf("%s: answered while it is no clash: %v", name, err)
		}

		save(t, d, above, below)
		got := pairsOf(t, d, below)
		if len(got) != 1 || got[0].Same || got[0].Kept || got[0].Texts != texts || got[0].Rewrite != [2]string{excepting, ""} {
			t.Fatalf("%s: below = %+v", name, got)
		}
		if _, ok, err := KeepPair(ctx, d, below, texts); !ok || err != nil {
			t.Fatalf("%s: keep = %v, %v", name, ok, err)
		}
		save(t, d, below, above)
		if got := pairsOf(t, d, above); len(got) != 0 {
			t.Errorf("%s: still shown above: %+v", name, got)
		}
		save(t, d, above, below)
		if got := pairsOf(t, d, below); len(got) != 1 || !got[0].Kept {
			t.Errorf("%s: after both moves: %+v", name, got)
		}
		if p.calls != 1 {
			t.Errorf("%s: %d requests", name, p.calls)
		}
	}
}

func TestALaterExceptionReplacesAPlainClashAndKeepsWhatWasSaid(t *testing.T) {
	const (
		titles    = "Write titles in English."
		school    = "Letters from the school keep their own language in the title."
		excepting = "Write titles in English, except letters from the school."
	)
	above, below := []string{school, titles}, []string{titles, school}
	texts := [2]string{titles, school}
	for name, said := range map[string]string{"nothing": "", "kept": "kept", "answered": "answered"} {
		d, p := open(t), &provider{answer: Judgement{Verdict: Works}, pairs: []rawPair{asking(1)}}
		c := p.client(t)
		ctx := context.Background()
		checkAt(t, d, c, below, 1) // a plain clash, from the particular rule
		switch said {
		case "kept":
			if _, ok, err := KeepPair(ctx, d, below, texts); !ok || err != nil {
				t.Fatalf("keep = %v, %v", ok, err)
			}
		case "answered":
			p.reply = reply(offerChange, "", "Letters from the school keep their title.", "")
			if _, err := Answer(ctx, d, c, "m", below, texts, "As printed", false); err != nil {
				t.Fatal(err)
			}
			p.reply = ""
		}
		p.pairs = []rawPair{{With: 1, Kind: "exception_here", Offer: offerChange, NewThere: excepting}}
		outdate(t, d)
		checkAt(t, d, c, below, 1)

		if got := pairsOf(t, d, above); len(got) != 0 {
			t.Errorf("%s: shown with the particular rule above: %+v", name, got)
		}
		got := pairsOf(t, d, below)
		if len(got) != 1 || got[0].Kept != (said == "kept") {
			t.Fatalf("%s: below = %+v", name, got)
		}
		vouched := advised(t, d, []string{excepting})[0].Verdict == Works
		if said == "answered" {
			if got[0].Said != "As printed" || got[0].Rewrite[1] == "" || got[0].Rewrite[0] != "" || vouched {
				t.Errorf("%s: %+v, vouched %v", name, got[0], vouched)
			}
		} else if got[0].Question != "" || got[0].Rewrite != [2]string{excepting, ""} || !vouched {
			t.Errorf("%s: %+v, vouched %v", name, got[0], vouched)
		}
	}
}
