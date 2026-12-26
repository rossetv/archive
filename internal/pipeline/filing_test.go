package pipeline

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/store"
)

func TestADateThatCannotBeTrueIsNotStoredAndAsksForALook(t *testing.T) {
	for name, date := range map[string]string{"far future": "2062-01-01", "unreadable": "01/03/2026"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 3)
			e.fake.set("date", date)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "needs_look")
			e.jobsIdle(t)
			got := e.str(t, `SELECT coalesce(doc_date, 'none') || '|' || step || '|' || reason FROM documents WHERE id = ?`, id)
			if want := "none|date|The date on this document could not be used"; got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestADocumentWithNoDateWaitsUntilAPersonSaysItHasNone(t *testing.T) {
	ctx := context.Background()
	travel := anID{"field": "tag", "why": "It names a trip once", "printed": "", "others": []any{}}
	for name, c := range map[string]struct {
		doubts []any
		settle func(*store.Store, *env, int64) (api.DocumentResponse, error)
	}{
		"it has no date": {[]any{}, func(s *store.Store, e *env, id int64) (api.DocumentResponse, error) { return s.NoDate(ctx, e.alex, id) }},
		"accepted as it is, with a tag doubted": {[]any{travel}, func(s *store.Store, e *env, id int64) (api.DocumentResponse, error) {
			return s.Confirm(ctx, e.alex, id)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 3)
			e.exec(t, `UPDATE attributes SET ask = 1 WHERE key = 'tag'`)
			e.fake.set("date", "")
			e.fake.set("tags", []string{"Travel"})
			e.fake.set("doubts", c.doubts)
			id := e.file(t, "A recipe for bread")
			r := e.review(t, id)
			if r.Cause != "no_date" || r.Reason != "The date is missing" || len(r.Doubts) != 1+len(c.doubts) ||
				r.Doubts[0].Field != "date" || r.Doubts[0].Why != "The date is missing" {
				t.Fatalf("review = %+v", r)
			}
			if doc, err := c.settle(store.New(e.db), e, id); err != nil || doc.Status != "ready" {
				t.Fatalf("settled: %v, status %q", err, doc.Status)
			}
			e.fake.set("doubts", []any{})
			e.rerun(t, id, "classify")
			e.jobsIdle(t)
			if got := e.str(t, `SELECT status FROM documents WHERE id = ?`, id); got != "ready" {
				t.Errorf("read again, it is %q", got)
			}
		})
	}
}

func TestACollectionHandedBackToTheRulesWhileFilingIsFiledAgainAtOnce(t *testing.T) {
	// One attempt only, so that waiting for another try would fail the document.
	e := newEnv(t, 1)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	bit := int64(classify.FieldCollection)
	if _, err := e.db.W.Exec(`UPDATE documents SET set_by_person = ?`, bit); err != nil {
		t.Fatal(err)
	}
	e.fake.mu.Lock()
	e.fake.duringClassify = func() {
		_, _ = e.db.W.Exec(`UPDATE documents SET set_by_person = 0`)
	}
	e.fake.mu.Unlock()
	e.rerun(t, id, "classify")
	e.jobsIdle(t)
	e.status(t, id, "ready")
	if _, classified, _ := e.calls(); classified != 3 {
		t.Errorf("%d classify calls, want one at upload and two for this run", classified)
	}
}

func TestAnImpossibleDateFromAnEarlierReadingIsCleared(t *testing.T) {
	e := newEnv(t, 3)
	e.fake.set("date", "")
	e.fake.duringClassify = func() {
		_, _ = e.db.W.Exec(`UPDATE documents SET doc_date = '2062-01-01'`)
	}
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	if got := e.str(t, `SELECT coalesce(doc_date, 'none') FROM documents WHERE id = ?`, id); got != "none" {
		t.Fatalf("date = %q", got)
	}
}

func TestADocumentWithAnUnreadPageIsFiledAndMarked(t *testing.T) {
	e := newEnv(t, 3)
	refuseCalls(e, t, func(int, int) bool { return true })
	id := e.upload(t, "bill.pdf", mixedPDF(billText, scanPage))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	got := e.str(t, `SELECT title || '|' || step || '|' || reason FROM documents WHERE id = ?`, id)
	if want := "Electricity bill|retry|Page 2 could not be read"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
