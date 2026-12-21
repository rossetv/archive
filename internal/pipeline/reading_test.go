package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/search"
)

func (e *env) rerun(t *testing.T, id int64, what string) {
	t.Helper()
	e.jobsIdle(t) // a trailing job would make Rerun skip the document
	if n, _, err := e.p.Rerun(context.Background(), e.alex, []int64{id}, what, 0); err != nil || n != 1 {
		t.Fatalf("rerun %s: %d, %v", what, n, err)
	}
}

func (e *env) finds(t *testing.T, word string) bool {
	t.Helper()
	hits, err := search.Search(context.Background(), e.db.R, e.alex, queryQ(word), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	return len(hits) > 0
}

// A document whose classification worked but whose embedding was refused is
// retried at the embedding alone.
func TestRetryOfAFailedEmbeddingDoesNotClassifyAgain(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	if _, err := e.db.W.Exec(`DELETE FROM embeddings WHERE document_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	before := e.fake.classifies
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if e.fake.classifies != before || e.str(t, `SELECT COUNT(*) FROM embeddings WHERE document_id = ?`, id) != "1" {
		t.Errorf("classifies %d -> %d", before, e.fake.classifies)
	}
}

func TestRetryRunsTheStepThatFailedAfterTheKeyIsFixed(t *testing.T) {
	e := newEnv(t, 0)
	e.setProviderStatus(http.StatusUnauthorized)
	id := e.upload(t, "photo.jpg", jpegPhoto())
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT COUNT(*) FROM pages WHERE document_id = ?`, id); got != "0" {
		t.Fatalf("pages after a refused read: %s", got)
	}

	e.setProviderStatus(0)
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT COUNT(*) FROM pages WHERE document_id = ? AND source = 'ai'`, id); got != "1" {
		t.Errorf("pages read: %s", got)
	}
}

func TestRetryClassifiesADocumentThatHasItsText(t *testing.T) {
	e := newEnv(t, 0)
	e.setProviderStatus(http.StatusUnauthorized)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)

	e.setProviderStatus(0)
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if len(e.fake.ocrCalls) != 0 {
		t.Errorf("a retry of the classify step read the pages again: %v", e.fake.ocrCalls)
	}
	if got := e.str(t, `SELECT title FROM documents WHERE id = ?`, id); got != "Electricity bill" {
		t.Errorf("title %q", got)
	}
}

func TestFailedRereadKeepsTheOldTextSearchableThenSwapsItIn(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")

	e.setProviderStatus(http.StatusUnauthorized)
	e.rerun(t, id, "text")
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT source || ':' || (text LIKE '%receipt%') FROM pages WHERE document_id = ? AND page = 1`, id); got != "layer:1" {
		t.Errorf("old page after the failed re-read: %q", got)
	}
	if !e.finds(t, "receipt") {
		t.Error("the old text is no longer searchable after a failed re-read")
	}

	e.setProviderStatus(0)
	e.rerun(t, id, "text")
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT source FROM pages WHERE document_id = ? AND page = 1`, id); got != "ai" {
		t.Errorf("page source after the re-read: %q", got)
	}
	if !e.finds(t, "Scanned") || e.finds(t, "receipt") {
		t.Error("search should hold the new text and not the old")
	}
}

func TestMixedPDFReadsOnlyThePagesWithoutAUsableTextLayer(t *testing.T) {
	e := newEnv(t, 0)
	pages := append([]string{billText}, make([]string, 9)...)
	id := e.upload(t, "mixed.pdf", pdfOf(pages...))
	e.status(t, id, "ready")

	read := 0
	for _, n := range e.fake.ocrCalls {
		read += n
	}
	if read != 9 {
		t.Errorf("pages sent to OCR %v, want 9 in all", e.fake.ocrCalls)
	}
	if got := e.str(t, `SELECT group_concat(source) FROM (SELECT source FROM pages WHERE document_id = ? ORDER BY page)`, id); got != "layer"+strings.Repeat(",ai", 9) {
		t.Errorf("page sources %q", got)
	}
}

func TestReadingTextShowsWhileThePagesAreBeingRead(t *testing.T) {
	e := newEnv(t, 0)
	var step string
	e.fake.duringOCR = func() {
		_ = e.db.R.QueryRow(`SELECT step FROM documents WHERE status = 'processing'`).Scan(&step)
	}
	id := e.upload(t, "photo.jpg", jpegPhoto())
	e.status(t, id, "ready")
	if step != "text" {
		t.Errorf("step while reading: %q", step)
	}
}

func TestCollectionRuleChosenByTheModelIsResolvedAgainstTheRulesItWasShown(t *testing.T) {
	e := newEnv(t, 0)
	var billsColl, ruleID int64
	err := e.db.Write(context.Background(), func(tx *sql.Tx) error {
		if err := tx.QueryRow(`INSERT INTO collections (name) VALUES ('Bills') RETURNING id`).Scan(&billsColl); err != nil {
			return err
		}
		return tx.QueryRow(`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'ai', 'electricity bills', ?) RETURNING id`, billsColl).Scan(&ruleID)
	})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.set("matched_collection_rules", []int64{ruleID})
	// Someone saves the rules while the model is answering.
	e.fake.duringClassify = func() {
		_, _ = e.db.W.Exec(`DELETE FROM collection_rules`)
	}
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT collection_id FROM documents WHERE id = ?`, id); got != itoa(billsColl) {
		t.Errorf("filed in collection %s, want %d", got, billsColl)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestAFileThatCannotBeReadFailsWithAClearReasonNotTheFullSchedule(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	var id int64
	err := e.db.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`INSERT INTO documents (collection_id, owner_id, sha256, mime, source, created_at, updated_at)
			VALUES (?, ?, ?, 'image/jpeg', 'upload', 1, 1) RETURNING id`, e.coll, e.alex.UserID, strings.Repeat("ab", 32)).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	jobErr := e.p.ocr(ctx, jobs.Job{DocumentID: id, Kind: KindOCR})
	if !errors.Is(jobErr, errFile) {
		t.Fatalf("a missing file gave %v", jobErr)
	}
	e.p.OnFailed(jobs.Job{DocumentID: id, Kind: KindOCR}, jobErr)
	if got := e.str(t, `SELECT status || '|' || reason FROM documents WHERE id = ?`, id); got != "needs_look|This file could not be read" {
		t.Errorf("document %q", got)
	}
}

func TestAJobThatKeepsStoppingTheProcessIsSetAside(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.p.OnFailed(jobs.Job{DocumentID: id, Kind: KindClassify}, jobs.ErrInterrupted)
	if got := e.str(t, `SELECT status || '|' || step || '|' || reason FROM documents WHERE id = ?`, id); got != "needs_look||This file stopped Archive while processing; it was set aside" {
		t.Errorf("document %q", got)
	}
}

// The store's hidden settled rows are not a classifier's work: a document that
// has only those is classified again on retry.
func TestRetryIgnoresSettledHistoryRows(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if _, err := e.db.W.Exec(`DELETE FROM history WHERE document_id = ? AND field NOT IN ('created')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.Exec(`INSERT INTO history (document_id, at, field, old, new) VALUES (?, 1, 'settled', NULL, NULL)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.Exec(`DELETE FROM embeddings WHERE document_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	before := e.fake.classifies
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if e.fake.classifies == before {
		t.Errorf("a document with only a settled row was embedded without being classified")
	}
}
