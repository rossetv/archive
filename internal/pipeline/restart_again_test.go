package pipeline

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/jobs"
)

const (
	noModel  = `404 {"error":{"message":"The model does not exist"}}`
	noCredit = `429 {"error":{"type":"insufficient_quota","message":"You exceeded your current quota."}}`
)

// script answers reading and classifying each as it is told ("" lets the fake
// answer), and counts the requests for each.
type script struct {
	read, classify         string
	reads, classifications int
}

func (e *env) scripted(t *testing.T) *script {
	t.Helper()
	s := &script{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		e.fake.mu.Lock()
		answer := ""
		switch {
		case bytes.Contains(body, []byte("input_image")):
			s.reads++
			answer = s.read
		case r.URL.Path == "/v1/responses":
			s.classifications++
			answer = s.classify
		}
		e.fake.mu.Unlock()
		if answer == "" {
			e.fake.serve(w, r)
			return
		}
		code, said, _ := strings.Cut(answer, " ")
		status := map[string]int{"404": 404, "429": 429, "400": 400}[code]
		w.WriteHeader(status)
		_, _ = io.WriteString(w, said)
	}))
	t.Cleanup(srv.Close)
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
	return s
}

func (e *env) answers(s *script, read, classify string) (reads, classifications int) {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	s.read, s.classify = read, classify
	return s.reads, s.classifications
}

// outage leaves a document as two days without the provider do.
func (e *env) outage(t *testing.T, id int64) {
	t.Helper()
	e.exec(t, `UPDATE jobs SET state = 'failed' WHERE document_id = ? AND state = 'queued'`, id)
	e.p.OnFailed(jobs.Job{Kind: KindClassify, DocumentID: id}, &ai.Error{Kind: ai.Temporary, Message: "gone"})
}

func TestAProvenProviderStartsWhatAnOutageGaveUpOn(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(500, "", `{}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	own := e.upload(t, "other.pdf", pdfOf(billText+" Second copy."))
	e.status(t, own, "needs_look")
	e.outage(t, id)
	e.outage(t, own)
	// One that failed for a reason of its own.
	e.exec(t, `UPDATE documents SET ai_blocked = 0 WHERE id = ?`, own)
	r.set(0, "", "")

	e.tested(t)
	e.tested(t)
	e.status(t, id, "ready")
	e.jobsIdle(t)
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	if e.fake.classifies != 1 {
		t.Errorf("classified %d times", e.fake.classifies)
	}
}

func TestATestDoesNotReadAgainAPageGivenUpWhenFilingStopped(t *testing.T) {
	e := newEnv(t, 0)
	s := e.scripted(t)
	e.answers(s, noModel, noCredit)
	id := e.upload(t, "scans.pdf", mixedPDF(billText, scanPage))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	reads, classifications := e.answers(s, noModel, "")

	e.tested(t)
	e.tested(t)
	e.jobsIdle(t)
	after, filings := e.answers(s, "", "")
	if after != reads || filings != classifications+1 {
		t.Errorf("%d more reads, %d more filings", after-reads, filings-classifications)
	}
	if got := e.stoppedAs(t, id); got != "2|Page 2 could not be read" {
		t.Errorf("document %q", got)
	}
}

func TestUnreadPagesThatStoppedForCreditAreReadOnceByATest(t *testing.T) {
	e := newEnv(t, 0)
	s := e.scripted(t)
	e.answers(s, noModel, "")
	id := e.upload(t, "scans.pdf", mixedPDF(billText, scanPage))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)

	// Another reading model is chosen, and the account has run out.
	e.answers(s, noCredit, "")
	e.p.SettingsChanged(context.Background(), "ai")
	e.jobsIdle(t)
	reads, _ := e.answers(s, "", "")

	e.tested(t)
	e.tested(t)
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if after, _ := e.answers(s, "", ""); after != reads+1 {
		t.Errorf("%d more reads, want one", after-reads)
	}
}

func TestSeveralRefusedDocumentsInARowPointAtTheModel(t *testing.T) {
	e := newEnv(t, 0)
	s := e.scripted(t)
	e.answers(s, "", `400 {"error":{"message":"not supported"}}`)
	for i, text := range []string{billText, billText + " Second.", billText + " Third."} {
		if w := e.health.Warnings(); len(w) != 0 {
			t.Fatalf("after %d refused: %+v", i, w)
		}
		e.status(t, e.upload(t, "bill.pdf", pdfOf(text)), "needs_look")
		e.jobsIdle(t)
	}
	if w := e.health.Warnings(); len(w) != 1 || !strings.Contains(w[0].Message, "model") {
		t.Errorf("warnings %+v", w)
	}
}

func TestOneDocumentRefusedOverAndOverDoesNotPointAtTheModel(t *testing.T) {
	e := newEnv(t, 0)
	s := e.scripted(t)
	e.answers(s, "", `400 {"error":{"message":"not supported"}}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	for range 2 {
		e.rerun(t, id, "retry")
		e.jobsIdle(t)
	}
	if _, n := e.answers(s, "", ""); n != 3 {
		t.Fatalf("%d filing calls, want three", n)
	}
	if w := e.health.Warnings(); len(w) != 0 {
		t.Errorf("warnings %+v", w)
	}
}
