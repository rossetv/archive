package pipeline

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/settings"
)

// refusingAI is the fake provider behind a switch: while broken it refuses the
// requests for broken.path (all of them when that is empty).
type refusingAI struct {
	mu         sync.Mutex
	status     int
	body, path string
}

func (r *refusingAI) set(status int, path, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status, r.path, r.body = status, path, body
}

func refusingEnv(t *testing.T) (*env, *refusingAI) {
	t.Helper()
	e := newEnv(t, 0)
	r := &refusingAI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		status, path, body := r.status, r.path, r.body
		r.mu.Unlock()
		if status != 0 && strings.HasSuffix(req.URL.Path, path) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return
		}
		e.fake.serve(w, req)
	}))
	t.Cleanup(srv.Close)
	e.p.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
	e.set.OnChange = e.p.SettingsChanged
	return e, r
}

// save saves the AI settings unchanged, as entering a new key does.
func (e *env) save(t *testing.T) {
	t.Helper()
	cfg, err := e.set.AI(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := e.set.Put(context.Background(), settings.KeyAI, cfg); err != nil {
		t.Fatal(err)
	}
}

func TestSavingAWorkingKeyRestartsOnlyTheDocumentsTheAIStopped(t *testing.T) {
	for name, refusal := range map[string]struct {
		status int
		body   string
	}{
		"refused key":   {401, `{"error":{"message":"Incorrect API key"}}`},
		"no such model": {404, `{"error":{"message":"The model does not exist"}}`},
		"out of credit": {400, `{"error":{"message":"Your credit balance is too low"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			e, r := refusingEnv(t)
			other := e.upload(t, "locked.pdf", []byte("%PDF-1.4\nnot a pdf"))
			e.status(t, other, "needs_look")
			otherReason := e.str(t, `SELECT reason FROM documents WHERE id = ?`, other)

			r.set(refusal.status, "", refusal.body)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "needs_look")
			e.jobsIdle(t)

			r.set(0, "", "")
			e.save(t)
			e.save(t)
			e.status(t, id, "ready")
			e.jobsIdle(t)

			e.fake.mu.Lock()
			classifies := e.fake.classifies
			e.fake.mu.Unlock()
			if classifies != 1 {
				t.Errorf("classified %d times", classifies)
			}
			if got := e.str(t, `SELECT status || '|' || reason FROM documents WHERE id = ?`, other); got != "needs_look|"+otherReason {
				t.Errorf("a document stopped by its file was touched: %q", got)
			}
		})
	}
}

func TestChoosingAWorkingEmbeddingModelClearsTheOldError(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(404, "/embeddings", `{"error":{"message":"The model does not exist"}}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)

	r.set(0, "", "")
	e.save(t)
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != "" {
		t.Errorf("reason %q", got)
	}
}

func TestATrashedDocumentIsNotRestarted(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(401, "", `{}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if err := e.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = ?`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	r.set(0, "", "")
	e.save(t)
	e.jobsIdle(t)
	if got := e.str(t, `SELECT status FROM documents WHERE id = ?`, id); got != "needs_look" {
		t.Errorf("status %q", got)
	}
}

func TestRunningOutOfCreditIsSaidOnTheDocumentAndInHealth(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(429, "", `{"error":{"type":"insufficient_quota","message":"You exceeded your current quota."}}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); !strings.Contains(got, "out of credit") {
		t.Errorf("reason %q", got)
	}
	w := e.health.Warnings()
	if len(w) != 1 || w[0].Fault != health.FaultBilling || !strings.Contains(w[0].Message, "out of credit") {
		t.Errorf("warnings %+v", w)
	}
}
