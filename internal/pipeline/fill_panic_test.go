package pipeline

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/jobs"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// panickingClient makes clients whose every call panics.
func panickingClient(calls *atomic.Int32) func(context.Context, string) (*ai.Client, error) {
	return func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithHTTPClient(&http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			panic("boom")
		})})), nil
	}
}

func TestAPanicInAFillCountsATryForTheDocument(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.file(t, "Passport of Alex")
	e.on(t, "expires")
	e.queueFill(t, "expires")
	e.jobsIdle(t)
	p := New(e.p.Deps)
	// One slot, which each panic must give back.
	p.Limiter = jobs.NewLimiter(1)
	var calls atomic.Int32
	p.Deps.Client = panickingClient(&calls)
	for range fillTries + 1 {
		e.exec(t, `UPDATE attribute_fills SET after = 0`)
		_, _ = p.fillOne(context.Background())
	}
	if got := calls.Load(); got != fillTries {
		t.Errorf("tried %d times, want %d", got, fillTries)
	}
	if got := e.str(t, `SELECT COUNT(*) FROM attribute_fills`); got != "0" {
		t.Errorf("%s fills left", got)
	}
}

func TestAPanicInTheTrialOfTheFormDoesNotEndTheProgram(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "about")
	p := New(e.p.Deps)
	// One slot, which the panic must give back.
	p.Limiter = jobs.NewLimiter(1)
	var calls atomic.Int32
	p.Deps.Client = panickingClient(&calls)
	p.TryForm(context.Background())
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		p.mu.Lock()
		trying := p.trying
		p.mu.Unlock()
		if !trying && calls.Load() == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the trial never ended")
		}
	}
	p.Deps.Client = e.p.Deps.Client
	p.TryForm(context.Background())
	e.until(t, `SELECT COUNT(*) FROM form_trials WHERE ok = 1`, nil, "1")
}
