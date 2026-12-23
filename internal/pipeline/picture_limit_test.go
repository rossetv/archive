package pipeline

import (
	"context"
	"net/http"
	"slices"
	"testing"
)

// nearLimit leaves room for no further call once the first is made.
func (e *env) nearLimit(t *testing.T) {
	t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	e.fake.duringOCR = func() {
		e.fake.duringOCR = nil
		if _, err := e.db.W.Exec(`UPDATE documents SET ai_pictures = ?`, maxDocumentPictures-1); err != nil {
			t.Error(err)
		}
	}
}

func (e *env) pictures(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT ai_pictures FROM documents WHERE id = ?`, id)
}

func TestAtThePictureLimitTheRestIsListedUnreadAndRetryReadsIt(t *testing.T) {
	e := newEnv(t, 0)
	e.nearLimit(t)
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 9)...))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "0|Pages 5, 6, 7, 8 and 9 could not be read" {
		t.Errorf("document %q, want the pages over the limit named", got)
	}
	if n, got := e.ocrImages(), e.pageNumbers(t, id); n != 4 || got != "1,2,3,4" || e.fake.classifies != 1 {
		t.Errorf("%d pictures sent, pages %q, %d classifications", n, got, e.fake.classifies)
	}

	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if got := e.pageNumbers(t, id); got != "1,2,3,4,5,6,7,8,9" {
		t.Errorf("pages %q after a retry", got)
	}
}

func TestATallPageStopsAtThePictureLimit(t *testing.T) {
	e := newEnv(t, 0)
	e.nearLimit(t)
	id := e.upload(t, "receipt.png", tallPNG(t, 9000))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "0|Page 1 could not be read" {
		t.Errorf("document %q", got)
	}
	if n := e.ocrImages(); n != 4 {
		t.Errorf("%d slices sent, want the first call only", n)
	}
}

func TestOnlyAPersonInTheAppStartsANewPictureCount(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "scans.pdf", mixedPDF(scanPage, scanPage))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if _, err := e.db.W.Exec(`UPDATE documents SET ai_pictures = ?`, maxDocumentPictures); err != nil {
		t.Fatal(err)
	}
	claude := e.alex
	claude.ViaClaude = true
	if n, _, err := e.p.Rerun(context.Background(), claude, []int64{id}, "text", 0); err != nil || n != 1 {
		t.Fatalf("rerun: %d, %v", n, err)
	}
	e.jobsIdle(t)
	e.status(t, id, "ready")
	if n, got := e.ocrImages(), e.pageNumbers(t, id); n != 2 || got != "1,2" {
		t.Errorf("%d pictures sent, pages %q, want none sent and the old text kept", n, got)
	}

	e.rerun(t, id, "text")
	e.jobsIdle(t)
	e.status(t, id, "ready")
	if n, got := e.ocrImages(), e.pictures(t, id); n != 4 || got != "2" {
		t.Errorf("%d pictures sent, count %s, want both read again from a new count", n, got)
	}
}

func TestPicturesOfRefusedAndRepeatedCallsAreCounted(t *testing.T) {
	e := newEnv(t, 0)
	sent := 0
	// A passing failure makes the job try again; then the whole page is refused.
	e.onReading(t, func(w http.ResponseWriter, call, images int) bool {
		sent += images
		switch call {
		case 0:
			w.WriteHeader(http.StatusInternalServerError)
		case 1:
			w.WriteHeader(http.StatusBadRequest)
		default:
			return false
		}
		return true
	})
	id := e.upload(t, "receipt.png", tallPNG(t, 5000))
	e.until(t, `SELECT COUNT(*) FROM jobs WHERE kind = 'ocr' AND state = 'queued' AND attempts = 1`, nil, "1")
	e.wake(t)
	e.status(t, id, "ready")
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	var got int
	if err := e.db.R.QueryRow(`SELECT ai_pictures FROM documents WHERE id = ?`, id).Scan(&got); err != nil || got != sent || sent != 12 {
		t.Errorf("counted %d of %d pictures sent, %v", got, sent, err)
	}
}
