package pipeline

import (
	"context"
	"database/sql"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/store"
)

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if err := e.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(q, args...)
		return err
	}); err != nil {
		t.Error(err) // Error, not Fatal: the fake provider calls this from its own goroutine
	}
}

func (e *env) trashAll(t *testing.T) { e.exec(t, `UPDATE documents SET trashed_at = 1`) }

// waiting waits for the document's job of this kind to be set aside.
func (e *env) waiting(t *testing.T, id int64, kind string) {
	t.Helper()
	e.until(t, `SELECT state || ' ' || attempts || ' ' || (run_after = ?) FROM jobs WHERE document_id = ? AND kind = ? ORDER BY id DESC LIMIT 1`,
		[]any{jobs.Parked, id, kind}, "queued 0 1")
}

// restore takes the document out of the Trash.
func (e *env) restore(t *testing.T, id int64) {
	t.Helper()
	p := e.alex
	p.Perms |= authz.Restore
	st := store.New(e.db)
	st.Wake = e.p.Queue.Wake
	if err := st.Restore(context.Background(), p, id); err != nil {
		t.Fatal(err)
	}
}

func (e *env) calls() (ocr []int, classifies, embeds int) {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return append([]int(nil), e.fake.ocrCalls...), e.fake.classifies, len(e.fake.embedModels)
}

func TestATrashedScanStopsBeingReadAndCarriesOnWhenRestored(t *testing.T) {
	e := newEnv(t, 0)
	e.fake.duringOCR = func() { e.trashAll(t) }
	id := e.upload(t, "scan.pdf", pdfOf("", "", "", "", "", ""))
	e.waiting(t, id, KindOCR)

	if ocr, classifies, _ := e.calls(); len(ocr) != 1 || classifies != 0 {
		t.Fatalf("calls for a trashed document: OCR %v, classify %d", ocr, classifies)
	}
	e.fake.mu.Lock()
	e.fake.duringOCR = nil
	e.fake.mu.Unlock()
	e.restore(t, id)
	e.status(t, id, "ready")
	if ocr, _, _ := e.calls(); len(ocr) != 2 || ocr[1] != 2 {
		t.Errorf("pages per OCR call %v, want the two unread pages only", ocr)
	}
}

func TestADocumentTrashedWhileBeingFiledIsNotEmbeddedUntilRestored(t *testing.T) {
	e := newEnv(t, 0)
	e.fake.duringClassify = func() { e.trashAll(t) }
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.waiting(t, id, KindEmbed)

	if _, _, embeds := e.calls(); embeds != 0 {
		t.Fatalf("%d embedding calls for a trashed document", embeds)
	}
	if st, err := e.p.ReindexStatus(context.Background()); err != nil || st.Running {
		t.Errorf("reindex status %+v, %v: a trashed document is not being rebuilt", st, err)
	}
	e.restore(t, id)
	e.status(t, id, "ready")
}

func TestADocumentRestoredAfterTheKeyWasFixedStartsAgain(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(401, "", `{}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	e.trashAll(t)

	r.set(0, "", "")
	e.tested(t)
	e.waiting(t, id, KindClassify) // no page is left to read, so the restart starts at filing
	if _, classifies, _ := e.calls(); classifies != 0 {
		t.Fatalf("%d classify calls for a trashed document", classifies)
	}
	e.restore(t, id)
	e.status(t, id, "ready")
}
