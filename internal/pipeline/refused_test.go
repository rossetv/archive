package pipeline

import (
	"net/http"
	"slices"
	"testing"
)

// refuseCalls refuses the reading calls for which refused answers true, as for
// a request the model will not take.
func refuseCalls(e *env, t *testing.T, refused func(call, images int) bool) {
	e.onReading(t, func(w http.ResponseWriter, call, images int) bool {
		if !refused(call, images) {
			return false
		}
		w.WriteHeader(http.StatusBadRequest)
		return true
	})
}

func TestPagesRefusedFirstDoNotStopTheOnesReadableAfter(t *testing.T) {
	e := newEnv(t, 0)
	refuseCalls(e, t, func(call, _ int) bool { return call < 5 }) // the first batch and each of its pages
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 8)...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "0|Pages 1, 2, 3 and 4 could not be read" {
		t.Errorf("document %q, want it filed naming the pages missing", got)
	}
	if got := e.pageNumbers(t, id); got != "5,6,7,8" {
		t.Errorf("pages with text %q, want the last four", got)
	}
}
