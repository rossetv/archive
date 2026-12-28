package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
)

const (
	spellRule  = "Spell out the currency in a note."
	signRule   = "Write amounts with the currency sign."
	signsRule  = "Write amounts with the sign, in titles."
	codeRule   = "Write amounts with the currency code."
	mergedRule = "Spell out the currency everywhere."
	longRule   = "Keep titles short."
	briefRule  = "Give each document a brief title."
	badCols    = "Things to read again next year."
)

// userMessage is what a request to the model asked about.
func userMessage(body []byte) string {
	var sent any
	_ = json.Unmarshal(body, &sent)
	var find func(any) string
	find = func(v any) string {
		switch v := v.(type) {
		case string:
			if strings.HasPrefix(v, `{"list"`) {
				return v
			}
		case []any:
			for _, x := range v {
				if s := find(x); s != "" {
					return s
				}
			}
		case map[string]any:
			for _, x := range v {
				if s := find(x); s != "" {
					return s
				}
			}
		}
		return ""
	}
	return find(sent)
}

// judge answers as a model would that knows which of these rules clash, which
// say the same and which can't work.
func judge(sent string) string {
	var m struct {
		List     string `json:"list"`
		Rule     string `json:"rule_to_check"`
		Position int    `json:"position"`
		Rules    any    `json:"rules"`
		MayAsk   *bool  `json:"may_ask"`
	}
	_ = json.Unmarshal([]byte(sent), &m)
	if m.MayAsk != nil {
		return `{"offer":"change","new_upper":"","new_lower":"` + codeRule + `","merged":"","note":"","question":"","answers":[]}`
	}
	verdict := `"verdict":"works","reason":"","rewrite":"","note":"","about_another":false`
	if strings.Contains(m.Rule, "remind") || strings.Contains(m.Rule, "Remind") || m.Rule == badCols || strings.Contains(m.Rule, "league") {
		verdict = `"verdict":"broken","reason":"Archive cannot do that.","rewrite":"","note":"","about_another":false`
	}
	var rules []struct {
		N    int    `json:"n"`
		Text string `json:"text"`
	}
	b, _ := json.Marshal(m.Rules)
	_ = json.Unmarshal(b, &rules)
	pairs := []string{}
	pair := func(other, kind, offer, newThere, merged string) {
		for _, r := range rules {
			if r.Text == other {
				pairs = append(pairs, fmt.Sprintf(`{"with":%d,"kind":%q,"quote_here":"","quote_there":"","reason":"An amount cannot follow both.",`+
					`"offer":%q,"new_here":"","new_there":%q,"merged":%q,"note":"","question":"","answers":[]}`, r.N, kind, offer, newThere, merged))
			}
		}
	}
	switch m.Rule {
	case spellRule:
		pair(signRule, "clash", "change", signsRule, "")
		pair(codeRule, "clash", "merge", "", mergedRule)
		pair(reminderRule, "clash", "merge", "", mergedRule)
	case signRule, signsRule:
		pair(codeRule, "clash", "merge", "", mergedRule+" Too.")
	case mergedRule:
		pair(signRule, "clash", "merge", "", mergedRule+" Again.")
	case longRule:
		pair(briefRule, "same", "merge", "", "Keep titles brief.")
	}
	return "{" + verdict + `,"pairs":[` + strings.Join(pairs, ",") + "]}"
}

// judging is an advice env with an AI set up whose model is judge, and the
// filing rules saved.
func judging(t *testing.T, rules ...string) *adviceEnv {
	t.Helper()
	e := newAdviceEnv(t)
	e.entered = make(chan struct{}, 1000)
	e.reply = judge
	e.useAI(t)
	e.putRules(t, 200, newRules(rules...)...)
	return e
}

func (e *adviceEnv) look() { e.set.advice.lookThrough(context.Background()) }

// save replaces the filing rules, keeping the ids of those that stay.
func (e *adviceEnv) save(t *testing.T, texts ...string) {
	t.Helper()
	stored := e.rules(t).Rules
	next := []api.FilingRule{}
	for _, text := range texts {
		r := api.FilingRule{Text: text}
		if i := slices.IndexFunc(stored, func(s api.FilingRule) bool { return s.Text == text }); i >= 0 {
			r = stored[i]
		}
		next = append(next, r)
	}
	e.putRules(t, 200, next...)
}

