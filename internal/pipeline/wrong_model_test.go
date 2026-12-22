package pipeline

import (
	"net/http"
	"slices"
	"testing"
)

func TestAWrongReadingModelStopsADocumentWithATypedPageEarly(t *testing.T) {
	e := newEnv(t, 0)
	calls := 0
	e.onReading(t, func(w http.ResponseWriter, _, _ int) bool {
		calls++
		w.WriteHeader(http.StatusNotFound)
		return true
	})
	pages := append([]string{billText}, slices.Repeat([]string{scanPage}, 12)...)
	id := e.upload(t, "scans.pdf", mixedPDF(pages...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	got := e.str(t, `SELECT ai_blocked || '|' || reason FROM documents WHERE id = ?`, id)
	if got != "1|OpenAI rejected the request (HTTP 404)" {
		t.Errorf("document %q, want it stopped by the AI with the provider's refusal", got)
	}
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	if calls != 5 { // the first batch, then each of its pages
		t.Errorf("%d reading calls, want the first pages only", calls)
	}
}
