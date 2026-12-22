package pipeline

import (
	"testing"

	"github.com/rossetv/archive/internal/classify"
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
