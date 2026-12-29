package pipeline

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/pdf"
)

// heldCall is one reading request the fake provider has not answered yet.
type heldCall struct {
	pages  []int
	answer chan int // the status to answer with
}

// holdingAI is the fake provider holding every reading request back until the
// test answers it.
type holdingAI struct {
	arrivals chan *heldCall
	open     chan struct{} // closed to answer all that come from then on
	drawn    atomic.Int32  // pages drawn for reading
	// refused is a page no request holding it is taken with; set, nothing is held.
	refused atomic.Int32
}

var sentImage = regexp.MustCompile(`data:image/jpeg;base64,([A-Za-z0-9+/=]+)`)

// holdReading draws every page as a picture that names it, so the provider can
// tell which pages a request holds.
func holdReading(t *testing.T, e *env) *holdingAI {
	t.Helper()
	h := &holdingAI{arrivals: make(chan *heldCall, 100), open: make(chan struct{})}
	over := make(chan struct{})
	e.p.pageImages = func(_ *pdf.Doc, _ context.Context, n int) ([][]byte, error) {
		h.drawn.Add(1)
		return [][]byte{fmt.Appendf(nil, "page %d", n)}, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		found := sentImage.FindAllSubmatch(body, -1)
		if found == nil {
			r.Body = io.NopCloser(bytes.NewReader(body))
			e.fake.serve(w, r)
			return
		}
		c := &heldCall{answer: make(chan int, 1)}
		var texts []map[string]any
		for i, m := range found {
			name, _ := base64.StdEncoding.DecodeString(string(m[1]))
			n, _ := strconv.Atoi(strings.TrimPrefix(string(name), "page "))
			c.pages = append(c.pages, n)
			texts = append(texts, map[string]any{"page": i + 1, "text": "Words of " + string(name)})
		}
		status := http.StatusOK
		if bad := int(h.refused.Load()); bad != 0 {
			if slices.Contains(c.pages, bad) {
				status = http.StatusBadRequest
			}
		} else {
			h.arrivals <- c
			select {
			case status = <-c.answer:
			case <-h.open:
			case <-over:
				return
			}
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		answer, _ := json.Marshal(map[string]any{"pages": texts})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
			"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(answer)}}}}})
	}))
	t.Cleanup(func() { close(over); srv.Close() })
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
	return h
}

// next waits for n more requests and returns them in the order of their pages.
func (h *holdingAI) next(t *testing.T, n int) []*heldCall {
	t.Helper()
	var calls []*heldCall
	for len(calls) < n {
		select {
		case c := <-h.arrivals:
			calls = append(calls, c)
		case <-time.After(60 * time.Second):
			t.Fatalf("%d of %d requests arrived", len(calls), n)
		}
	}
	slices.SortFunc(calls, func(a, b *heldCall) int { return a.pages[0] - b.pages[0] })
	return calls
}

// parked waits until some goroutine is blocked inside a function of that name,
// with another of the second name on the same stack.
func parked(t *testing.T, in, and string) {
	t.Helper()
	buf := make([]byte, 1<<22)
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			state, _, _ := strings.Cut(g, "\n")
			blocked := strings.Contains(state, "[select") || strings.Contains(state, "[chan receive")
			if blocked && strings.Contains(g, in) && strings.Contains(g, and) {
				return
			}
		}
	}
	t.Fatalf("nothing blocked in %s", in)
}

// takeFirst answers the call that goes out alone.
func (h *holdingAI) takeFirst(t *testing.T) {
	t.Helper()
	h.next(t, 1)[0].answer <- http.StatusOK
}

func scans(pages int) []byte { return mixedPDF(slices.Repeat([]string{scanPage}, pages)...) }

func pagesUpTo(n int) string {
	var s []string
	for i := 1; i <= n; i++ {
		s = append(s, strconv.Itoa(i))
	}
	return strings.Join(s, ",")
}

// Not parallel: it looks for its own pipeline's goroutines among all of them.
func TestAPaperHasAtMostFourCallsOutAtOnce(t *testing.T) {
	e := newEnv(t, 0)
	h := holdReading(t, e)
	id := e.upload(t, "scans.pdf", scans(24))
	h.takeFirst(t)
	calls := h.next(t, 4)
	parked(t, "(*sideBySide).collect", "(*Pipeline).ocr")
	if n := len(h.arrivals); n != 0 {
		t.Errorf("%d requests out beside the first %d", n, len(calls))
	}
	close(h.open)
	e.status(t, id, "ready")
	if got := e.pageNumbers(t, id); got != pagesUpTo(24) {
		t.Errorf("pages %q", got)
	}
	if got := e.str(t, `SELECT text FROM pages WHERE document_id = ? AND page = 23`, id); got != "Words of page 23" {
		t.Errorf("page 23 reads %q", got)
	}
}

