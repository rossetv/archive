package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
)

// onReading puts answer in front of the fake model's page reading: it is told
// how many reading calls came before and how many images this one holds, and
// says whether it dealt with the request itself.
func (e *env) onReading(t *testing.T, answer func(w http.ResponseWriter, call, images int) bool) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if n := bytes.Count(body, []byte("input_image")); n > 0 {
			e.fake.mu.Lock()
			handled := answer(w, calls, n)
			calls++
			e.fake.mu.Unlock()
			if handled {
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		e.fake.serve(w, r)
	}))
	t.Cleanup(srv.Close)
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
}

// refuseSecondPage refuses a call with several images, and the second of the
// single-page calls that follow it.
func refuseSecondPage(w http.ResponseWriter, call, images int) bool {
	if call == 0 || call == 2 {
		w.WriteHeader(http.StatusBadRequest)
		return true
	}
	return false
}

func (e *env) pageNumbers(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT group_concat(page) FROM (SELECT page FROM pages WHERE document_id = ? AND text <> '' ORDER BY page)`, id)
}

func TestARefusedPageDoesNotBlockTheOthers(t *testing.T) {
	e := newEnv(t, 0)
	e.onReading(t, refuseSecondPage)
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 5)...))
	e.jobsIdle(t)
	if got := e.pageNumbers(t, id); got != "1,3,4,5" {
		t.Fatalf("pages with text %q, want all but the second", got)
	}
}

func TestADocumentWithEveryPageRefusedSaysWhy(t *testing.T) {
	e := newEnv(t, 0)
	e.onReading(t, func(w http.ResponseWriter, _, _ int) bool {
		w.WriteHeader(http.StatusBadRequest)
		return true
	})
	id := e.upload(t, "scans.pdf", mixedPDF(scanPage, scanPage))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); !strings.Contains(got, "HTTP 400") {
		t.Fatalf("reason %q, want the provider's refusal", got)
	}
}

func TestARereadKeepsTheOldTextOfAPageItCannotRead(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "scans.pdf", mixedPDF(slices.Repeat([]string{scanPage}, 3)...))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	e.onReading(t, refuseSecondPage)
	e.rerun(t, id, "text")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT text FROM pages WHERE document_id = ? AND page = 2`, id); got != "Scanned words on page 2 of this call" {
		t.Fatalf("page 2 text %q, want the text of the first reading", got)
	}
}

func TestRetryReadsPagesThatCameBackBlank(t *testing.T) {
	for name, answer := range map[string]string{"empty": "", "only spaces": " \n "} {
		t.Run(name, func(t *testing.T) { retryReadsABlankPage(t, answer) })
	}
}

func retryReadsABlankPage(t *testing.T, answer string) {
	e := newEnv(t, 0)
	e.onReading(t, func(w http.ResponseWriter, call, _ int) bool {
		if call > 0 {
			return false
		}
		text, _ := json.Marshal(map[string]any{"pages": []any{map[string]any{"page": 1, "text": answer}}})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
			"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}})
		return true
	})
	id := e.upload(t, "photo.jpg", jpegPhoto())
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
}

func TestAPageThePDFEngineCannotOpenIsSkipped(t *testing.T) {
	e := newEnv(t, 0)
	data := bytes.Replace(pdfOf(billText, billText), []byte("6 0 R ]"), []byte("99 0 R]"), 1)
	if bytes.Equal(data, pdfOf(billText, billText)) {
		t.Fatal("the second page was not removed")
	}
	id := e.upload(t, "damaged.pdf", data)
	e.jobsIdle(t)
	if got := e.pageNumbers(t, id); got != "1" {
		t.Fatalf("pages with text %q, want the first", got)
	}
}

func TestATallScreenshotIsReadInSlicesAsOnePage(t *testing.T) {
	e := newEnv(t, 0)
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 400, 5000))); err != nil {
		t.Fatal(err)
	}
	id := e.upload(t, "receipt.png", b.Bytes())
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 4 {
		t.Errorf("%d images read, want 4 slices", n)
	}
	if got := e.pageNumbers(t, id); got != "1" {
		t.Errorf("pages %q, want the slices joined into one", got)
	}
}
