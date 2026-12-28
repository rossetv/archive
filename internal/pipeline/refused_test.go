package pipeline

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"slices"
	"strings"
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

func TestReadablePagesBetweenRefusedEndsAreRead(t *testing.T) {
	e := newEnv(t, 0)
	// The first batch, two of its pages and the page tried ahead, which is the last.
	refuseCalls(e, t, func(call, _ int) bool { return call < 4 })
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 12)...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.pageNumbers(t, id); got != "3,4,5,6,7,8,9,10,11,12" {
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

func TestATallPageWithEverySliceRefusedIsAskedOnceForEach(t *testing.T) {
	e := newEnv(t, 0)
	calls := 0
	refuseCalls(e, t, func(call, _ int) bool { calls = call + 1; return true })
	id := e.upload(t, "receipt.png", tallPNG(t, 5000))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if n := e.counted(&calls); n != 5 {
		t.Errorf("%d reading calls, want the whole page and then each slice", n)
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
	if n := e.counted(&calls); n != 5 {
		t.Errorf("%d reading calls, want the first pages and then two further on", n)
	}
}

func TestARefusedSliceKeepsTheOthersAndRetryReadsThePageAgain(t *testing.T) {
	e := newEnv(t, 0)
	refuseCalls(e, t, func(call, _ int) bool { return call == 0 || call == 2 }) // the whole page, then its second slice
	id := e.upload(t, "receipt.png", tallPNG(t, 5000))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != "Page 1 could not be read" {
		t.Errorf("reason %q", got)
	}
	if got, n := e.pageNumbers(t, id), e.ocrImages(); got != "1" || n != 3 {
		t.Errorf("pages with text %q from %d slices, want the page kept from the other 3", got, n)
	}
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 7 {
		t.Errorf("%d slices read in all, want all 4 again", n)
	}
}

func TestATallPageReadInPartTwiceThenWhollyHoldsItsTypedFooterOnce(t *testing.T) {
	e := newEnv(t, 0)
	partly, calls := true, 0
	// The whole page and then its second slice are refused.
	refuseCalls(e, t, func(_, _ int) bool { calls++; return partly && (calls == 1 || calls == 3) })
	tall := bytes.ReplaceAll(footedScan(), []byte("[0 0 612 792]"), []byte("[0 0 200 999]"))
	id := e.upload(t, "receipt.pdf", tall)
	footers := func() int { return strings.Count(e.pageTwo(t, id), footer) }
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if n := footers(); n != 1 {
		t.Fatalf("the footer is stored %d times after a partial reading: %q", n, e.pageTwo(t, id))
	}
	e.fake.mu.Lock()
	calls = 0
	e.fake.mu.Unlock()
	e.rerun(t, id, "retry")
	e.jobsIdle(t)
	if n := footers(); n != 1 {
		t.Fatalf("the footer is stored %d times after a partial reading: %q", n, e.pageTwo(t, id))
	}
	e.fake.mu.Lock()
	partly = false
	e.fake.mu.Unlock()
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if n, got := footers(), e.pageTwo(t, id); n > 1 || !strings.Contains(got, "Scanned words") {
		t.Errorf("page after the whole reading: %q", got)
	}
}
