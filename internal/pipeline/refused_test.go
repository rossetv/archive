package pipeline

import (
	"bytes"
	"image"
	"image/png"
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
	refuseCalls(e, t, func(call, _ int) bool { return call < 3 }) // the first batch and two of its pages
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 8)...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "0|Pages 1 and 2 could not be read" {
		t.Errorf("document %q, want it filed naming the pages missing", got)
	}
	if got := e.pageNumbers(t, id); got != "3,4,5,6,7,8" {
		t.Errorf("pages with text %q, want all but the first two", got)
	}
}

func TestATallPageRefusedInOneCallIsReadASliceAtATime(t *testing.T) {
	e := newEnv(t, 0)
	refuseCalls(e, t, func(_, images int) bool { return images > 1 })
	id := e.upload(t, "receipt.png", tallPNG(t, 5000))
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 4 {
		t.Errorf("%d slices read, want each of the 4 once", n)
	}
}

func TestATallPageWithEverySliceRefusedIsAskedOnlyOnceMore(t *testing.T) {
	e := newEnv(t, 0)
	calls := 0
	refuseCalls(e, t, func(call, _ int) bool { calls = call + 1; return true })
	id := e.upload(t, "receipt.png", tallPNG(t, 5000))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if n := e.counted(&calls); n != 2 {
		t.Errorf("%d reading calls, want the whole page and then one slice", n)
	}
}

func tallPNG(t *testing.T, height int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 400, height))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestATallPageTrashedHalfWayIsFinishedBeforeItWaits(t *testing.T) {
	e := newEnv(t, 0)
	e.fake.duringOCR = func() { e.trashAll(t) }
	id := e.upload(t, "receipt.png", tallPNG(t, 9000))
	e.waiting(t, id, KindClassify)
	e.fake.mu.Lock()
	e.fake.duringOCR = nil
	e.fake.mu.Unlock()
	e.restore(t, id)
	e.status(t, id, "ready")
	ocr, _, _ := e.calls()
	if len(ocr) < 2 || e.ocrImages() != 6 {
		t.Errorf("images per call %v, want each of the 6 slices once over several calls", ocr)
	}
}

func TestAModelThatRefusesEveryCallIsNotAskedForEveryPageOfAScan(t *testing.T) {
	e := newEnv(t, 0)
	calls := 0
	refuseCalls(e, t, func(call, _ int) bool { calls = call + 1; return true })
	id := e.upload(t, "scans.pdf", mixedPDF(append([]string{billText}, slices.Repeat([]string{scanPage}, 12)...)...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != "Pages 2, 3, 4, 5, 6, 7, 8, 9 and 4 more could not be read" {
		t.Errorf("reason %q", got)
	}
	if n := e.counted(&calls); n != 4 {
		t.Errorf("%d reading calls, want the first pages and then one further on", n)
	}
}
