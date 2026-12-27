package pipeline

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
)

// Each such call sends the document's text and may be billed.
func TestACallThatIsNeverAnsweredIsNotPaidForWithoutEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.file(t, "Passport of Alex")
	e.on(t, "expires")
	e.queueFill(t, "expires")
	e.jobsIdle(t)

	var sent atomic.Int32
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // or the server never sees the caller leave
		sent.Add(1)
		<-r.Context().Done()
	}))
	t.Cleanup(silent.Close)

	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	p := New(e.p.Deps)
	p.Now = func() time.Time { return now }
	p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(silent.URL)), nil
	}
	p.fillWait = 100 * time.Millisecond

	var putOff []string
	for range 30 {
		if e.str(t, `SELECT COUNT(*) FROM attribute_fills`) == "0" {
			break
		}
		if wait, _ := p.fillOne(context.Background()); wait > fillPauseMax {
			t.Errorf("the whole fill waits %v", wait)
		}
		putOff = append(putOff, e.str(t, `SELECT COALESCE((SELECT (after - ?) / 60 FROM attribute_fills), '')`, now.Unix()))
		now = now.Add(48 * time.Hour)
		if len(putOff) == 3 {
			// A few of these must not make the first useless answer the last.
			p.Deps.Client, p.fillWait = e.p.Deps.Client, fillCallWait
			e.fake.set("expires", 7)
			_, _ = p.fillOne(context.Background())
			if got := e.str(t, `SELECT COUNT(*) FROM attribute_fills`); got != "1" {
				t.Fatalf("dropped at the first useless answer after 3 unanswered calls")
			}
			e.exec(t, `UPDATE attribute_fills SET tries = 3, after = 0`)
			p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
				return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(silent.URL)), nil
			}
			p.fillWait = 100 * time.Millisecond
		}
	}
	if got := sent.Load(); got != fillFailures {
		t.Errorf("sent %d times, want %d", got, fillFailures)
	}
	want := []string{"2", "4", "8", "16", "32", "64", "128", "256", "512", "1024", "2048", ""}
	if !slices.Equal(putOff, want) {
		t.Errorf("put off %v minutes, want %v", putOff, want)
	}
}

func TestAnOutageDropsNoDocumentOfAFillAndPausesLongerEachTime(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.file(t, "Passport of Alex")
	e.file(t, "Passport of Sam")
	e.on(t, "expires")
	e.fake.set("expires", "2031-05-05")
	e.queueFill(t, "expires")
	e.jobsIdle(t)

	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	p := New(e.p.Deps)
	p.Now = func() time.Time { return now }
	down := func(status int) {
		e.fake.mu.Lock()
		e.fake.status = status
		e.fake.mu.Unlock()
	}
	step := func() time.Duration {
		wait, _ := p.fillOne(context.Background())
		now = now.Add(wait)
		return wait
	}

	down(http.StatusServiceUnavailable)
	var waits []time.Duration
	for range 6 {
		waits = append(waits, step())
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	if !slices.Equal(waits, want) {
		t.Errorf("waited %v, want %v", waits, want)
	}
	// Both have had a turn, so one that always fails cannot hold up the rest.
	if got := e.str(t, `SELECT COUNT(*) || ' ' || SUM(tries) || ' ' || SUM(after > 0) FROM attribute_fills`); got != "2 0 2" {
		t.Fatalf("fills, tries and fills put off = %s, want 2 0 2", got)
	}

	if !p.FillResting() {
		t.Error("not resting while the provider is down")
	}

	down(0)
	step()
	if got := e.str(t, `SELECT COUNT(*) FROM attribute_filled`); got != "1" || p.FillResting() {
		t.Errorf("after one: counted %s done, resting %v", got, p.FillResting())
	}
	step()
	if got := e.str(t, `SELECT COUNT(*) || ' ' || (SELECT COUNT(*) FROM document_details) || ' ' || (SELECT COUNT(*) FROM attribute_filled) FROM attribute_fills`); got != "0 2 0" {
		t.Errorf("fills left, values filled and counted done = %s, want 0 2 0", got)
	}
	// A later outage starts from the short pause again.
	e.exec(t, `DELETE FROM document_details`)
	e.queueFill(t, "expires")
	down(http.StatusServiceUnavailable)
	if got := step(); got != time.Minute {
		t.Errorf("the next outage waits %v first", got)
	}
}

func TestAnAnswerOfNoUseDoesNotRestTheFill(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.file(t, "Passport of Alex")
	e.file(t, "Passport of Sam")
	e.on(t, "expires")
	e.fake.set("expires", 7) // another form than the one asked for
	e.queueFill(t, "expires")
	e.jobsIdle(t)

	for range 2 {
		if wait, _ := e.p.fillOne(context.Background()); wait != 0 {
			t.Errorf("the fill rests %v", wait)
		}
	}
	// Each document had its turn, and waits before it is tried again.
	if got := e.str(t, `SELECT COUNT(*) || ' ' || SUM(tries > 0 AND after > 0) FROM attribute_fills`); got != "2 2" {
		t.Errorf("fills and fills put off = %s, want 2 2", got)
	}
}

// A proxy or a dropped line may cut a long call that was already billed.
func TestACallCutOffWithoutAnAnswerCountsAsATry(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.file(t, "Passport of Alex")
	e.on(t, "expires")
	e.queueFill(t, "expires")
	e.jobsIdle(t)

	cut := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(cut.Close)
	p := New(e.p.Deps)
	p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(cut.URL)), nil
	}

	_, _ = p.fillOne(context.Background())
	if got := e.str(t, `SELECT tries FROM attribute_fills`); got != "1" {
		t.Errorf("tries = %s, want 1", got)
	}
}
