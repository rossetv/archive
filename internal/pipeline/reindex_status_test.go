package pipeline

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/jobs"
)

func TestATrashedDocumentsQueuedEmbeddingIsNotARebuild(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "a.pdf", pdfOf(billText))
	other := e.upload(t, "b.pdf", pdfOf(billText+" again"))
	e.status(t, id, "ready")
	e.status(t, other, "ready")
	e.jobsIdle(t)
	e.exec(t, `DELETE FROM embeddings WHERE document_id = ?`, id)
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, other)
	e.exec(t, `INSERT INTO jobs (document_id, kind, run_after, created_at, updated_at) VALUES (?, ?, ?, 1, 1)`, other, KindEmbed, jobs.Parked)

	st, err := e.p.ReindexStatus(context.Background())
	if err != nil || st.Running {
		t.Errorf("reindex status %+v, %v: nothing outside the Trash is being rebuilt", st, err)
	}
}
