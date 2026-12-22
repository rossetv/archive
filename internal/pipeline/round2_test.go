package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/store"
)

// ocrImages is how many page images the model has been asked to read so far.
func (e *env) ocrImages() int {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	n := 0
	for _, c := range e.fake.ocrCalls {
		n += c
	}
	return n
}

func TestTypedPDFWithAShortOrBlankPageIsNotSentToOCR(t *testing.T) {
	for name, pages := range map[string][]string{
		"two full pages and a page number": {billText, billText, "Page 3 of 3"},
		"one good page and one blank":      {billText, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.upload(t, "typed.pdf", pdfOf(pages...))
			e.status(t, id, "ready")
			if n := e.ocrImages(); n != 0 {
				t.Errorf("%d page images were sent to OCR", n)
			}
			if got := e.str(t, `SELECT COUNT(*) FROM pages WHERE document_id = ? AND source = 'layer'`, id); got != fmt.Sprint(len(pages)) {
				t.Errorf("pages kept from the text layer: %s of %d", got, len(pages))
			}
		})
	}
}

func TestScanWithOneProsePageHasTheEmptyPagesRead(t *testing.T) {
	e := newEnv(t, 0)
	pages := []string{billText, "", "", "", "", "", "", "", "", ""}
	id := e.upload(t, "scan.pdf", pdfOf(pages...))
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 9 {
		t.Errorf("%d pages read by the model, want the 9 empty ones", n)
	}
	if got := e.str(t, `SELECT source FROM pages WHERE document_id = ? AND page = 1`, id); got != "layer" {
		t.Errorf("page 1 source %q", got)
	}
}

// A refused key ends a re-read; the retry after the key is fixed reads again.
func TestRetryAfterAFailedRereadReadsThePagesAgain(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)

	e.setProviderStatus(http.StatusUnauthorized)
	e.rerun(t, id, "text")
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if n := e.ocrImages(); n != 0 {
		t.Fatalf("a refused key still read %d pages", n)
	}

	e.setProviderStatus(0)
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 1 {
		t.Errorf("%d pages read after the retry, want 1", n)
	}
	if got := e.str(t, `SELECT source FROM pages WHERE document_id = ? AND page = 1`, id); got != "ai" {
		t.Errorf("page source %q, want ai", got)
	}
	if got := e.str(t, `SELECT (SELECT COUNT(*) FROM reread) + (SELECT COUNT(*) FROM reread_pages)`); got != "0" {
		t.Errorf("a finished re-read left %s rows behind", got)
	}
}

func TestRereadResumesAfterTheLastPageStaged(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "scan.pdf", pdfOf("", "", "", "", ""))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	before := e.ocrImages()

	// The first call (4 pages) works and the one for page 5 fails.
	e.fake.mu.Lock()
	e.fake.duringOCR = func() { e.fake.status = http.StatusServiceUnavailable }
	e.fake.mu.Unlock()
	e.rerun(t, id, "text")
	e.until(t, `SELECT state || ':' || (last_error <> '') FROM jobs WHERE kind = 'ocr' AND state = 'queued'`, nil, "queued:1")
	if got := e.str(t, `SELECT COUNT(*) FROM reread_pages WHERE document_id = ?`, id); got != "4" {
		t.Fatalf("staged pages %s, want 4", got)
	}
	if got := e.str(t, `SELECT COUNT(*) FROM pages WHERE document_id = ? AND text <> ''`, id); got != "5" {
		t.Errorf("the old pages changed before the re-read finished: %s", got)
	}

	e.fake.mu.Lock()
	e.fake.duringOCR, e.fake.status = nil, 0
	e.fake.mu.Unlock()
	e.wake(t)
	e.status(t, id, "ready")
	if n := e.ocrImages() - before; n != 5 {
		t.Errorf("%d pages read for a 5 page re-read", n)
	}
	if got := e.str(t, `SELECT (SELECT COUNT(*) FROM reread) + (SELECT COUNT(*) FROM reread_pages)`); got != "0" {
		t.Errorf("a finished re-read left %s rows behind", got)
	}
}

