package rulecheck

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
)

// provider is a fake AI server: it answers every request with answer, or fails
// while down, and keeps what it was sent. pairs go with the answer on a numbered
// rule; reply, where set, is sent as the whole answer instead, and status in
// place of any.
type provider struct {
	answer Judgement
	pairs  []rawPair
	reply  string
	status int
	down   bool
	calls  int
	sent   string
	during func()
}

func (p *provider) client(t *testing.T, opts ...ai.Option) *ai.Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.calls, p.sent = p.calls+1, string(b)
		if p.during != nil {
			p.during()
		}
		if p.down {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if p.status != 0 {
			w.WriteHeader(p.status)
			return
		}
		answer, _ := json.Marshal(struct {
			Judgement
			Pairs []rawPair `json:"pairs"`
		}{p.answer, p.pairs})
		if p.reply != "" {
			answer = []byte(p.reply)
		}
		text, _ := json.Marshal(string(answer))
		_, _ = io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":`+string(text)+`}]}`)
	}))
	t.Cleanup(s.Close)
	return ai.New(ai.Anthropic, "test-key-not-real", append(opts, ai.WithBaseURL(s.URL))...)
}

func open(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

var reminder = []string{"Bills: Remind me a week before a bill is due."}

const suggested = "Bills: Write the due date in the note."

func broken() Judgement {
	return Judgement{Verdict: Broken, Reason: "Archive can’t send reminders.", Rewrite: suggested, Note: "Search for due."}
}

func check(t *testing.T, d *db.DB, c *ai.Client, rules []string) Advice {
	t.Helper()
	return checkIn(t, d, c, Filing, rules)
}

func checkIn(t *testing.T, d *db.DB, c *ai.Client, list List, rules []string) Advice {
	t.Helper()
	a, err := Check(context.Background(), d, c, "m", list, rules, 0)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func one(t *testing.T, d *db.DB, text string) Advice {
	t.Helper()
	a, err := ForRules(context.Background(), d, Filing, []string{text})
	if err != nil {
		t.Fatal(err)
	}
	return a[0]
}

// outdate stands for a release that changed what filing can do.
func outdate(t *testing.T, d *db.DB) {
	t.Helper()
	if _, err := d.W.Exec(`UPDATE rule_advice SET abilities = abilities - 1, tried = tried - 1`); err != nil {
		t.Fatal(err)
	}
}

func TestACheckIsStoredAndVouchesForItsSuggestion(t *testing.T) {
	d, p := open(t), &provider{answer: broken()}
	c := p.client(t)
	if a := one(t, d, reminder[0]); !a.Due || a.Verdict != "" {
		t.Fatalf("unchecked rule: %+v", a)
	}
	check(t, d, c, reminder)
	want := Advice{Text: reminder[0], Judgement: broken()}
	if a := one(t, d, "  "+reminder[0]+" "); a != want {
		t.Errorf("stored = %+v", a)
	}
	if a := one(t, d, suggested); a.Verdict != Works || a.Due {
		t.Errorf("suggestion = %+v", a)
	}
	check(t, d, c, reminder)
	check(t, d, c, []string{suggested})
	if p.calls != 1 {
		t.Errorf("calls = %d, want 1", p.calls)
	}
}

func TestASuggestionNeverReplacesACheckOfItsOwnWords(t *testing.T) {
	d, p := open(t), &provider{answer: Judgement{Verdict: Improve, Reason: "Vague."}}
	c := p.client(t)
	check(t, d, c, []string{suggested})
	p.answer = broken()
	check(t, d, c, reminder)
	if a := one(t, d, suggested); a.Verdict != Improve {
		t.Errorf("own verdict lost: %+v", a)
	}
}

func TestASuggestionThatIsAnotherRuleIsNotVouched(t *testing.T) {
	d, p := open(t), &provider{answer: broken()}
	check(t, d, p.client(t), []string{reminder[0], " " + suggested})
	if a := one(t, d, suggested); a.Verdict != "" || !a.Due {
		t.Errorf("a rule never judged: %+v", a)
	}
}

func TestAFailedCheckOfTheWordsDoesNotBlockVouching(t *testing.T) {
	d, p := open(t), &provider{down: true}
	c := p.client(t)
	if _, err := Check(context.Background(), d, c, "m", Filing, []string{suggested}, 0); err == nil {
		t.Fatal("no failure")
	}
	p.down, p.answer = false, broken()
	check(t, d, c, reminder)
	if a := one(t, d, suggested); a.Verdict != Works || a.Due || a.Failed {
		t.Errorf("suggestion = %+v", a)
	}
}

func TestAShippedRuleWorksWithoutAsking(t *testing.T) {
	d := open(t)
	// A library seeded before the People rule was reworded still holds this.
	rules := append(append(classify.Defaults(), classify.AttributeRules()...), "People: The person is the individual the document is mainly about or issued to, such as the policy holder, "+
		"the patient or the employee. Reuse an existing person when the name matches. Leave it empty for documents about a household or a company, or when no one is named.")
	for i := range rules {
		a, err := Check(context.Background(), d, nil, "m", Filing, rules, i)
		if err != nil || a.Verdict != Works || a.Due {
			t.Errorf("shipped %d: %+v, %v", i, a, err)
		}
	}
}

func TestWithoutAClientTheRuleStaysDue(t *testing.T) {
	d := open(t)
	a, err := Check(context.Background(), d, nil, "m", Filing, reminder, 0)
	if !errors.Is(err, ErrNotReady) || !a.Due || a.Failed {
		t.Fatalf("%+v, %v", a, err)
	}
	if a := one(t, d, reminder[0]); !a.Due {
		t.Errorf("no longer due: %+v", a)
	}
}

func TestAFailedCheckIsNotDueAgainAndCanBeAskedFor(t *testing.T) {
	d, p := open(t), &provider{down: true}
	c := p.client(t)
	a, err := Check(context.Background(), d, c, "m", Filing, reminder, 0)
	if err == nil || !a.Failed || a.Due || a.Verdict != "" {
		t.Fatalf("%+v, %v", a, err)
	}
	p.down, p.answer = false, broken()
	if a := check(t, d, c, reminder); a.Failed || a.Verdict != Broken {
		t.Errorf("tried again: %+v", a)
	}
}

func TestAnUnsentCheckStaysDue(t *testing.T) {
	d := open(t)
	// Nothing listens there: a port that a closed server gives back can be another test's a moment later.
	c := ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL("http://127.0.0.1:1"))
	a, err := Check(context.Background(), d, c, "m", Filing, reminder, 0)
	if err == nil || !a.Failed || !a.Due {
		t.Fatalf("%+v, %v", a, err)
	}
	if a := one(t, d, reminder[0]); !a.Due || a.Failed {
		t.Errorf("not left untried: %+v", a)
	}
}

func TestAnOldVerdictStaysUntilANewOneArrives(t *testing.T) {
	d, p := open(t), &provider{answer: broken()}
	c := p.client(t)
	check(t, d, c, reminder)
	if kept, err := Keep(context.Background(), d, Filing, reminder[0]); err != nil || !kept {
		t.Fatalf("keep = %v, %v", kept, err)
	}
	outdate(t, d)
	if a := one(t, d, reminder[0]); !a.Due || a.Verdict != Broken || !a.Kept {
		t.Fatalf("after abilities changed: %+v", a)
	}
	p.down = true
	a, err := Check(context.Background(), d, c, "m", Filing, reminder, 0)
	if err == nil || a.Due || !a.Failed || a.Verdict != Broken || !a.Kept || a.Rewrite != suggested {
		t.Fatalf("after a failed check: %+v, %v", a, err)
	}
	p.down = false
	if a := check(t, d, c, reminder); !a.Kept || a.Failed {
		t.Errorf("the same verdict again: %+v", a)
	}
}

func TestANewReleaseDropsAKeepOnlyWhereTheVerdictCallsForIt(t *testing.T) {
	works := Judgement{Verdict: Works}
	warning := Judgement{Verdict: Improve, Reason: "Vague."}
	for name, tc := range map[string]struct {
		was   Judgement
		then  []Judgement // one for each release that follows
		keeps bool
	}{
		"a warning that now cannot work":     {warning, []Judgement{broken()}, false},
		"a rule that works and later cannot": {broken(), []Judgement{works, broken()}, false},
		"a can't work that is now a warning": {broken(), []Judgement{warning}, true},
	} {
		d, p := open(t), &provider{answer: tc.was}
		c := p.client(t)
		check(t, d, c, reminder)
		if kept, err := Keep(context.Background(), d, Filing, reminder[0]); err != nil || !kept {
			t.Fatalf("%s: keep = %v, %v", name, kept, err)
		}
		var a Advice
		for _, j := range tc.then {
			outdate(t, d)
			p.answer = j
			a = check(t, d, c, reminder)
		}
		if a.Kept != tc.keeps || a.Verdict != tc.then[len(tc.then)-1].Verdict {
			t.Errorf("%s: %+v", name, a)
		}
	}
}

func TestAVerdictAboutAnotherRuleIsDueWhenTheListChanges(t *testing.T) {
	clash := broken()
	clash.AboutAnother = true
	d, p := open(t), &provider{answer: clash}
	c := p.client(t)
	other := "Other: the rule it collides with."
	was := []string{reminder[0], other}
	changed := []string{reminder[0], "Other: put right."}
	at := func(rules []string) Advice {
		t.Helper()
		a, err := ForRules(context.Background(), d, Collection, rules)
		if err != nil {
			t.Fatal(err)
		}
		return a[slices.Index(rules, reminder[0])]
	}
	checkIn(t, d, c, Collection, was)
	if a := at(was); a.Due || a.Failed {
		t.Fatalf("unchanged list: %+v", a)
	}
	for name, rules := range map[string][]string{"edited": changed, "removed": reminder, "reordered": {other, reminder[0]}} {
		if a := at(rules); !a.Due || a.Verdict != Broken {
			t.Errorf("%s: %+v", name, a)
		}
	}

	p.down = true
	if _, err := Check(context.Background(), d, c, "m", Collection, changed, 0); err == nil {
		t.Fatal("no failure")
	}
	if a := at(changed); a.Due || !a.Failed || a.Verdict != Broken {
		t.Errorf("after a failed recheck: %+v", a)
	}
	if a := at(reminder); !a.Due {
		t.Errorf("after a further change: %+v", a)
	}
	if a := at(was); a.Due || a.Failed {
		t.Errorf("the list it was judged in again: %+v", a)
	}

	if _, err := Keep(context.Background(), d, Collection, reminder[0]); err != nil {
		t.Fatal(err)
	}
	if a := at(reminder); a.Due || a.Failed {
		t.Errorf("a kept rule: %+v", a)
	}
}

func TestAVerdictOfARuleByItselfStandsWhenTheListChanges(t *testing.T) {
	d, p := open(t), &provider{answer: broken()}
	check(t, d, p.client(t), []string{reminder[0], "Another rule."})
	if a := one(t, d, reminder[0]); a.Due || a.Failed {
		t.Errorf("%+v", a)
	}
}

func TestKeepMineSaidDuringARecheckStands(t *testing.T) {
	clash := broken()
	clash.AboutAnother = true
	for name, tc := range map[string]struct {
		answer Judgement
		kept   bool
	}{
		"still a warning": {clash, true},
		"it works now":    {Judgement{Verdict: Works}, false},
	} {
		d, p := open(t), &provider{answer: clash}
		c := p.client(t)
		checkIn(t, d, c, Collection, []string{reminder[0], "The other rule."})
		p.answer = tc.answer
		p.during = func() {
			if kept, err := Keep(context.Background(), d, Collection, reminder[0]); err != nil || !kept {
				t.Errorf("keep = %v, %v", kept, err)
			}
		}
		if a := checkIn(t, d, c, Collection, []string{reminder[0], "The other rule, edited."}); a.Kept != tc.kept || a.Verdict != tc.answer.Verdict {
			t.Errorf("%s: %+v", name, a)
		}
	}
}

func TestKeepMineDoesNotCoverAWorseVerdict(t *testing.T) {
	d, p := open(t), &provider{answer: Judgement{Verdict: Improve, Reason: "Vague.", AboutAnother: true}}
	c := p.client(t)
	checkIn(t, d, c, Collection, []string{reminder[0], "The other rule."})
	p.answer = broken()
	p.during = func() {
		if kept, err := Keep(context.Background(), d, Collection, reminder[0]); err != nil || !kept {
			t.Errorf("keep = %v, %v", kept, err)
		}
	}
	if a := checkIn(t, d, c, Collection, []string{reminder[0], "The other rule, edited."}); a.Kept || a.Verdict != Broken {
		t.Errorf("%+v", a)
	}
}

func TestACancelledCheckLeavesTheRuleDue(t *testing.T) {
	d := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &provider{during: cancel, down: true}
	if _, err := Check(ctx, d, p.client(t), "m", Filing, reminder, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if a := one(t, d, reminder[0]); !a.Due {
		t.Errorf("no longer due: %+v", a)
	}
}

// thenCancel cancels once an answer has been read to its end.
type thenCancel struct{ cancel context.CancelFunc }

func (c thenCancel) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.Body = cancelBody{resp.Body, c.cancel}
	}
	return resp, err
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func TestAnAnswerThatArrivedIsKeptThoughCancelled(t *testing.T) {
	d, p := open(t), &provider{answer: broken()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := p.client(t, ai.WithHTTPClient(&http.Client{Transport: thenCancel{cancel}}))
	if a, err := Check(ctx, d, c, "m", Filing, reminder, 0); err != nil || a.Verdict != Broken {
		t.Errorf("%+v, %v", a, err)
	}
}

func TestNoWriteIsHeldWhileTheProviderThinks(t *testing.T) {
	d := open(t)
	p := &provider{answer: broken()}
	p.during = func() {
		if _, err := d.W.Exec(`DELETE FROM rule_advice`); err != nil {
			t.Error(err)
		}
	}
	c := p.client(t)
	// The fake writes on the only writer connection, so a held write would hang
	// the call until this deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Check(ctx, d, c, "m", Filing, reminder, 0); err != nil {
		t.Fatal(err)
	}
}

func TestPruneKeepsCurrentRulesAndTheirSuggestions(t *testing.T) {
	d, p := open(t), &provider{answer: broken()}
	c := p.client(t)
	check(t, d, c, reminder)
	p.answer = Judgement{Verdict: Works}
	check(t, d, c, []string{"A rule since removed"})
	if _, err := Check(context.Background(), d, c, "m", Collection, []string{"Passports"}, 0); err != nil {
		t.Fatal(err)
	}
	current := func(*sql.Tx) ([]string, error) { return reminder, nil }
	if err := Prune(context.Background(), d, Filing, current); err != nil {
		t.Fatal(err)
	}
	var filing, collection int
	if err := d.R.QueryRow(`SELECT count(*) FILTER (WHERE list = 'filing'), count(*) FILTER (WHERE list = 'collection')
		FROM rule_advice`).Scan(&filing, &collection); err != nil {
		t.Fatal(err)
	}
	if filing != 2 || collection != 1 || one(t, d, suggested).Verdict != Works {
		t.Errorf("filing %d, collection %d", filing, collection)
	}
}

func TestJudgeSendsTheRuleAndItsListAsContent(t *testing.T) {
	p := &provider{answer: Judgement{Verdict: Works}}
	if _, _, err := Judge(context.Background(), p.client(t), "m", attributes.Ready(), Filing, []string{"first rule", "second rule"}, 1); err != nil {
		t.Fatal(err)
	}
	var req struct {
		Messages []struct{ Content []struct{ Text string } }
	}
	var user struct {
		Rule  string     `json:"rule_to_check"`
		Rules []numbered `json:"rules"`
	}
	if err := json.Unmarshal([]byte(p.sent), &req); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(req.Messages[0].Content[0].Text), &user); err != nil {
		t.Fatal(err)
	}
	if user.Rule != "second rule" || !slices.Equal(user.Rules, []numbered{{1, "first rule"}, {2, "second rule"}}) {
		t.Errorf("sent %+v", user)
	}
}

