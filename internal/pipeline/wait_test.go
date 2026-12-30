package pipeline

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/reprocess"
)

// throttle is the fake provider answering 429 to the requests refuse picks.
type throttle struct {
	mu sync.Mutex
	// refuse is given the number of the request, from 1.
	refuse func(n int) bool
	during func()
	bodies []string
}

func (f *throttle) asked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

// throttledEnv pauses for milliseconds, gives up after giveUp and has one slot,
// which a call that kept it through a pause would never get back.
func throttledEnv(t *testing.T, attempts int, giveUp time.Duration, refuse func(int) bool) (*env, *throttle) {
	t.Helper()
	e := newEnv(t, attempts)
	f := &throttle{refuse: refuse}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.bodies = append(f.bodies, string(body))
		no, during := f.refuse(len(f.bodies)), f.during
		f.mu.Unlock()
		if no {
			if during != nil {
				during()
			}
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		e.fake.serve(w, r)
	}))
	t.Cleanup(srv.Close)
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
	e.p.Limiter.SetLimit(1)
	e.p.Limiter.FirstPause, e.p.Limiter.MaxPause, e.p.Limiter.GiveUp = 5*time.Millisecond, 10*time.Millisecond, giveUp
	return e, f
}

func always(int) bool { return true }

func TestARefusalForComingTooFastIsWaitedOutWithoutATry(t *testing.T) {
	t.Parallel()
	e, f := throttledEnv(t, 0, time.Minute, func(n int) bool { return n <= 3 })
	var seen []string
	var id int64
	f.during = func() {
		var s string
		_ = e.db.R.QueryRow(`SELECT status || ' ' || ai_blocked FROM documents WHERE id = ?`, id).Scan(&s)
		if len(e.health.Warnings()) > 0 {
			s += " failing"
		}
		seen = append(seen, s)
	}
	id = e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if !slices.Equal(seen, []string{"processing 0", "processing 0", "processing 0"}) {
		t.Errorf("while waiting: %q", seen)
	}
	if got := e.str(t, `SELECT attempts FROM jobs WHERE kind = 'classify'`); got != "1" {
		t.Errorf("classify took %s tries", got)
	}
}

func TestAProviderThatGoesOnRefusingPutsTheJobBackWithoutATry(t *testing.T) {
	t.Parallel()
	// With one try, the job is on its last.
	for _, attempts := range []int{0, 1} {
		t.Run(strconv.Itoa(attempts), func(t *testing.T) {
			t.Parallel()
			e, _ := throttledEnv(t, attempts, 30*time.Millisecond, always)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.until(t, `SELECT state || ' ' || attempts FROM jobs WHERE kind = 'classify' AND run_after >= ?`,
				[]any{time.Now().Add(4 * time.Minute).Unix()}, "queued 0")
			if got := e.str(t, `SELECT status || ' ' || ai_blocked || reason FROM documents WHERE id = ?`, id); got != "processing 0" {
				t.Errorf("the paper shows %q", got)
			}
			if !e.providerFailing() {
				t.Error("the provider is not said to be failing")
			}
		})
	}
}

func TestARefusalThatLastsHoursIsToldAsAnyOtherFailure(t *testing.T) {
	t.Parallel()
	e, _ := throttledEnv(t, 0, 30*time.Millisecond, always)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.until(t, `SELECT state FROM jobs WHERE kind = 'classify' AND run_after >= ?`,
		[]any{time.Now().Add(4 * time.Minute).Unix()}, "queued")
	// First put back seven hours ago, and due again.
	if _, err := e.db.W.Exec(`UPDATE jobs SET run_after = 0, payload = json_set(payload, '$.waiting_since', ?) WHERE kind = 'classify'`,
		time.Now().Add(-7*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	e.p.Queue.Wake()
	e.until(t, `SELECT reason FROM documents WHERE id = ?`, []any{id}, reasonProviderDown)
	e.until(t, `SELECT state || ' ' || attempts FROM jobs WHERE kind = 'classify'`, nil, "queued 1")
}

func TestACallRefusedWhileOthersGetThroughUsesNoTry(t *testing.T) {
	t.Parallel()
	e, _ := throttledEnv(t, 0, 200*time.Millisecond, always)
	e.p.Limiter.SetLimit(2)
	// Other calls the provider takes, all the while.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			_ = e.p.request(ctx, "openai", 0, func() error { return nil })
			time.Sleep(time.Millisecond)
		}
	}()
	defer func() { cancel(); <-done }()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.until(t, `SELECT state || ' ' || attempts FROM jobs WHERE kind = 'classify' AND run_after >= ?`,
		[]any{time.Now().Add(4 * time.Minute).Unix()}, "queued 0")
	if got := e.str(t, `SELECT status || ' ' || ai_blocked || reason FROM documents WHERE id = ?`, id); got != "processing 0" {
		t.Errorf("the paper shows %q", got)
	}
}