func TestNewRereadAndDeletingTheDocumentDropStagedPages(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	stage := func() {
		t.Helper()
		if _, err := e.db.W.Exec(`INSERT OR IGNORE INTO reread (document_id, started_at) VALUES (?, 1)`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.W.Exec(`INSERT OR REPLACE INTO reread_pages (document_id, page, text) VALUES (?, 1, 'old')`, id); err != nil {
			t.Fatal(err)
		}
	}
	stage()
	e.setProviderStatus(http.StatusUnauthorized)
	e.rerun(t, id, "text")
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT COUNT(*) FROM reread_pages`); got != "0" {
		t.Errorf("a new re-read kept %s staged pages", got)
	}
	stage()
	if _, err := e.db.W.Exec(`DELETE FROM documents WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT (SELECT COUNT(*) FROM reread) + (SELECT COUNT(*) FROM reread_pages)`); got != "0" {
		t.Errorf("deleting the document left %s rows behind", got)
	}
}

func TestOnlyErrorsThatNameTheFileAreLimitedToFewTries(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'a@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home')`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at) VALUES (1, 1, 1, '` + strings.Repeat("a", 64) + `', 'upload', 1, 1)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name string
		err  error
		want int // attempts made when the job gave up; 0 means it was still retrying
	}{
		{"file problem", fileProblem(errors.New("bad page")), 3},
		{"engine start", errors.New("pdf: start pdfium: out of memory"), 0},
		{"engine shut down", fileProblem(pdf.ErrClosed), 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := jobs.NewQueue(d)
			if _, err := d.W.Exec(`DELETE FROM jobs`); err != nil {
				t.Fatal(err)
			}
			var calls, failedAt atomic.Int32
			r := &jobs.Runner{Queue: q, Workers: 1,
				OnFailed: func(jobs.Job, error) { failedAt.Store(calls.Load()) },
				Handlers: map[string]jobs.Handler{"k": func(context.Context, jobs.Job) error { calls.Add(1); return c.err }}}
			rctx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- r.Run(rctx) }()
			defer func() { cancel(); <-done }()
			if _, err := q.Enqueue(ctx, nil, 1, "k", nil); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && failedAt.Load() == 0; time.Sleep(5 * time.Millisecond) {
				if _, err := d.W.Exec(`UPDATE jobs SET run_after = 0 WHERE state = 'queued'`); err != nil {
					t.Fatal(err)
				}
				q.Wake()
				if calls.Load() >= 5 {
					break
				}
			}
			if int(failedAt.Load()) != c.want {
				t.Errorf("job failed after %d attempts, want %d (0 = still retrying after %d)", failedAt.Load(), c.want, calls.Load())
			}
		})
	}
}

func TestAnImageThatWillNotDecodeIsAFileProblem(t *testing.T) {
	e := newEnv(t, 0)
	data := append([]byte{0xff, 0xd8, 0xff, 0xe0}, []byte(strings.Repeat("not really a picture", 20))...)
	id := e.upload(t, "broken.jpg", data)
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && e.str(t, `SELECT status FROM documents WHERE id = ?`, id) != "needs_look"; time.Sleep(20 * time.Millisecond) {
		e.wake(t) // the retries wait out their schedule otherwise
	}
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT attempts FROM jobs WHERE kind = 'ocr'`); got != "3" {
		t.Errorf("attempts %s, want 3", got)
	}
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != "This file could not be read" {
		t.Errorf("reason %q", got)
	}
}

var personDates = []struct {
	name string
	set  func(t *testing.T, e *env, id int64)
	date string
}{
	{"set by a person", func(t *testing.T, e *env, id int64) {
		d := "2020-05-06"
		if _, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{Date: &d}); err != nil {
			t.Fatal(err)
		}
	}, "2020-05-06"},
	{"marked as none", func(t *testing.T, e *env, id int64) {
		if _, err := e.db.W.Exec(`UPDATE documents SET status = 'needs_look', step = 'date', doc_date = NULL WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := store.New(e.db).NoDate(context.Background(), e.alex, id); err != nil {
			t.Fatal(err)
		}
	}, ""},
}

