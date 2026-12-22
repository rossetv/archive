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
