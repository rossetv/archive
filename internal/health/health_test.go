package health

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWarningsListOnlyFailingPartsAndRecover(t *testing.T) {
	r := New()
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return at }
	r.Set(Mail, true, "")
	r.Set(AIOpenAI, false, "key rejected")
	w := r.Warnings()
	if len(w) != 1 || w[0].Part != AIOpenAI || w[0].Message != "The OpenAI key or service isn't working" || w[0].Detail != "key rejected" || !w[0].At.Equal(at) {
		t.Fatalf("warnings = %+v", w)
	}
	r.Set(AIOpenAI, true, "")
	if len(r.Warnings()) != 0 || len(r.Snapshot()) != 2 {
		t.Fatal("part did not recover")
	}
}

func TestConcurrentUse(t *testing.T) {
	r := New()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.Set(fmt.Sprint("p", i%3), i%2 == 0, "")
			r.Snapshot()
			r.Warnings()
		}()
	}
	wg.Wait()
}

func TestEveryPartHasItsOwnExplanation(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range []string{Mail, AIAnthropic, AIOpenAI, Connector, SignIn} {
		e := Explanation(p, "")
		if e == Explanation("nothing", "") || seen[e] {
			t.Errorf("%s has no sentence of its own: %q", p, e)
		}
		seen[e] = true
	}
}

func TestAnAIExplanationNamesTheFaultAndSaysToPressTest(t *testing.T) {
	for _, part := range []string{AIAnthropic, AIOpenAI} {
		billing, other := Explanation(part, FaultBilling), Explanation(part, "")
		if !strings.Contains(billing, "credit") || strings.Contains(other, "credit") {
			t.Errorf("%s: billing %q, other %q", part, billing, other)
		}
		for _, e := range []string{billing, other} {
			if !strings.Contains(e, "press Test") {
				t.Errorf("%s: %q does not say how to start the documents again", part, e)
			}
		}
	}
}