func TestReclassifyKeepsADateAPersonSetOrMarkedAsNone(t *testing.T) {
	for _, c := range personDates {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "ready")
			e.jobsIdle(t)
			c.set(t, e, id)
			// The mask is cleared, as it could be after an undo, so only the history shows the edit.
			if _, err := e.db.W.Exec(`UPDATE documents SET set_by_person = 0 WHERE id = ?`, id); err != nil {
				t.Fatal(err)
			}
			e.fake.set("date", "2031-01-01")
			e.rerun(t, id, "classify")
			e.until(t, `SELECT COUNT(*) FROM jobs WHERE document_id = ? AND state IN ('queued','running')`, []any{id}, "0")
			if got := e.str(t, `SELECT coalesce(doc_date, '') FROM documents WHERE id = ?`, id); got != c.date {
				t.Errorf("date %q, want %q", got, c.date)
			}
			if got := e.str(t, `SELECT step FROM documents WHERE id = ?`, id); got == "date" {
				t.Errorf("the document was reopened for a date")
			}
		})
	}
}

func TestReclassifyDoesNotAskForADateThatWasSetWhenTheModelHasNone(t *testing.T) {
	for _, c := range personDates {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "ready")
			e.jobsIdle(t)
			c.set(t, e, id)
			e.fake.set("date", "")
			e.fake.set("confidence", "low")
			e.rerun(t, id, "classify")
			e.until(t, `SELECT COUNT(*) FROM jobs WHERE document_id = ? AND state IN ('queued','running')`, []any{id}, "0")
			if got := e.str(t, `SELECT step FROM documents WHERE id = ?`, id); got == "date" {
				t.Errorf("the document waits on a date that a person settled")
			}
		})
	}
}

type brokenEngine struct{}

func (brokenEngine) Open(context.Context, string) (*pdf.Doc, error) {
	return nil, errors.New("pdf: start pdfium: out of memory")
}

// The engine failing to start says nothing about the file, so reading and
// OCR keep retrying instead of giving up after a few tries.
func TestEngineThatWillNotStartIsRetriedByReadingAndOCR(t *testing.T) {
	e := newEnvWith(t, 0, brokenEngine{})
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	if _, err := e.p.Queue.Enqueue(context.Background(), nil, id, KindOCR, nil); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{KindExtract, KindOCR} {
		q := `SELECT state || ':' || (attempts > 4) FROM jobs WHERE kind = ?`
		var got string
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && got != "queued:1" && got != "failed:1" && got != "failed:0"; time.Sleep(10 * time.Millisecond) {
			e.wake(t)
			got = e.str(t, q, kind)
		}
		if got != "queued:1" {
			t.Errorf("%s job after repeated start failures: %s, want it still queued for another try", kind, got)
		}
	}
}

// A re-read that failed leaves its marker; once the document is read some
// other way, a later Retry for an unrelated failure must not read it by AI.
func TestStaleRereadMarkerDoesNotMakeALaterRetryReadByAI(t *testing.T) {
	for _, c := range []struct {
		name         string
		classifyFail bool
	}{
		{"classify works then something else fails", false},
		{"classify itself fails", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "ready")
			e.jobsIdle(t)

			e.setProviderStatus(http.StatusUnauthorized)
			e.rerun(t, id, "text")
			e.status(t, id, "needs_look")
			e.jobsIdle(t)
			e.setProviderStatus(0)

			if c.classifyFail {
				e.setProviderStatus(http.StatusUnauthorized)
			}
			e.rerun(t, id, "classify")
			if !c.classifyFail {
				e.status(t, id, "ready")
				e.jobsIdle(t)
				e.setProviderStatus(http.StatusUnauthorized)
				e.rerun(t, id, "classify")
			}
			e.status(t, id, "needs_look")
			e.jobsIdle(t)

			e.setProviderStatus(0)
			e.rerun(t, id, "retry")
			e.status(t, id, "ready")
			if n := e.ocrImages(); n != 0 {
				t.Errorf("the retry read %d pages by AI", n)
			}
			if got := e.str(t, `SELECT source FROM pages WHERE document_id = ? AND page = 1`, id); got != "layer" {
				t.Errorf("page source %q, want the text layer kept", got)
			}
		})
	}
}

type failingEngine struct{}

func (failingEngine) Open(context.Context, string) (*pdf.Doc, error) {
	return nil, pdf.ErrFailed
}