func TestJudgeOffersOnlyWhatASaveWouldTake(t *testing.T) {
	long := strings.Repeat("é", 501) // 501 characters, 1002 bytes
	for name, tc := range map[string]struct {
		list    List
		verdict Verdict
		rewrite string
		want    string
	}{
		"line breaks become spaces":        {Filing, Broken, " Note the\r\n due date. ", "Note the due date."},
		"long in bytes, filing":            {Filing, Improve, long, long},
		"long in bytes, collection":        {Collection, Improve, long, ""},
		"too long in characters":           {Filing, Improve, strings.Repeat("a", 1001), ""},
		"the rule itself":                  {Filing, Improve, " the rule\n", ""},
		"a rule that works needs no other": {Filing, Works, "Another", ""},
	} {
		p := &provider{answer: Judgement{Verdict: tc.verdict, Reason: "Why.", Rewrite: tc.rewrite, Note: "Note."}}
		j, _, err := Judge(context.Background(), p.client(t), "m", nil, tc.list, []string{"the rule"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if j.Rewrite != tc.want || (j.Note != "") != (tc.want != "") || (j.Reason != "") != (tc.verdict != Works) {
			t.Errorf("%s: %+v", name, j)
		}
	}
}

func TestJudgeBoundsAndRefusesAnswers(t *testing.T) {
	p := &provider{answer: Judgement{Verdict: Improve, Reason: "One\u202e\n" + strings.Repeat("word ", 200)}}
	c := p.client(t)
	j, _, err := Judge(context.Background(), c, "m", nil, Filing, reminder, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(j.Reason)); n > maxReasonRunes || !strings.HasPrefix(j.Reason, "One word") || !strings.HasSuffix(j.Reason, "word…") {
		t.Errorf("reason of %d: %q", n, j.Reason)
	}
	for name, answer := range map[string]Judgement{
		"an unknown verdict": {Verdict: "fine", Reason: "Why."},
		"no reason":          {Verdict: Broken, Reason: " \n "},
	} {
		p.answer = answer
		if _, _, err := Judge(context.Background(), c, "m", nil, Filing, reminder, 0); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}

// A change to what filing can do must have every rule checked again.
func TestAbilitiesFollowWhatFilingCanDo(t *testing.T) {
	instructions, rules := classify.StaticPrompt([]string{"a rule"})
	document := classify.DocumentPrompt(classify.Input{
		Filename: "scan.pdf", Pages: []classify.Page{{Number: 1, Text: "text"}}, Now: time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC),
		Taxonomy:   classify.Taxonomy{People: []classify.Name{{Name: "Alex Example", Uses: 1}}},
		Candidates: []collections.Candidate{{RuleID: 1, Text: "bills"}},
	})
	all := attributes.Ready()
	for i := range all {
		all[i].Enabled = true
	}
	texts := []string{
		system(Filing, all),
		system(Collection, all),
		system(Attribute, all), answering(all),
		instructions, rules, document, string(classify.Schema), string(classify.Form(all)),
	}
	got := fmt.Sprintf("%d %x", Abilities, sha256.Sum256([]byte(strings.Join(texts, "\x00"))))
	const pinned = "6 95b080fd7c7bbbddf45d61aa3bef500d7fc2a54d111843730d4ada0e153b3efe"
	if got != pinned {
		t.Errorf("raise Abilities if what filing can do changed, then pin %q", got)
	}
}
