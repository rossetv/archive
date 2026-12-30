package web

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/rulecheck"
)

const (
	reminderRule = "Bills: Remind me a week before a bill is due."
	aiRule       = "Seed catalogues"
)

// adviceEnv is a settings area whose AI judges every rule broken. It can be
// made to fail, or to hold each call until release is closed.
type adviceEnv struct {
	*settingsEnv
	mu      sync.Mutex
	sent    []string
	down    bool
	refuse  int  // the status every call is answered with, when not 0
	clash   bool // the verdict is about another rule
	rewrite string
	release chan struct{}
	entered chan struct{}
	stop    context.CancelFunc
	set     *Settings
	// reply, where set, answers for the model: to what it was sent, with what.
	reply func(sent string) string
}

func newAdviceEnv(t *testing.T) *adviceEnv {
	t.Helper()
	e := &adviceEnv{settingsEnv: newSettingsEnv(t), entered: make(chan struct{}, 16), rewrite: "Bills: Note the due date."}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"model-a"}]}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		e.sent = append(e.sent, string(body))
		down, refuse, clash, release, rewrite := e.down, e.refuse, e.clash, e.release, e.rewrite
		reply := e.reply
		e.mu.Unlock()
		e.entered <- struct{}{}
		if release != nil {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if refuse != 0 {
			w.WriteHeader(refuse)
			_, _ = w.Write([]byte(`{"error":{"message":"provider-raw-words"}}`))
			return
		}
		if down {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"provider-raw-words"}}`))
			return
		}
		said := `{"verdict":"broken","reason":"Archive cannot send reminders.","rewrite":` + strconv.Quote(rewrite) + `,"note":"","about_another":` + strconv.FormatBool(clash) + `}`
		if reply != nil {
			said = reply(userMessage(body))
		}
		text, _ := json.Marshal(said)
		_, _ = io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":`+string(text)+`}]}`)
	}))
	t.Cleanup(srv.Close)
	stopping, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	e.stop = stop
	e.deps.Stopping = stopping
	e.deps.NewAI = func(p ai.Provider, k string) *ai.Client { return ai.New(p, k, ai.WithBaseURL(srv.URL)) }
	e.serve(t)
	e.putRules(t, 200, newRules(reminderRule)...)
	return e
}

// serve builds the settings anew, as a start does, beside the pages that count
// what waits for a person.
func (e *adviceEnv) serve(t *testing.T) {
	t.Helper()
	d, _, _, _ := newTestDocs(e.f, t.TempDir())
	areas := d.Areas()
	areas.Session = SessionArea(SessionDeps{AuthDeps: AuthDeps{Auth: e.f.Auth, Settings: e.f.Settings},
		ActivityCount: func(context.Context, authz.Principal) (int, error) { return 0, nil }})
	e.set = NewSettings(e.deps)
	areas.Settings = e.set.Area()
	e.h = newSweepServer(e.f, Routes(areas))
}

func (e *adviceEnv) useAI(t *testing.T) {
	t.Helper()
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-one","read":{"provider":"anthropic","model":"model-a"},"classify":{"provider":"anthropic","model":"model-a"}}`)
}

func (e *adviceEnv) calls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.sent)
}

func (e *adviceEnv) hold() (release func()) {
	ch := make(chan struct{})
	e.mu.Lock()
	e.release = ch
	e.mu.Unlock()
	return sync.OnceFunc(func() { close(ch) })
}

func ruleBody(list, text string) string {
	b, _ := json.Marshal(api.RuleAdviceRequest{List: list, Text: text})
	return string(b)
}

func (e *adviceEnv) check(t *testing.T, list, text string) api.RuleAdvice {
	t.Helper()
	var a api.RuleAdvice
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", "/api/rule-advice/check", ruleBody(list, text))), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func (e *adviceEnv) advice(t *testing.T, list string) api.RuleAdviceResponse {
	t.Helper()
	return readAs[api.RuleAdviceResponse](t, e.settingsEnv, "/api/rule-advice?list="+url.QueryEscape(list))
}