// Unlike an engine that will not start, one that breaks down on a file is the
// file's doing, so reading and OCR give up after a few tries.
func TestEngineFailingOnAFileIsGivenUpByReadingAndOCR(t *testing.T) {
	e := newEnvWith(t, 0, failingEngine{})
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	if _, err := e.p.Queue.Enqueue(context.Background(), nil, id, KindOCR, nil); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{KindExtract, KindOCR} {
		q := `SELECT state || ':' || attempts FROM jobs WHERE kind = ?`
		var got string
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && got != "failed:3"; time.Sleep(10 * time.Millisecond) {
			e.wake(t)
			got = e.str(t, q, kind)
		}
		if got != "failed:3" {
			t.Errorf("%s job: %s, want it given up after three tries", kind, got)
		}
	}
}

type engineWithout struct{ err error }

func (e engineWithout) Open(context.Context, string) (*pdf.Doc, error) { return nil, e.err }

func TestAMissingFileIsReportedAtOnce(t *testing.T) {
	e := newEnvWith(t, 0, engineWithout{&fs.PathError{Op: "stat", Path: "scan", Err: fs.ErrNotExist}})
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.until(t, `SELECT status || ':' || reason FROM documents WHERE id = ?`, []any{id}, "needs_look:This file could not be read")
	if got := e.str(t, `SELECT group_concat(attempts) FROM jobs WHERE document_id = ?`, id); got != "1" {
		t.Errorf("tries: %s, want one", got)
	}
}

// slowFirst fails with ErrTooSlow the first time page is asked for.
func slowFirst[T any](page int, ask func(*pdf.Doc, context.Context, int) (T, error)) func(*pdf.Doc, context.Context, int) (T, error) {
	var once sync.Once
	return func(d *pdf.Doc, ctx context.Context, n int) (out T, err error) {
		if n == page {
			once.Do(func() { err = pdf.ErrTooSlow })
		}
		if err != nil {
			return out, err
		}
		return ask(d, ctx, n)
	}
}

func TestAPageSlowAtABusyMomentIsFiledByTheNextTry(t *testing.T) {
	for name, c := range map[string]struct {
		pages []string
		busy  func(p *Pipeline)
		reads int
	}{
		"its text":               {[]string{billText, billText}, func(p *Pipeline) { p.pageText = slowFirst(2, p.pageText) }, 0},
		"the look for a scan":    {[]string{billText, ""}, func(p *Pipeline) { p.hasImage = slowFirst(2, p.hasImage) }, 0},
		"its picture to be read": {[]string{scanPage, scanPage, scanPage}, func(p *Pipeline) { p.pageImages = slowFirst(2, p.pageImages) }, 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			c.busy(e.p)
			id := e.upload(t, "scan.pdf", mixedPDF(c.pages...))
			var got string
			for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && got != "ready" && got != "needs_look"; time.Sleep(10 * time.Millisecond) {
				e.wake(t)
				got = e.str(t, `SELECT status FROM documents WHERE id = ?`, id)
			}
			if missed := e.str(t, `SELECT missed_pages FROM documents WHERE id = ?`, id); got != "ready" || missed != "[]" {
				t.Errorf("%s with pages %s missed, want it ready with none", got, missed)
			}
			if n := e.ocrImages(); n != c.reads {
				t.Errorf("%d page images read by AI, want %d", n, c.reads)
			}
		})
	}
}

func TestTriesLostToAnOutageDoNotUseUpThoseOfASlowPage(t *testing.T) {
	e := newEnv(t, 0)
	images, slow := e.p.pageImages, new(atomic.Bool)
	e.p.pageImages = func(d *pdf.Doc, ctx context.Context, n int) ([][]byte, error) {
		if n == 2 && slow.CompareAndSwap(true, false) {
			return nil, pdf.ErrTooSlow
		}
		return images(d, ctx, n)
	}
	e.setProviderStatus(http.StatusServiceUnavailable)
	id := e.upload(t, "scan.pdf", mixedPDF(scanPage, scanPage))
	reach := func(q, want string) {
		t.Helper()
		var got string
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && got != want; time.Sleep(10 * time.Millisecond) {
			e.wake(t)
			got = e.str(t, q, id)
		}
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	reach(`SELECT COALESCE(MAX(attempts >= 4), 0) FROM jobs WHERE document_id = ? AND kind = 'ocr'`, "1")
	slow.Store(true)
	e.setProviderStatus(0)
	reach(`SELECT status || ' ' || missed_pages FROM documents WHERE id = ?`, "ready []")
}
