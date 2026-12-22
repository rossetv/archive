package pipeline

import "testing"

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
	e.fake.duringClassify = func() {
		_, _ = e.db.W.Exec(`DELETE FROM pages WHERE page = 2`)
	}
	id := e.upload(t, "bill.pdf", pdfOf(billText, billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	got := e.str(t, `SELECT title || '|' || step || '|' || reason FROM documents WHERE id = ?`, id)
	if want := "Electricity bill|retry|Some pages could not be read"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
