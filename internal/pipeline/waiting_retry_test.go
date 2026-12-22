package pipeline

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/jobs"
)

func TestRetryingAWaitingDocumentWithNoEmbeddingRunsTheRulesAgain(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	e.exec(t, `INSERT INTO collections (id, name) VALUES (9, 'Health')`)
	e.exec(t, `INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'ai', 'medical letters', 9)`)
	e.exec(t, `UPDATE documents SET awaiting_rules = 1, status = 'needs_look', step = 'retry'`)
	e.exec(t, `DELETE FROM embeddings`)
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT awaiting_rules FROM documents WHERE id = ?`, id); got != "0" {
		t.Errorf("Ready while still waiting for the rules")
	}
}

func TestEmbeddingDoesNotMarkADocumentStillWaitingForTheRulesReady(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	e.exec(t, `UPDATE documents SET awaiting_rules = 1, status = 'processing'`)
	if err := e.p.embed(context.Background(), jobs.Job{DocumentID: id, Kind: KindEmbed}); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT status || '|' || step || '|' || reason FROM documents`); got != "needs_look|collection|Choose a collection" {
		t.Errorf("document %q", got)
	}
}