// collectionRules stores one plain-language rule among fixed ones.
func (e *adviceEnv) collectionRules(t *testing.T, plain ...string) {
	t.Helper()
	ctx := context.Background()
	if err := e.f.DB.Write(ctx, func(tx *sql.Tx) error {
		rows := [][2]string{{collections.ReceivedAt, "inbox@example.com"}, {collections.Sender, "*@school.example"}, {collections.BroughtBy, "987654"}}
		for _, p := range plain {
			rows = append(rows, [2]string{collections.AI, p})
		}
		for i, r := range rows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (?, ?, ?, ?)`, i, r[0], r[1], e.f.AlexCol); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRuleAdviceIsOnly(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.collectionRules(t, aiRule)
	routes := func(list, text string) [][3]string {
		return [][3]string{
			{"GET", "/api/rule-advice?list=" + list, ""},
			{"POST", "/api/rule-advice/check", ruleBody(list, text)},
			{"POST", "/api/rule-advice/keep", ruleBody(list, text)},
		}
	}
	refused := func(who string, user int64, list, stored string) {
		t.Helper()
		there, not := routes(list, stored), routes(list, "No such rule")
		for i, c := range there {
			got := e.do(user, c[0], c[1], c[2])
			other := e.do(user, not[i][0], not[i][1], not[i][2])
			if got.Code != http.StatusForbidden || got.Body.String() != other.Body.String() {
				t.Errorf("%s: %s %s %s: %d %s", who, c[0], c[1], list, got.Code, got.Body)
			}
		}
	}
	refused("no manage settings", e.f.Sam, "filing", reminderRule)
	refused("no manage settings", e.f.Sam, "collection", aiRule)
	// Alex manages settings and may read the collection rules, but does not see every collection.
	e.ok(t, 200, "GET", "/api/collection-rules", "")
	refused("partial sight", e.f.Alex, "collection", aiRule)
	if e.calls() != 0 {
		t.Errorf("calls = %d after refusals", e.calls())
	}
	e.seeAll(t)
	for _, c := range routes("collection", aiRule) {
		e.ok(t, 200, c[0], c[1], c[2])
	}
	for _, c := range routes("recipes", aiRule) {
		e.ok(t, 400, c[0], c[1], c[2])
	}
}

func TestRuleAdviceNeverSendsFixedRules(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.seeAll(t)
	e.collectionRules(t, aiRule)
	if got := e.advice(t, "collection").Advice; len(got) != 1 || got[0].Text != aiRule {
		t.Fatalf("advice = %+v", got)
	}
	for _, fixed := range []string{"inbox@example.com", "*@school.example", "987654"} {
		e.ok(t, 404, "POST", "/api/rule-advice/check", ruleBody("collection", fixed))
	}
	e.check(t, "collection", aiRule)
	if e.calls() != 1 {
		t.Fatalf("calls = %d", e.calls())
	}
	for _, private := range []string{"inbox@", "school.example", "987654"} {
		if strings.Contains(e.sent[0], private) {
			t.Errorf("sent %q to the provider", private)
		}
	}
}

func TestRuleAdviceIsNotAskedForTwiceAndCanBeKept(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	if got := e.advice(t, "filing"); !got.Ready || len(got.Advice) != 1 || !got.Advice[0].Due {
		t.Fatalf("unchecked: %+v", got)
	}
	want := api.RuleAdvice{Text: reminderRule, Verdict: "broken", Reason: "Archive cannot send reminders.", Rewrite: "Bills: Note the due date."}
	for range 2 {
		got := e.check(t, "filing", "  "+reminderRule+" ")
		if got.Pairs == nil || len(*got.Pairs) != 0 {
			t.Errorf("pairs = %v, want an empty list", got.Pairs)
		}
		if got.Pairs = nil; got != want {
			t.Fatalf("check = %+v", got)
		}
	}
	if e.calls() != 1 {
		t.Errorf("calls = %d, want 1", e.calls())
	}
	e.ok(t, 200, "POST", "/api/rule-advice/keep", ruleBody("filing", reminderRule))
	want.Kept = true
	if got := e.advice(t, "filing").Advice; len(got) != 1 || got[0] != want {
		t.Errorf("after keep: %+v", got)
	}
	e.ok(t, 404, "POST", "/api/rule-advice/keep", ruleBody("filing", "No such rule"))
}

// joining tells when a second request starts to wait for a running check.
type joining struct {
	context.Context
	once   *sync.Once
	joined chan struct{}
}

func (j joining) Done() <-chan struct{} {
	pc := make([]uintptr, 8)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	for {
		f, more := frames.Next()
		if !strings.HasPrefix(f.Function, "context.") {
			if strings.HasSuffix(f.Function, "(*ruleAdvice).join") {
				j.once.Do(func() { close(j.joined) })
			}
			break
		}
		if !more {
			break
		}
	}
	return j.Context.Done()
}

func TestRuleAdviceSharesOneCallBetweenTwoChecks(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	release := e.hold()
	defer release()
	answers := make(chan string, 2)
	req := func() *http.Request {
		return e.f.as(e.f.Alex, "POST", "/api/rule-advice/check", strings.NewReader(ruleBody("filing", reminderRule)))
	}
	serve := func(r *http.Request) {
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		answers <- rec.Body.String()
	}
	go serve(req())
	<-e.entered
	joined := make(chan struct{})
	second := req()
	go serve(second.WithContext(joining{second.Context(), &sync.Once{}, joined}))
	select {
	case <-joined:
	case <-e.entered:
		t.Fatal("the second request asked the AI itself")
	case a := <-answers:
		t.Fatalf("an answer before the AI gave one: %s", a)
	}
	release()
	first, other := <-answers, <-answers
	if first != other || !strings.Contains(first, `"verdict":"broken"`) || e.calls() != 1 {
		t.Errorf("calls %d, answers %s and %s", e.calls(), first, other)
	}
}

func TestRuleAdviceWaiterTakesTheFailureItWaitedFor(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.down = true
	release := e.hold()
	defer release()
	answers := make(chan string, 2)
	req := func() *http.Request {
		return e.f.as(e.f.Alex, "POST", "/api/rule-advice/check", strings.NewReader(ruleBody("filing", reminderRule)))
	}
	serve := func(r *http.Request) {
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		answers <- rec.Body.String()
	}
	go serve(req())
	<-e.entered
	e.putRules(t, 200, newRules(reminderRule, "The other rule.")...)
	joined := make(chan struct{})
	second := req()
	go serve(second.WithContext(joining{second.Context(), &sync.Once{}, joined}))
	<-joined
	release()
	first, other := <-answers, <-answers
	if first != other || !strings.Contains(first, `"failed":true`) || e.calls() != 1 {
		t.Errorf("calls %d, answers %s and %s", e.calls(), first, other)
	}
	// Try again, pressed once the check has ended.
	if e.check(t, "filing", reminderRule); e.calls() != 2 {
		t.Errorf("calls = %d, want 2", e.calls())
	}
}

func TestRuleAdviceWaiterAsksWhenTheCheckItWaitedForNeverLeft(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	newAI := e.deps.NewAI
	building, joined := make(chan struct{}), make(chan struct{})
	var once sync.Once
	// The first check builds a client that cannot connect, and not before the second waits for it.
	e.deps.NewAI = func(p ai.Provider, k string) *ai.Client {
		first := false
		once.Do(func() { first = true })
		if !first {
			return newAI(p, k)
		}
		close(building)
		<-joined
		// Nothing listens there: a port that a closed server gives back can be another test's a moment later.
		return ai.New(p, k, ai.WithBaseURL("http://127.0.0.1:1"))
	}
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	req := func() *http.Request {
		return e.f.as(e.f.Alex, "POST", "/api/rule-advice/check", strings.NewReader(ruleBody("filing", reminderRule)))
	}
	var wg sync.WaitGroup
	first := req()
	wg.Go(func() { e.h.ServeHTTP(httptest.NewRecorder(), first) })
	<-building
	e.putRules(t, 200, newRules(reminderRule, "The other rule.")...)
	second, rec := req(), httptest.NewRecorder()
	wg.Go(func() { e.h.ServeHTTP(rec, second.WithContext(joining{second.Context(), &sync.Once{}, joined})) })
	wg.Wait()
	if e.calls() != 1 || !strings.Contains(rec.Body.String(), `"verdict":"broken"`) {
		t.Errorf("calls %d, answer %s", e.calls(), rec.Body.String())
	}
}

func TestRuleAdviceAboutAnotherRuleIsAskedAgainOnceTheListChanges(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.clash = true
	e.seeAll(t)
	list := func(plain ...string) {
		t.Helper()
		if _, err := e.f.DB.W.Exec(`DELETE FROM collection_rules`); err != nil {
			t.Fatal(err)
		}
		e.collectionRules(t, plain...)
	}
	list(reminderRule, "The other rule.")
	e.check(t, "collection", reminderRule)
	e.check(t, "collection", reminderRule)
	if e.calls() != 1 {
		t.Fatalf("calls = %d for an unchanged list", e.calls())
	}
	<-e.entered

	// A check running for the old list does not answer for the new one.
	list(reminderRule, "The other rule, edited.")
	release := e.hold()
	defer release()
	var wg sync.WaitGroup
	req := func() *http.Request {
		return e.f.as(e.f.Alex, "POST", "/api/rule-advice/check", strings.NewReader(ruleBody("collection", reminderRule)))
	}
	first := req()
	answered := make(chan struct{})
	wg.Go(func() {
		defer close(answered)
		e.h.ServeHTTP(httptest.NewRecorder(), first)
	})
	select {
	case <-e.entered:
	case <-answered:
		t.Fatal("the changed list did not have the rule asked about again")
	}
	list(reminderRule)
	joined := make(chan struct{})
	second := req()
	wg.Go(func() {
		e.h.ServeHTTP(httptest.NewRecorder(), second.WithContext(joining{second.Context(), &sync.Once{}, joined}))
	})
	<-joined
	release()
	wg.Wait()
	if e.calls() != 3 {
		t.Errorf("calls = %d, want 3", e.calls())
	}
	if a := e.advice(t, "collection").Advice[0]; a.Due || a.Failed {
		t.Errorf("after both: %+v", a)
	}
}

func TestRuleAdviceRefusesAFourthCheckAtOnce(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.putRules(t, 200, newRules("One", "Two", "Three", "Four", "Judged")...)
	e.check(t, "filing", "Judged")
	<-e.entered
	release := e.hold()
	defer release()
	var wg sync.WaitGroup
	for _, text := range []string{"One", "Two", "Three"} {
		wg.Go(func() { e.do(e.f.Alex, "POST", "/api/rule-advice/check", ruleBody("filing", text)) })
		<-e.entered
	}
	if got := e.ok(t, 429, "POST", "/api/rule-advice/check", ruleBody("filing", "Four")); !strings.Contains(got, `"busy":true`) {
		t.Errorf("refusal = %s", got)
	}
	if got := e.check(t, "filing", "Judged"); got.Verdict != "broken" {
		t.Errorf("a verdict already held = %+v", got)
	}
	if a := e.advice(t, "filing").Advice[3]; !a.Due {
		t.Errorf("no longer due: %+v", a)
	}
	release()
	wg.Wait()
	e.check(t, "filing", "Four")
}

func TestRuleAdviceFailureLeavesTheSaveAlone(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.down = true
	e.putRules(t, 200, newRules(reminderRule, "Write in British English.")...)
	body := e.ok(t, 200, "POST", "/api/rule-advice/check", ruleBody("filing", reminderRule))
	if !strings.Contains(body, `"failed":true`) || !strings.Contains(body, `"fault":"unreachable"`) {
		t.Errorf("answer = %s", body)
	}
	for _, private := range []string{"provider-raw-words", "sk-one", "127.0.0.1"} {
		if strings.Contains(body, private) {
			t.Errorf("the answer holds %q: %s", private, body)
		}
	}
	if a := e.advice(t, "filing").Advice[0]; !a.Failed || a.Due || a.Verdict != "" {
		t.Errorf("stored = %+v", a)
	}
	e.down = false
	if a := e.check(t, "filing", reminderRule); a.Failed || a.Verdict != "broken" {
		t.Errorf("tried again = %+v", a)
	}
}

func TestRuleAdviceTellsNoAIFromOneThatDoesNotWork(t *testing.T) {
	e := newAdviceEnv(t)
	got := e.ok(t, 409, "POST", "/api/rule-advice/check", ruleBody("filing", reminderRule))
	if !strings.Contains(got, `"not_ready":true`) {
		t.Errorf("refusal = %s", got)
	}
	if a := e.advice(t, "filing"); a.Ready || a.NotWorking || !a.Advice[0].Due {
		t.Errorf("no key: %+v", a)
	}
	e.useAI(t)
	e.health.SetFailed(health.AIAnthropic, "", "no connection", "no connection")
	if a := e.advice(t, "filing"); !a.Ready || a.NotWorking || a.Fault != "" {
		t.Errorf("an outage: %+v", a)
	}
	if _, err := e.f.DB.W.Exec(`UPDATE secrets SET host = 'elsewhere.example'`); err != nil {
		t.Fatal(err)
	}
	if a := e.advice(t, "filing"); a.Ready || !a.NotWorking || a.Fault != "key" {
		t.Errorf("a key that cannot be used: %+v", a)
	}
	if a := e.check(t, "filing", reminderRule); !a.Failed || a.Fault != "key" {
		t.Errorf("check with a key that cannot be used: %+v", a)
	}
	if e.calls() != 0 {
		t.Errorf("calls = %d", e.calls())
	}
}

func TestRuleAdviceAsksAKnownFaultOnlyWhenToldToAndRecovers(t *testing.T) {
	for fault, status := range map[string]int{health.FaultKey: http.StatusUnauthorized, health.FaultBilling: http.StatusPaymentRequired} {
		t.Run(fault, func(t *testing.T) {
			e := newAdviceEnv(t)
			e.useAI(t)
			restarted := 0
			e.deps.Restart = func(context.Context, ai.Provider) { restarted++ }
			e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
			e.refuse = status
			if a := e.check(t, "filing", reminderRule); a.Fault != fault {
				t.Fatalf("check = %+v", a)
			}
			if a := e.advice(t, "filing"); a.Ready || !a.NotWorking || a.Fault != fault {
				t.Errorf("after a refusal: %+v", a)
			}
			if e.calls() != 1 {
				t.Fatalf("opening asked: calls = %d", e.calls())
			}
			e.refuse = 0
			if a := e.check(t, "filing", reminderRule); a.Failed || a.Verdict != "broken" {
				t.Errorf("tried again = %+v", a)
			}
			if a := e.advice(t, "filing"); !a.Ready || a.NotWorking {
				t.Errorf("after an answer: %+v", a)
			}
			if e.calls() != 2 || restarted != 1 {
				t.Errorf("calls %d, restarts %d", e.calls(), restarted)
			}
		})
	}
}

func TestRuleAdviceRefusalOfAKeyReplacedMeanwhileIsNotHeldAgainstTheNewOne(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	release := e.hold()
	defer release()
	e.refuse = http.StatusUnauthorized
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.do(e.f.Alex, "POST", "/api/rule-advice/check", ruleBody("filing", reminderRule))
	}()
	<-e.entered
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-two","read":{"provider":"anthropic","model":"model-a"},"classify":{"provider":"anthropic","model":"model-a"}}`)
	release()
	<-done
	if a := e.advice(t, "filing"); !a.Ready || a.NotWorking {
		t.Errorf("not working %v, fault %q", a.NotWorking, a.Fault)
	}
}

func TestRuleAdviceStoredVerdictProvesNothing(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.putRules(t, 200, newRules(reminderRule, "The other rule.")...)
	restarted := 0
	e.deps.Restart = func(context.Context, ai.Provider) { restarted++ }
	newAI := e.deps.NewAI
	var meanwhile func()
	e.deps.NewAI = func(p ai.Provider, k string) *ai.Client {
		if meanwhile != nil {
			meanwhile()
		}
		return newAI(p, k)
	}
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	e.refuse = http.StatusPaymentRequired
	e.check(t, "filing", reminderRule)
	// A verdict lands after the handler has found none and before the check reads again.
	meanwhile = func() {
		words := sha256.Sum256([]byte("The other rule."))
		if _, err := e.f.DB.W.Exec(`INSERT INTO rule_advice (list, words, verdict, abilities, tried, at) VALUES ('filing', ?, 'works', ?, ?, 0)`,
			words[:], rulecheck.Abilities, rulecheck.Abilities); err != nil {
			t.Error(err)
		}
	}
	if a := e.check(t, "filing", "The other rule."); a.Verdict != "works" || e.calls() != 1 {
		t.Fatalf("%+v, calls %d", a, e.calls())
	}
	meanwhile = nil
	if a := e.advice(t, "filing"); !a.NotWorking || restarted != 0 {
		t.Errorf("not working %v, restarts %d", a.NotWorking, restarted)
	}
}

func TestRuleAdviceCheckGoesOnWhenItsAskerLeaves(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	release := e.hold()
	defer release()
	ctx, leave := context.WithCancel(context.Background())
	r := e.f.as(e.f.Alex, "POST", "/api/rule-advice/check", strings.NewReader(ruleBody("filing", reminderRule)))
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.h.ServeHTTP(httptest.NewRecorder(), r.WithContext(ctx))
	}()
	<-e.entered
	leave()
	release()
	<-done
	if a := e.advice(t, "filing").Advice[0]; a.Verdict != "broken" {
		t.Errorf("after the asker left: %+v", a)
	}
}

