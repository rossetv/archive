package attrchange_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
)

// provider has w check rules with a fake AI served by handle.
func (w *world) provider(handle http.HandlerFunc) (deadline *time.Duration) {
	s := httptest.NewServer(handle)
	w.t.Cleanup(s.Close)
	deadline = new(time.Duration)
	w.s.Client = func(ctx context.Context) (*ai.Client, string, error) {
		if at, ok := ctx.Deadline(); ok {
			*deadline = time.Until(at)
		}
		return ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL(s.URL)), "m", nil
	}
	return deadline
}

// The page asks for its own verdict, so a person's save does not wait on a provider.
func TestAPersonsSaveDoesNotAskTheAI(t *testing.T) {
	w := newWorld(t)
	var asked atomic.Int32
	// It answers nobody until the test is over.
	over := make(chan struct{})
	w.provider(func(http.ResponseWriter, *http.Request) {
		asked.Add(1)
		<-over
	})
	// Cleanups run last first: the handler is let go before its server is closed.
	t.Cleanup(func() { close(over) })
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	a, err := w.s.Add(short, admin, attrchange.New{Name: "Club", Kind: attributes.One, Rule: "The club."})
	if err == nil {
		_, err = w.s.Edit(short, admin, a.Key, attrchange.Patch{Name: ptr("Society"), Rule: ptr("The society.")})
	}

	if err != nil || asked.Load() != 0 {
		t.Errorf("save: %v, with %d calls to the AI, want none", err, asked.Load())
	}
}

// Claude is given the verdict with what it saved, and is not kept for ever.
func TestClaudesChangeIsGivenAVerdictWithinAMinute(t *testing.T) {
	w := newWorld(t)
	deadline := w.provider(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(rw, `{"stop_reason":"end_turn","content":[{"type":"text","text":"{\"verdict\":\"works\",\"reason\":\"\",\"rewrite\":\"\",\"note\":\"\"}"}]}`)
	})
	claude := admin
	claude.ViaClaude = true

	a, err := w.s.Add(ctx, claude, attrchange.New{Name: "Club", Kind: attributes.One, Rule: "The club."})

	if err != nil || a.Advice == nil || a.Advice.Verdict != "works" {
		t.Fatalf("add: %+v, %v", a.Advice, err)
	}
	if *deadline <= 0 || *deadline > time.Minute {
		t.Errorf("the check had %v, want at most a minute", *deadline)
	}
	edited, err := w.s.Edit(ctx, claude, a.Key, attrchange.Patch{Rule: ptr("The society.")})
	if err != nil || edited.Advice == nil {
		t.Errorf("edit: %+v, %v", edited.Advice, err)
	}
}
