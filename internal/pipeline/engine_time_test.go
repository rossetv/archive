package pipeline

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/pdf"
)

// eachPageTakes makes every drawn page count as d of the engine's work, and
// returns how many were drawn.
func (e *env) eachPageTakes(d time.Duration) *atomic.Int64 {
	drawn := new(atomic.Int64)
	var perDoc sync.Map
	images := e.p.pageImages
	e.p.pageImages = func(doc *pdf.Doc, ctx context.Context, n int) ([][]byte, error) {
		drawn.Add(1)
		pages, _ := perDoc.LoadOrStore(doc, new(atomic.Int64))
		pages.(*atomic.Int64).Add(1)
		return images(doc, ctx, n)
	}
	e.p.worked = func(doc *pdf.Doc) time.Duration {
		pages, ok := perDoc.Load(doc)
		if !ok {
			return 0
		}
		return time.Duration(pages.(*atomic.Int64).Load()) * d
	}
	return drawn
}

func (e *env) claudeReadsAgain(t *testing.T, id int64) {
	t.Helper()
	e.jobsIdle(t)
	claude := e.alex
	claude.ViaClaude = true
	if n, _, err := e.p.Rerun(context.Background(), claude, []int64{id}, "text", 0); err != nil || n != 1 {
		t.Fatalf("rerun: %d, %v", n, err)
	}
	e.jobsIdle(t)
}

func TestWhenTheEnginesTimeIsUsedUpTheRestIsListedUnreadAndRetryReadsIt(t *testing.T) {
	e := newEnv(t, 0)
	drawn := e.eachPageTakes(maxEngineTime / 6)
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 9)...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "0|Pages 7, 8 and 9 could not be read" {
		t.Errorf("document %q, want the pages left named", got)
	}
	if got := e.pageNumbers(t, id); got != "1,2,3,4,5,6" || drawn.Load() != 6 {
		t.Errorf("pages %q of %d drawn, want each page drawn read", got, drawn.Load())
	}

	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if got := e.pageNumbers(t, id); got != "1,2,3,4,5,6,7,8,9" || drawn.Load() != 9 {
		t.Errorf("pages %q, %d drawn after a retry", got, drawn.Load())
	}
}

func TestTheEnginesTimeIsCountedOverTheRetriesOfAJob(t *testing.T) {
	e := newEnv(t, 0)
	drawn := e.eachPageTakes(maxEngineTime / 6)
	e.onReading(t, func(w http.ResponseWriter, call, _ int) bool {
		if call == 0 {
			w.WriteHeader(http.StatusInternalServerError)
		}
		return call == 0
	})
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 9)...))
	e.until(t, `SELECT COUNT(*) FROM jobs WHERE kind = 'ocr' AND state = 'queued' AND attempts = 1`, nil, "1")
	first := drawn.Load()
	e.wake(t)
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); !strings.HasSuffix(got, "could not be read") {
		t.Errorf("document %q, want the pages left named", got)
	}
	if first == 0 || drawn.Load() != 6 {
		t.Errorf("%d pages drawn at first and %d in all, want 6 in all", first, drawn.Load())
	}
}

func TestADocumentReadAgainWithNoTimeLeftKeepsItsText(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "mixed.pdf", mixedPDF(billText, billText, "Page 3", scanPage))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if e.str(t, `SELECT engine_ms > 0 FROM documents WHERE id = ?`, id) != "1" {
		t.Error("the engine's time was not stored")
	}
	text := func() string {
		return e.str(t, `SELECT group_concat(page || source || text) FROM (SELECT * FROM pages WHERE document_id = ? ORDER BY page)`, id)
	}
	was := text()
	e.exec(t, `UPDATE documents SET engine_ms = ?`, maxEngineTime.Milliseconds())

	// The restart of a document that the AI had stopped, not asked for by a person.
	e.exec(t, `INSERT INTO jobs (kind, document_id, payload, run_after, created_at, updated_at) VALUES ('extract', ?, '{"keep_blank":true}', 0, 0, 0)`, id)
	e.exec(t, `UPDATE documents SET status = 'processing'`)
	e.p.Queue.Wake()
	e.jobsIdle(t)
	e.status(t, id, "ready")
	if got := text(); got != was {
		t.Errorf("text %q, want %q", got, was)
	}

	e.claudeReadsAgain(t, id)
	e.status(t, id, "needs_look")
	if got := text(); got != was {
		t.Errorf("text %q after a forced reading, want %q", got, was)
	}
	if n := e.ocrImages(); n != 1 {
		t.Errorf("%d pictures sent, want only the first reading's", n)
	}
}
