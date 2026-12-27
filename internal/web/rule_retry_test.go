package web

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/rossetv/archive/internal/ai"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestARuleCheckThatPanicsIsCountedAndTheNextRuleIsChecked(t *testing.T) {
	e := judging(t, spellRule, signRule)
	panics := 0
	newAI := e.deps.NewAI
	e.deps.NewAI = func(p ai.Provider, k string) *ai.Client {
		c := newAI(p, k)
		ai.WithHTTPClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Body != nil {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				if bytes.Contains([]byte(userMessage(body)), []byte(`"rule_to_check":"`+spellRule)) {
					panics++
					panic("broken check")
				}
			}
			return http.DefaultTransport.RoundTrip(r)
		})})(c)
		return c
	}
	e.serve(t)
	for range 6 {
		e.look()
	}
	if panics != 1 || e.calls() != 1 || e.attempts(t) != 1 {
		t.Errorf("panicked %d times, %d other calls, %d counted; want 1 of each", panics, e.calls(), e.attempts(t))
	}
}

// refuseWrites has every new row of table refused, as a full disk would.
func (e *adviceEnv) refuseWrites(t *testing.T, table string) {
	t.Helper()
	if _, err := e.f.DB.W.Exec(`CREATE TRIGGER refused BEFORE INSERT ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
}

func TestOneLookStopsAtTheFirstAnswerLost(t *testing.T) {
	e := judging(t, spellRule, signRule)
	e.reply = func(string) string { panic(http.ErrAbortHandler) }
	e.look()
	if e.calls() != 1 || e.attempts(t) != 1 {
		t.Errorf("calls %d, counted %d, want 1 and 1", e.calls(), e.attempts(t))
	}
}

func TestARuleAnswerThatCannotBeStoredIsNotPaidForAgain(t *testing.T) {
	t.Run("nothing of it can be stored", func(t *testing.T) {
		e := judging(t, spellRule, signRule)
		e.refuseWrites(t, "rule_advice")
		for range 6 {
			e.look()
		}
		if e.calls() != 2 {
			t.Errorf("calls = %d, want one for each rule", e.calls())
		}
		// A page asks by itself for what is due, at every visit.
		for _, a := range e.advice(t, "filing").Advice {
			if a.Due || !a.Failed {
				t.Errorf("a page is given %+v, want failed and not due", a)
			}
		}
		e.ok(t, 500, "POST", "/api/rule-advice/check", ruleBody("filing", spellRule))
		if e.calls() != 3 {
			t.Errorf("calls = %d, want a person's press to ask", e.calls())
		}
		if _, err := e.f.DB.W.Exec(`DROP TRIGGER refused`); err != nil {
			t.Fatal(err)
		}
		e.check(t, "filing", spellRule)
		if a := e.advice(t, "filing").Advice[0]; a.Due || a.Failed || a.Verdict == "" {
			t.Errorf("once stored, a page is given %+v", a)
		}
	})
	t.Run("the count can be", func(t *testing.T) {
		e := judging(t, spellRule, signRule)
		e.refuseWrites(t, "rule_pairs")
		for range 6 {
			e.look()
		}
		if e.calls() != 2 || e.attempts(t) != 1 {
			t.Errorf("calls %d, counted %d", e.calls(), e.attempts(t))
		}
	})
}