// Not parallel, as above.
func TestNoPagesAreDrawnOnlyToWait(t *testing.T) {
	t.Run("for a slot", func(t *testing.T) {
		e := newEnv(t, 0)
		h := holdReading(t, e)
		e.p.Limiter.SetLimit(1)
		e.upload(t, "scans.pdf", scans(16))
		h.takeFirst(t)
		h.next(t, 1)
		parked(t, "(*Limiter).Acquire", "internal/pipeline.")
		if n := h.drawn.Load(); n != 8 {
			t.Errorf("%d pages drawn while the only slot holds pages 5 to 8", n)
		}
	})
	t.Run("for a pause", func(t *testing.T) {
		e := newEnv(t, 0)
		h := holdReading(t, e)
		e.p.Limiter.Pause("openai", time.Now().Add(5*time.Minute))
		e.upload(t, "scans.pdf", scans(12))
		parked(t, "(*Limiter).Wait", "internal/pipeline.")
		if n := h.drawn.Load(); n != 0 {
			t.Errorf("%d pages drawn during a pause", n)
		}
	})
}

func TestAtThePictureLimitTheLastPagesAreTheUnreadOnes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	h := holdReading(t, e)
	draw := e.p.pageImages
	var id atomic.Int64
	e.p.pageImages = func(d *pdf.Doc, ctx context.Context, n int) ([][]byte, error) {
		if n == 1 {
			// Room for 14: the last call, of 2 pages, would fit where the fourth does not.
			if _, err := e.db.W.Exec(`UPDATE documents SET ai_pictures = ?`, maxDocumentPictures-14); err != nil {
				t.Error(err)
			}
		}
		return draw(d, ctx, n)
	}
	id.Store(e.upload(t, "scans.pdf", scans(18)))
	h.takeFirst(t)
	calls := h.next(t, 2)
	calls[1].answer <- http.StatusOK
	calls[0].answer <- http.StatusOK
	e.status(t, id.Load(), "needs_look")
	if got := e.pageNumbers(t, id.Load()); got != pagesUpTo(12) {
		t.Errorf("pages read %q", got)
	}
	if got := e.stoppedAs(t, id.Load()); got != "0|Pages 13, 14, 15, 16, 17 and 18 could not be read" {
		t.Errorf("document %q", got)
	}
}

func TestARefusedCallLeavesTheOthersBesideItRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	h := holdReading(t, e)
	id := e.upload(t, "scans.pdf", scans(16))
	h.takeFirst(t)
	calls := h.next(t, 3)
	calls[1].answer <- http.StatusBadRequest // pages 9 to 12, while the rest are out
	calls[0].answer <- http.StatusOK
	calls[2].answer <- http.StatusOK
	// Asked for again one by one; the provider takes all but page 10.
	for n := 9; n <= 12; n++ {
		c := h.next(t, 1)[0]
		if !slices.Equal(c.pages, []int{n}) {
			t.Fatalf("asked for %v, want page %d alone", c.pages, n)
		}
		status := http.StatusOK
		if n == 10 {
			status = http.StatusBadRequest
		}
		c.answer <- status
	}
	e.jobsIdle(t)
	if got := e.pageNumbers(t, id); got != "1,2,3,4,5,6,7,8,9,11,12,13,14,15,16" {
		t.Errorf("pages %q", got)
	}
}

func TestPagesReadBeforeAStopAreKept(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	h := holdReading(t, e)
	id := e.upload(t, "scans.pdf", scans(16))
	h.takeFirst(t)
	calls := h.next(t, 3)
	// The earlier are still out when the later ones come back.
	calls[2].answer <- http.StatusOK
	calls[1].answer <- http.StatusOK
	e.until(t, `SELECT COUNT(*) FROM pages WHERE document_id = ? AND source = 'ai'`, []any{id}, "12")
	e.stop()
	if got := e.str(t, `SELECT group_concat(page) FROM (SELECT page FROM pages WHERE document_id = ? AND source = 'ai' ORDER BY page)`, id); got != "1,2,3,4,9,10,11,12,13,14,15,16" {
		t.Errorf("pages kept %q", got)
	}
}
