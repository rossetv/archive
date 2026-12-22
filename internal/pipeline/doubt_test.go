package pipeline

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/store"
)

func TestCorrectingWhatTheAIDoubtedSettlesTheDocument(t *testing.T) {
	e := newEnv(t, 3)
	e.fake.set("confidence", "low")
	id := e.upload(t, "bill.pdf", pdfOf("Electricity bill from Acme Energy, 1 March 2024, total 40"))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	title := "Winter electricity bill"
	doc, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Status != "ready" {
		t.Errorf("status %q", doc.Status)
	}
}

// A doubt is only about details that were read: a missing field or an unread
// page is not answered by correcting something else.
func TestCorrectingSomethingElseLeavesAMissingDateOrUnreadPageWaiting(t *testing.T) {
	for name, c := range map[string]struct {
		setUp func(*env)
		pages []string
	}{
		"no date": {func(e *env) { e.fake.set("date", "") }, []string{"Electricity bill from Acme Energy, total 40"}},
		"unread page": {func(e *env) {
			e.fake.duringClassify = func() {
				_, _ = e.db.W.Exec("DELETE FROM pages WHERE page = 2")
				_, _ = e.db.W.Exec(`UPDATE documents SET missed_pages = '[2]'`)
			}
		}, []string{"Electricity bill from Acme Energy, 1 March 2024", "Page two of the bill, total 40"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 3)
			e.fake.set("confidence", "low")
			c.setUp(e)
			id := e.upload(t, "bill.pdf", pdfOf(c.pages...))
			e.status(t, id, "needs_look")
			e.jobsIdle(t)
			title := "Winter electricity bill"
			doc, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{Title: &title})
			if err != nil {
				t.Fatal(err)
			}
			if doc.Status != "needs" {
				t.Errorf("status %q", doc.Status)
			}
		})
	}
}

func TestWhatTheAIWasUnsureOfIsKeptForTheReviewAndPlaced(t *testing.T) {
	e := newEnv(t, 3)
	e.fake.set("confidence", "low")
	e.fake.set("doubts", []map[string]any{{"field": "sender", "why": "two names", "printed": "Acme Energy", "others": []map[string]string{{"value": "Acme Supply", "printed": "Acme Supply"}}}})
	id := e.upload(t, "bill.pdf", pdfOf("Electricity bill from Acme Energy and Acme Supply, 1 March 2024, total 40"))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	r, err := store.New(e.db).Review(context.Background(), e.alex, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Cause != "doubt" || len(r.Doubts) != 1 || r.Doubts[0].Field != "sender" || len(r.Doubts[0].Others) != 1 || r.Doubts[0].Others[0].Page != 1 {
		t.Errorf("review = %+v", r)
	}
}