func TestRuleAdviceCheckEndsWhenTheServerStops(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	release := e.hold()
	defer release()
	code := make(chan int, 1)
	go func() {
		code <- e.do(e.f.Alex, "POST", "/api/rule-advice/check", ruleBody("filing", reminderRule)).Code
	}()
	<-e.entered
	e.stop()
	if got := <-code; got != http.StatusTooManyRequests {
		t.Errorf("status = %d", got)
	}
	if a := e.advice(t, "filing").Advice[0]; !a.Due || a.Failed {
		t.Errorf("not left due: %+v", a)
	}
}

func TestRuleAdviceOfARuleRemovedDuringItsCheckIsForgotten(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	release := e.hold()
	defer release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.do(e.f.Alex, "POST", "/api/rule-advice/check", ruleBody("filing", reminderRule))
	}()
	<-e.entered
	e.putRules(t, 200)
	release()
	<-done
	var n int
	if err := e.f.DB.R.QueryRow(`SELECT count(*) FROM rule_advice`).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows left %d, %v", n, err)
	}
}

func TestRuleAdviceRecheckKeepsTheSuggestionAlreadyShown(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	shown := e.check(t, "filing", reminderRule).Rewrite
	if _, err := e.f.DB.W.Exec(`UPDATE rule_advice SET abilities = 0, tried = 0`); err != nil {
		t.Fatal(err)
	}
	e.rewrite = "Bills: Record when payment is due."
	e.check(t, "filing", reminderRule)
	e.putRules(t, 200, newRules(shown)...)
	if a := e.advice(t, "filing").Advice[0]; a.Verdict != string(rulecheck.Works) {
		t.Errorf("the suggestion taken is not vouched for: %+v", a)
	}
}