// needs is what Activity lists for Alex.
func (e *adviceEnv) needs(t *testing.T) []string {
	t.Helper()
	return needLines(readAs[api.ActivityResponse](t, e.settingsEnv, "/api/activity").RulesNeed)
}

func needLines(needs []api.RuleNeed) []string {
	out := []string{}
	for _, n := range needs {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %v %s", n.List, n.Numbers, n.Name)))
	}
	return out
}

func (e *adviceEnv) pairs(t *testing.T) []api.RulePair {
	t.Helper()
	return e.advice(t, "filing").Pairs
}

func pairBodyJSON(a, b string) string {
	body, _ := json.Marshal(api.RuleKeepBothRequest{Texts: [2]string{a, b}})
	return string(body)
}

func answerJSON(a, b, answer string) string {
	body, _ := json.Marshal(api.RuleAnswerRequest{Texts: [2]string{a, b}, Answer: answer})
	return string(body)
}

// ruleRows is the filing rules exactly as they are stored.
func (e *adviceEnv) ruleRows(t *testing.T) (out string) {
	t.Helper()
	if err := e.f.DB.R.QueryRow(`SELECT group_concat(id || ' ' || position || ' ' || text, char(10)) FROM
		(SELECT * FROM classification_rules ORDER BY id)`).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// eventually waits for the background to have made ok true.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never: " + what)
		}
	}
}

func TestARuleSavedIsCheckedWithNoPageOpen(t *testing.T) {
	e := judging(t)
	e.deps.RuleLookDelay = time.Millisecond
	e.serve(t)
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { e.set.CheckRules(ctx) })
	defer wg.Wait()
	defer stop()
	count := func() int { return readAs[api.MeResponse](t, e.settingsEnv, "/api/me").ActivityCount }
	before := count()
	e.save(t, spellRule, signRule)
	eventually(t, "the clash counted", func() bool { return count() == before+1 })
	got := e.pairs(t)
	if len(got) != 1 || got[0].Texts != [2]string{spellRule, signRule} {
		t.Errorf("pairs = %+v", got)
	}
	ids := e.rules(t).Rules
	if want := fmt.Sprintf("%d-%d", ids[0].ID, ids[1].ID); len(got) == 1 && got[0].ID != want {
		t.Errorf("id = %q, want %q", got[0].ID, want)
	}
}

func TestEveryRuleIsAskedAboutOnceAndNotAgainAtTheNextStart(t *testing.T) {
	e := judging(t, spellRule, longRule)
	e.seeAll(t)
	e.collectionRules(t, badCols)
	e.ok(t, 200, "POST", "/api/attributes", `{"name":"Team","kind":"text","rule":"Its place in the league."}`)
	e.look()
	e.look()
	calls := e.calls()
	e.serve(t)
	e.look()
	if e.calls() != calls {
		t.Errorf("calls = %d after a restart, want %d", e.calls(), calls)
	}
	// The two numbered rules, the attribute's and the collection's.
	if calls != 4 {
		t.Errorf("calls = %d, want 4", calls)
	}
}

func TestARuleCheckedByAPageAndTheBackgroundIsAskedOnce(t *testing.T) {
	e := judging(t, spellRule)
	release := e.hold()
	defer release()
	var wg sync.WaitGroup
	page := httptest.NewRecorder()
	req := e.f.as(e.f.Alex, "POST", "/api/rule-advice/check", strings.NewReader(ruleBody("filing", spellRule)))
	wg.Go(func() { e.h.ServeHTTP(page, req) })
	<-e.entered
	joined := make(chan struct{})
	wg.Go(func() { e.set.advice.lookThrough(joining{context.Background(), &sync.Once{}, joined}) })
	select {
	case <-joined:
	case <-e.entered:
		t.Fatal("the background asked the AI itself")
	}
	release()
	wg.Wait()
	if e.calls() != 1 || page.Code != http.StatusOK {
		t.Errorf("calls %d, page %d", e.calls(), page.Code)
	}
}

func TestBackgroundRuleChecksTakeNoneOfTheRequestsSlots(t *testing.T) {
	e := judging(t, "Zero.", "One.", "Two.", "Three.", "Four.")
	release := e.hold()
	defer release()
	var wg sync.WaitGroup
	wg.Go(e.look)
	<-e.entered
	for _, text := range []string{"One.", "Two.", "Three."} {
		answered := make(chan struct{})
		wg.Go(func() {
			defer close(answered)
			if rec := e.do(e.f.Alex, "POST", "/api/rule-advice/check", ruleBody("filing", text)); rec.Code != http.StatusOK {
				t.Errorf("%s: %d", text, rec.Code)
			}
		})
		select {
		case <-e.entered:
		case <-answered:
		}
	}
	e.ok(t, 429, "POST", "/api/rule-advice/check", ruleBody("filing", "Four."))
	release()
	wg.Wait()
}

