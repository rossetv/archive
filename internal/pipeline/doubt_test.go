package pipeline

import (
	"context"
	"net/http"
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
func TestCorrectingSomethingElseLeavesADateAskedForOrAnUnreadPageWaiting(t *testing.T) {
	for name, c := range map[string]struct {
		setUp func(*testing.T, *env)
		file  []byte
	}{
		"a date to be given": {func(_ *testing.T, e *env) { e.fake.set("date", "31/02/2026") }, pdfOf("Electricity bill from Acme Energy, total 40")},
		"unread page": {func(t *testing.T, e *env) {
			e.onReading(t, func(w http.ResponseWriter, _, _ int) bool {
				w.WriteHeader(http.StatusBadRequest)
				return true
			})
		}, mixedPDF("Electricity bill from Acme Energy, 1 March 2024", scanPage)},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 3)
			e.fake.set("confidence", "low")
			c.setUp(t, e)
			id := e.upload(t, "bill.pdf", c.file)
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