func TestPruneAdviceReadsTheRulesAsItPrunes(t *testing.T) {
	e := newAdviceEnv(t)
	ctx := context.Background()
	s := &settingsAPI{e.deps}
	holding, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	// Another save holds the only writer, then stores a rule and its verdict.
	wg.Go(func() {
		if err := e.f.DB.Write(ctx, func(tx *sql.Tx) error {
			close(holding)
			<-release
			if _, err := tx.Exec(`UPDATE classification_rules SET text = 'A new rule.'`); err != nil {
				return err
			}
			words := sha256.Sum256([]byte("A new rule."))
			_, err := tx.Exec(`INSERT INTO rule_advice (list, words, verdict, at) VALUES ('filing', ?, 'works', 0)`, words[:])
			return err
		}); err != nil {
			t.Error(err)
		}
	})
	<-holding
	waited := e.f.DB.W.Stats().WaitCount
	wg.Go(func() { s.pruneAdvice(ctx, rulecheck.Filing) })
	for deadline := time.Now().Add(5 * time.Second); e.f.DB.W.Stats().WaitCount == waited; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			close(release)
			wg.Wait()
			t.Fatal("the pruning never queued for the writer")
		}
	}
	close(release)
	wg.Wait()
	var n int
	if err := e.f.DB.R.QueryRow(`SELECT count(*) FROM rule_advice`).Scan(&n); err != nil || n != 1 {
		t.Errorf("rows %d, %v", n, err)
	}
}