func TestOnlyWhoMayChangeRulesHearsWhatNeedsThem(t *testing.T) {
	e := judging(t, spellRule, signRule, "Remind me to file it.")
	e.collectionRules(t, badCols)
	e.ok(t, 200, "POST", "/api/attributes", `{"name":"Team","kind":"text","rule":"Its place in the league."}`)
	e.look()

	// All that must not reach whoever may not change the rules.
	words := []string{spellRule, signRule, "Remind me", badCols, "cannot"}
	check := func(who string, user int64, want ...string) {
		t.Helper()
		var listed []string
		for _, path := range []string{"/api/activity", "/api/me", "/api/arrivals"} {
			rec := e.do(user, "GET", path, "")
			if rec.Code != http.StatusOK {
				if len(want) != 0 || rec.Code != http.StatusForbidden {
					t.Errorf("%s %s: %d %s", who, path, rec.Code, rec.Body)
				}
				continue
			}
			var out struct {
				Count     int            `json:"activity_count"`
				RulesNeed []api.RuleNeed `json:"rules_need"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if path == "/api/activity" {
				listed = needLines(out.RulesNeed)
				if !slices.Equal(listed, want) && len(listed)+len(want) > 0 {
					t.Errorf("%s: listed %q, want %q", who, listed, want)
				}
			} else if out.Count != len(want) {
				t.Errorf("%s %s: count %d, want %d", who, path, out.Count, len(want))
			}
			if len(want) == 0 {
				for _, w := range words {
					if strings.Contains(rec.Body.String(), w) {
						t.Errorf("%s %s holds %q", who, path, w)
					}
				}
			}
		}
	}
	// Alex manages settings and sees only some collections.
	check("partial sight", e.f.Alex, "filing [1 2]", "filing [3]", "attribute [] Team")
	check("no manage settings", e.f.Sam)
	e.seeAll(t)
	// The collection rule follows three fixed ones.
	check("admin", e.f.Alex, "filing [1 2]", "filing [3]", "collection [4]", "attribute [] Team")

	gid, err := e.f.Auth.CreateGroup(context.Background(), auth.Group{Name: "Settings only", Perms: authz.ManageSettings, AllCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.SetUserGroups(context.Background(), e.f.Sam, []int64{gid}); err != nil {
		t.Fatal(err)
	}
	check("without view", e.f.Sam)
}

func TestARuleInAClashIsOneLineUntilTheyAreKept(t *testing.T) {
	e := judging(t, spellRule, reminderRule, longRule, briefRule, "Remind me to file it.", "Remind me.")
	e.look()
	if got := e.needs(t); !slices.Equal(got, []string{"filing [1 2]", "filing [5]", "filing [6]"}) {
		t.Errorf("needs = %q", got)
	}
	e.ok(t, 200, "POST", "/api/rule-advice/keep-both", pairBodyJSON(reminderRule, spellRule))
	// Kept, the broken rule of the two has its own line; near-duplicates never hid one.
	if got := e.needs(t); !slices.Equal(got, []string{"filing [2]", "filing [5]", "filing [6]"}) {
		t.Errorf("needs = %q", got)
	}
}

func TestKeepingBothLastsWhileTheRulesKeepTheirWords(t *testing.T) {
	e := judging(t, spellRule, signRule)
	e.look()
	if a := e.check(t, "filing", signRule); a.Pairs == nil || len(*a.Pairs) != 1 {
		t.Errorf("a check of a rule in a pair answers pairs %v", a.Pairs)
	}
	stored := e.ruleRows(t)
	if got := e.ok(t, 200, "POST", "/api/rule-advice/keep-both", pairBodyJSON(signRule, spellRule)); !strings.Contains(got, `"kept":true`) {
		t.Errorf("answer = %s", got)
	}
	if e.ruleRows(t) != stored {
		t.Errorf("rules changed: %s", e.ruleRows(t))
	}
	e.save(t, signRule, spellRule)
	if got := e.needs(t); len(got) != 0 {
		t.Errorf("after a move: %q", got)
	}
	e.save(t, signRule+" Always.", spellRule)
	for _, path := range []string{"/api/rule-advice/keep-both", "/api/rule-advice/answer"} {
		e.ok(t, 404, "POST", path, answerJSON(spellRule, signRule, "The sign."))
	}
	if got := e.pairs(t); len(got) != 0 {
		t.Errorf("pairs = %+v", got)
	}
}

func questionJSON(answer, question string, again bool) string {
	body, _ := json.Marshal(api.RuleAnswerRequest{Texts: [2]string{spellRule, signRule}, Answer: answer, Question: question, Again: again})
	return string(body)
}

// secondQuestion answers for a model that asks once more.
func secondQuestion(string) string {
	return `{"offer":"ask","new_upper":"","new_lower":"","merged":"","note":"","question":"In titles too?","answers":["Yes","No"]}`
}

// asked is an env with one pair whose question waits.
func asked(t *testing.T) *adviceEnv {
	t.Helper()
	e := judging(t, spellRule, signRule)
	e.look()
	if _, err := e.f.DB.W.Exec(`UPDATE rule_pairs SET question = 'Which way?', answers = '["One","Two"]', merged = '',
		rewrite_a = '', rewrite_b = ''`); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAnAnswerAboutRulesIsStoredThoughItsAskerLeft(t *testing.T) {
	e := asked(t)
	stored := e.ruleRows(t)
	release := e.hold()
	defer release()
	for range len(e.entered) {
		<-e.entered
	}
	ctx, leave := context.WithCancel(context.Background())
	r := e.f.as(e.f.Alex, "POST", "/api/rule-advice/answer", strings.NewReader(answerJSON(spellRule, signRule, "The code.")))
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.h.ServeHTTP(httptest.NewRecorder(), r.WithContext(ctx))
	}()
	<-e.entered
	leave()
	release()
	<-done
	got := e.pairs(t)
	if len(got) != 1 || got[0].Said != "The code." || got[0].Rewrite != [2]string{"", codeRule} || got[0].Question != "" {
		t.Errorf("pairs = %+v", got)
	}
	if e.ruleRows(t) != stored {
		t.Errorf("rules changed: %s", e.ruleRows(t))
	}
	// Nothing is asked any more: a second answer is given what the first led to.
	calls := e.calls()
	again := e.ok(t, 200, "POST", "/api/rule-advice/answer", answerJSON(spellRule, signRule, "Another."))
	if !strings.Contains(again, `"pair":`) || !strings.Contains(again, codeRule) || strings.Contains(again, "Another.") || e.calls() != calls {
		t.Errorf("answer = %s, calls %d", again, e.calls()-calls)
	}
}

func TestAnAnswerToAQuestionThatNoLongerWaitsIsNotTaken(t *testing.T) {
	e := asked(t)
	e.reply = secondQuestion
	e.ok(t, 200, "POST", "/api/rule-advice/answer", questionJSON("The code.", "Which way?", false))
	calls := e.calls()
	for name, body := range map[string]string{
		"a lost response tried again": questionJSON("The code.", "Which way?", false),
		"a second person":             questionJSON("The sign.", "Which way?", false),
		"again, not to the first":     questionJSON("The sign.", "In titles too?", true),
	} {
		got := e.ok(t, 200, "POST", "/api/rule-advice/answer", body)
		if !strings.Contains(got, `"pair":`) || !strings.Contains(got, `"said":"The code."`) || e.calls() != calls {
			t.Errorf("%s: %s, calls %d", name, got, e.calls()-calls)
		}
	}
	e.ok(t, 200, "POST", "/api/rule-advice/answer", questionJSON("The sign.", "Which way?", true))
	if p := e.pairs(t); e.calls() != calls+1 || p[0].Said != "The sign." {
		t.Errorf("answering the first again: %+v, calls %d", p, e.calls()-calls)
	}
	e.reply = judge
	e.ok(t, 200, "POST", "/api/rule-advice/answer", questionJSON("Yes", "In titles too?", false))
	if p := e.pairs(t); p[0].Said != "Yes" || p[0].Question != "" {
		t.Errorf("answering the question that waits: %+v", p)
	}
}

func TestAnAnswerWhoseQuestionChangedWhileTheAIThoughtIsNotStored(t *testing.T) {
	e := asked(t)
	e.reply = func(string) string {
		if _, err := e.f.DB.W.Exec(`UPDATE rule_pairs SET question = 'Another way?'`); err != nil {
			t.Error(err)
		}
		return secondQuestion("")
	}
	got := e.ok(t, 200, "POST", "/api/rule-advice/answer", questionJSON("The code.", "Which way?", false))
	if p := e.pairs(t); !strings.Contains(got, "Another way?") || p[0].Said != "" || p[0].Question != "Another way?" {
		t.Errorf("answer = %s, pairs = %+v", got, p)
	}
}

func TestARuleAnswerThatCannotBeTakenSaysWhy(t *testing.T) {
	e := asked(t)
	for _, bad := range []string{"  ", strings.Repeat("a", 301)} {
		e.ok(t, 400, "POST", "/api/rule-advice/answer", answerJSON(spellRule, signRule, bad))
	}
	calls := e.calls()
	e.down = true
	got := e.ok(t, 200, "POST", "/api/rule-advice/answer", answerJSON(spellRule, signRule, "The code."))
	if !strings.Contains(got, `"failed":true`) || !strings.Contains(got, `"fault":"unreachable"`) || strings.Contains(got, "provider-raw-words") {
		t.Errorf("answer = %s", got)
	}
	if p := e.pairs(t); len(p) != 1 || p[0].Question != "Which way?" || e.calls() != calls+1 {
		t.Errorf("after a failure: %+v, calls %d", p, e.calls())
	}
	if _, err := e.f.DB.W.Exec(`DELETE FROM secrets`); err != nil {
		t.Fatal(err)
	}
	if got := e.ok(t, 409, "POST", "/api/rule-advice/answer", answerJSON(spellRule, signRule, "The code.")); !strings.Contains(got, `"not_ready":true`) {
		t.Errorf("answer = %s", got)
	}
}

func TestOnlyWhoMayChangeRulesMayKeepOrAnswer(t *testing.T) {
	e := asked(t)
	calls := e.calls()
	for _, path := range []string{"/api/rule-advice/keep-both", "/api/rule-advice/answer"} {
		rec := e.do(e.f.Sam, "POST", path, answerJSON(spellRule, signRule, "The code."))
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "currency") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if p := e.pairs(t); e.calls() != calls || p[0].Kept {
		t.Errorf("calls %d, kept %v", e.calls(), p[0].Kept)
	}
}

func (e *adviceEnv) attempts(t *testing.T) (n int) {
	t.Helper()
	if err := e.f.DB.R.QueryRow(`SELECT coalesce(sum(attempts), 0) FROM rule_advice`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBackgroundRuleChecksDoNotInsist(t *testing.T) {
	t.Run("no AI", func(t *testing.T) {
		e := newAdviceEnv(t)
		e.look()
		if e.calls() != 0 {
			t.Errorf("calls = %d", e.calls())
		}
	})
	t.Run("a refused key", func(t *testing.T) {
		e := judging(t, spellRule, signRule)
		e.refuse = http.StatusUnauthorized
		e.look()
		e.look()
		if e.calls() != 1 {
			t.Errorf("calls = %d, want 1", e.calls())
		}
	})
	t.Run("a provider that is down", func(t *testing.T) {
		e := judging(t, spellRule, signRule)
		e.down = true
		for range 8 {
			e.look()
		}
		if e.calls() != 8 || e.attempts(t) != 0 {
			t.Errorf("calls %d, counted %d", e.calls(), e.attempts(t))
		}
		e.down = false
		e.look()
		if e.calls() != 10 || len(e.pairs(t)) != 1 {
			t.Errorf("calls %d, pairs %+v", e.calls(), e.pairs(t))
		}
	})
	t.Run("an unusable answer", func(t *testing.T) {
		e := judging(t, spellRule, signRule)
		e.reply = func(string) string { return "nonsense" }
		e.look()
		e.look()
		if e.calls() != 2 || e.attempts(t) != 2 {
			t.Errorf("calls %d, counted %d", e.calls(), e.attempts(t))
		}
		e.deps.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
		e.serve(t)
		e.look()
		if e.calls() != 4 {
			t.Errorf("calls = %d once their time has come", e.calls())
		}
	})
	t.Run("no answer in time", func(t *testing.T) {
		e := judging(t, spellRule, signRule)
		release := e.hold()
		defer release()
		e.set.advice.timeout = 50 * time.Millisecond
		e.look()
		if e.calls() != 1 || e.attempts(t) != 1 {
			t.Fatalf("calls %d, counted %d", e.calls(), e.attempts(t))
		}
		e.look()
		e.look()
		if e.calls() != 2 {
			t.Errorf("calls = %d, want the other rule alone", e.calls())
		}
	})
}

func TestFindingTheAIWorkingAgainWakesTheRuleChecks(t *testing.T) {
	e := judging(t, spellRule)
	woken := func() bool {
		select {
		case <-e.set.advice.rules.wake:
			return true
		default:
			return false
		}
	}
	for path, body := range map[string]string{
		"/api/settings/ai/test": `{"provider":"anthropic"}`,
		"/api/settings/ai/try":  `{"step":"classify","provider":"anthropic","model":"model-a"}`,
	} {
		woken() // what the saves before this left
		e.refuse = http.StatusUnauthorized
		e.ok(t, 200, "POST", path, body)
		if woken() {
			t.Errorf("%s: woken by a failure", path)
		}
		e.refuse = 0
		if got := e.ok(t, 200, "POST", path, body); !strings.Contains(got, `"ok":true`) || !woken() {
			t.Errorf("%s: not woken: %s", path, got)
		}
	}
}

func TestAnotherModelStartsTheCountOfFailedRuleChecksAnew(t *testing.T) {
	e := judging(t, spellRule)
	e.reply = func(string) string { return "nonsense" }
	e.look()
	e.useAI(t)
	if e.attempts(t) != 1 {
		t.Fatalf("counted %d after the same model was saved", e.attempts(t))
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":{"provider":"anthropic","model":"model-a"},"classify":{"provider":"anthropic","model":"model-b"}}`)
	e.look()
	if e.calls() != 2 {
		t.Errorf("calls = %d, want 2", e.calls())
	}
}

func TestADefaultRulePutBackIsCheckedForClashes(t *testing.T) {
	e := judging(t, spellRule)
	e.look()
	e.save(t, spellRule, classify.Defaults()[0])
	e.look()
	if e.calls() != 2 {
		t.Errorf("calls = %d, want the default's one too", e.calls())
	}
}

func TestSettlingTwoOfThreeRulesHasTheThirdFoundAgain(t *testing.T) {
	for name, c := range map[string]struct {
		after []string
		want  []string
	}{
		"by new wording": {[]string{spellRule, signsRule, codeRule}, []string{"filing [1 3]", "filing [2 3]"}},
		"by a merge":     {[]string{mergedRule, signRule}, []string{"filing [1 2]"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := judging(t, spellRule, signRule, codeRule)
			e.look()
			if got := e.needs(t); len(got) != 3 {
				t.Fatalf("needs = %q", got)
			}
			e.save(t, c.after...)
			e.look()
			if got := e.needs(t); !slices.Equal(got, c.want) {
				t.Errorf("needs = %q, want %q", got, c.want)
			}
		})
	}
}

func TestABackgroundRuleCheckEndsWithTheBackground(t *testing.T) {
	e := judging(t, spellRule)
	release := e.hold()
	defer release()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.set.advice.lookThrough(ctx)
	}()
	<-e.entered
	stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the check outlived the background")
	}
	if a := e.advice(t, "filing").Advice[0]; !a.Due || a.Failed {
		t.Errorf("not left due: %+v", a)
	}
}

func TestAnAddedRuleIsCheckedForClashesAndOriginNever(t *testing.T) {
	e := judging(t, signRule)
	var sent []string
	e.reply = func(message string) string {
		sent = append(sent, message)
		return judge(message)
	}
	e.ok(t, 200, "PATCH", "/api/attributes/origin", `{"on":true,"name":"Paper or born digital"}`)
	e.ok(t, 200, "POST", "/api/attributes", `{"name":"Team","kind":"text","rule":"Its name."}`)
	e.ok(t, 200, "POST", "/api/rules/add", fmt.Sprintf(`{"text":%q,"version":%q}`, spellRule, e.rules(t).Version))
	e.look()
	if got := e.pairs(t); len(got) != 1 || got[0].Texts != [2]string{spellRule, signRule} {
		t.Errorf("pairs = %+v", got)
	}
	if len(sent) == 0 || strings.Contains(strings.Join(sent, "\n"), "born digital") {
		t.Errorf("sent = %v", sent)
	}
}
