package pipeline

import (
	"net/http"
	"slices"
	"testing"
)

// refuseEveryPage is a reading model that does not exist; it counts the calls.
func refuseEveryPage(e *env, t *testing.T) *int {
	calls := new(int)
	e.onReading(t, func(w http.ResponseWriter, _, _ int) bool {
		*calls++
		w.WriteHeader(http.StatusNotFound)
		return true
	})
	return calls
}

func (e *env) stoppedAs(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT ai_blocked || '|' || reason FROM documents WHERE id = ?`, id)
}

func (e *env) counted(n *int) int {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return *n
}

func TestAWrongReadingModelStopsAScanAfterItsFirstPages(t *testing.T) {
	e := newEnv(t, 0)
	calls := refuseEveryPage(e, t)
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 12)...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "1|OpenAI rejected the request (HTTP 404)" {
		t.Errorf("document %q, want it stopped by the AI with the provider's refusal", got)
	}
	if n := e.counted(calls); n != 1 {
		t.Errorf("%d reading calls, want one", n)
	}
}

func TestATypedPageIsStillFiledWhenEveryScannedPageIsRefused(t *testing.T) {
	e := newEnv(t, 0)
	calls := refuseEveryPage(e, t)
	pages := append([]string{billText}, slices.Repeat([]string{scanPage}, 12)...)
	id := e.upload(t, "scans.pdf", mixedPDF(pages...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "1|Pages 2, 3, 4, 5, 6, 7, 8, 9 and 4 more could not be read" {
		t.Errorf("document %q, want it filed with pages missing", got)
	}
	if got := e.str(t, `SELECT title FROM documents WHERE id = ?`, id); got != "Electricity bill" {
		t.Errorf("title %q, want it filed from the typed page", got)
	}
	if n := e.counted(calls); n != 1 {
		t.Errorf("%d reading calls, want one", n)
	}
}

func TestRetryingARefusedPageLeavesTheDocumentFiled(t *testing.T) {
	e := newEnv(t, 0)
	// Page 7: its batch is refused, then it is refused on its own.
	e.onReading(t, func(w http.ResponseWriter, call, _ int) bool {
		if call == 1 || call == 4 || call > 6 {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		return false
	})
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 10)...))
	e.status(t, id, "needs_look")
	e.rerun(t, id, "retry")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "0|Page 7 could not be read" {
		t.Errorf("document %q, want it filed with a page missing", got)
	}
	if got := e.pageNumbers(t, id); got != "1,2,3,4,5,6,8,9,10" {
		t.Errorf("pages with text %q, want all but the seventh", got)
	}
}

func TestSavingTheSettingsReadsThePagesAWrongModelLeftMissing(t *testing.T) {
	e := newEnv(t, 0)
	e.set.OnChange = e.p.SettingsChanged
	wrong := true
	e.onReading(t, func(w http.ResponseWriter, _, _ int) bool {
		if wrong {
			w.WriteHeader(http.StatusNotFound)
		}
		return wrong
	})
	id := e.upload(t, "scans.pdf", mixedPDF(billText, scanPage))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)

	if got := e.stoppedAs(t, id); got != "1|Page 2 could not be read" {
		t.Fatalf("document %q, want it filed and due a restart", got)
	}

	e.fake.mu.Lock()
	wrong = false
	e.fake.mu.Unlock()
	e.save(t)
	e.status(t, id, "ready")
	if got := e.pageNumbers(t, id); got != "1,2" {
		t.Errorf("pages with text %q", got)
	}
}