func TestRuleAdviceIsForgottenWhenItsRuleIsRemoved(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.seeAll(t)
	e.check(t, "filing", reminderRule)
	e.collectionRules(t, aiRule)
	e.check(t, "collection", aiRule)
	rows := func(list string) (n int) {
		t.Helper()
		if err := e.f.DB.R.QueryRow(`SELECT count(*) FROM rule_advice WHERE list = ?`, list).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	saveCollection := func() {
		t.Helper()
		e.ok(t, 200, "PUT", "/api/collection-rules", `{"version":"`+filingNow(t, e.settingsEnv)+`","rules":[]}`)
	}
	e.putRules(t, 200)
	saveCollection()
	if f, c := rows("filing"), rows("collection"); f != 0 || c != 0 {
		t.Errorf("rows left: filing %d, collection %d", f, c)
	}
	if _, err := e.f.DB.W.Exec(`DROP TABLE rule_advice`); err != nil {
		t.Fatal(err)
	}
	e.putRules(t, 200, newRules(reminderRule)...)
	saveCollection()
}

// The key is what keeps the attribute's stored name out of the other names the
// AI is told of while it is being renamed.
func TestCheckingARenamedAttributeDoesNotCountItAsAnother(t *testing.T) {
	e := newAdviceEnv(t)
	e.useAI(t)
	e.ok(t, 200, "POST", "/api/attributes/check", `{"key":"sender","name":"Supplier","kind":"one","rule":"Who sent it."}`)
	e.mu.Lock()
	sent := e.sent[len(e.sent)-1]
	e.mu.Unlock()
	_, others, found := strings.Cut(sent, "other_attributes")
	others, _, _ = strings.Cut(others, "]")
	if !found || strings.Contains(others, "Sender") {
		t.Errorf("sent: %s", sent)
	}
}