func TestPicturesTheProviderWouldNotTakeAreNotCounted(t *testing.T) {
	t.Parallel()
	t.Run("then taken", func(t *testing.T) {
		t.Parallel()
		e, _ := throttledEnv(t, 0, time.Minute, func(n int) bool { return n <= 3 })
		id := e.upload(t, "photo.jpg", jpegPhoto())
		e.status(t, id, "ready")
		if got := e.str(t, `SELECT ai_pictures FROM documents WHERE id = ?`, id); got != "1" {
			t.Errorf("%s pictures counted for one read", got)
		}
	})
	t.Run("never taken", func(t *testing.T) {
		t.Parallel()
		e, _ := throttledEnv(t, 0, 30*time.Millisecond, always)
		id := e.upload(t, "photo.jpg", jpegPhoto())
		e.until(t, `SELECT state FROM jobs WHERE kind = 'ocr' AND run_after > ?`, []any{time.Now().Add(time.Minute).Unix()}, "queued")
		if got := e.str(t, `SELECT ai_pictures FROM documents WHERE id = ?`, id); got != "0" {
			t.Errorf("%s pictures counted, none read", got)
		}
	})
}

func TestOnlyTheRefusedCallOfFilingIsMadeAgain(t *testing.T) {
	t.Parallel()
	e, f := throttledEnv(t, 0, time.Minute, func(n int) bool { return n == 2 })
	e.on(t, "about")
	e.fake.refuse = refusesAttributes
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	f.mu.Lock()
	defer f.mu.Unlock()
	var added []bool
	for _, b := range f.bodies[:3] {
		added = append(added, refusesAttributes(b))
	}
	if !slices.Equal(added, []bool{true, false, false}) {
		t.Errorf("forms sent with the added attribute: %v", added)
	}
}

func TestAPaperTrashedWhileItsProviderIsWaitedForIsNotAskedAboutAgain(t *testing.T) {
	t.Parallel()
	e, f := throttledEnv(t, 0, time.Minute, always)
	var id int64
	f.during = func() {
		if _, err := e.db.W.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = ?`, id); err != nil {
			t.Error(err)
		}
		f.during = nil
	}
	id = e.upload(t, "bill.pdf", pdfOf(billText))
	e.until(t, `SELECT state FROM jobs WHERE kind = 'classify' AND run_after = ?`, []any{int64(1) << 40}, "queued")
	if n := f.asked(); n != 1 {
		t.Errorf("asked %d times", n)
	}
}

func TestAPaperStoppedByASpendCapStartsAgainOnceItIsLifted(t *testing.T) {
	t.Parallel()
	e, r := refusingEnv(t)
	r.set(429, "", `{"error":{"code":"organization_spend_limit_exceeded","message":"Limit reached."}}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); !strings.Contains(got, ai.SpendCapped) {
		t.Fatalf("reason %q", got)
	}
	r.set(0, "", "")
	e.p.RestartStopped(context.Background(), ai.OpenAI)
	e.status(t, id, "ready")
}

func TestARunsCallWaitsOutAPauseLongerThanItsOwnTimeLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	// Loaded machines answer slowly, so the limit is wide and the pause wider.
	e.p.fillWait = 2 * time.Second
	c, err := e.p.Deps.Client(context.Background(), "openai")
	if err != nil {
		t.Fatal(err)
	}
	run := reprocess.Run{Provider: ai.OpenAI, Model: "fake-model", Way: "redo"}
	ask := ai.Ask{User: "Water bill", Schema: []byte(`{"type":"object"}`)}
	e.p.Limiter.Pause("openai", time.Now().Add(2500*time.Millisecond))
	if _, _, err := e.p.Call(context.Background(), run, 0, c, ask); err != nil {
		t.Fatal(err)
	}

	// A stop ends the wait at once, and says that nothing was sent.
	e.p.Limiter.Pause("openai", time.Now().Add(time.Hour))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, _, err = e.p.Call(ctx, run, 0, c, ask)
	var refusal *ai.Error
	if !errors.As(err, &refusal) || !refusal.Unsent || !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 10*time.Second {
		t.Errorf("after %v: %v", time.Since(began), err)
	}
}

func TestAReadingThatGetsOnStartsItsWaitAnew(t *testing.T) {
	t.Parallel()
	var take atomic.Bool
	e, _ := throttledEnv(t, 0, 30*time.Millisecond, func(int) bool { return !take.CompareAndSwap(true, false) })
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 8)...))
	started := time.Now()
	later := started.Add(4 * time.Minute).Unix()
	e.until(t, `SELECT state FROM jobs WHERE kind = 'ocr' AND run_after >= ?`, []any{later}, "queued")
	// A job woken inside the last pause is turned away without a call.
	for e.p.Limiter.Paused("openai") {
		time.Sleep(time.Millisecond)
	}
	// First put back seven hours ago, and due again; the next call is taken.
	take.Store(true)
	if _, err := e.db.W.Exec(`UPDATE jobs SET run_after = 0, payload = json_set(payload, '$.waiting_since', ?) WHERE kind = 'ocr'`,
		time.Now().Add(-7*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	e.p.Queue.Wake()
	// Put back to wait from now on. Not by its tries: a page drawn too slowly on
	// a busy machine uses one, whatever the wait.
	e.until(t, `SELECT state FROM jobs WHERE kind = 'ocr' AND run_after >= ? AND payload ->> '$.waiting_since' >= ?`,
		[]any{later, started.Unix()}, "queued")
	if got := e.str(t, `SELECT status || ' ' || ai_blocked || reason FROM documents WHERE id = ?`, id); got != "processing 0" {
		t.Errorf("the paper shows %q", got)
	}
}
