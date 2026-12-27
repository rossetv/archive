package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
)

// refusingAI is the fake provider behind a switch: while broken it refuses the
// requests for broken.path (all of them when that is empty).
type refusingAI struct {
	mu         sync.Mutex
	status     int
	body, path string
	key        string
	requests   int
}

func (r *refusingAI) asked() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests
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
		r.requests++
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
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return ai.New(ai.OpenAI, "test-key"+r.key, ai.WithBaseURL(srv.URL)), nil
	}
	e.set.OnChange = e.p.SettingsChanged
	return e, r
}

// tested is what a successful Test of a key does.
func (e *env) tested(t *testing.T) {
	t.Helper()
	e.p.RestartStopped(context.Background(), ai.OpenAI)
}

func TestSavingAWorkingKeyRestartsOnlyTheDocumentsTheAIStopped(t *testing.T) {
	for name, refusal := range map[string]struct {
		status int
		body   string
	}{
		"refused key":   {401, `{"error":{"message":"Incorrect API key"}}`},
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
			e.tested(t)
			e.tested(t)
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
	e.set.OnChange = e.p.SettingsChanged
	// What the settings were, for the next save to be compared with.
	e.p.SettingsChanged(context.Background(), settings.KeyAI)
	r.set(404, "/embeddings", `{"error":{"message":"The model does not exist"}}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)

	r.set(0, "", "")
	e.tested(t)
	e.status(t, id, "needs_look")
	cfg, _ := e.set.AI(context.Background())
	cfg.Embed.Model = "embed-b"
	if err := e.set.Put(context.Background(), settings.KeyAI, cfg); err != nil {
		t.Fatal(err)
	}
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != "" {
		t.Errorf("reason %q", got)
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

func TestAnAcceptedScanIsReadOnceTheKeyWorks(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(401, "", `{"error":{"message":"Incorrect API key"}}`)
	id := e.upload(t, "scan.pdf", pdfOf(""))
	trashed := e.upload(t, "other.pdf", pdfOf("", ""))
	st := store.New(e.db)
	for _, d := range []int64{id, trashed} {
		e.status(t, d, "needs_look")
		e.jobsIdle(t)
	}
	title := "Named by hand"
	if _, err := st.Edit(context.Background(), e.alex, id, api.PatchRequest{Title: &title}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []int64{id, trashed} {
		if _, err := st.Confirm(context.Background(), e.alex, d); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, trashed)

	r.set(0, "", "")
	e.tested(t)
	e.until(t, `SELECT COUNT(*) FROM jobs WHERE document_id = ? AND state IN ('queued','running')`, []any{id}, "0")
	doc, err := st.Get(context.Background(), e.alex, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range doc.History {
		if h.Field == "confirmed" {
			if _, err := st.Undo(context.Background(), e.alex, h.ID); h.CanUndo || !errors.Is(err, store.ErrInvalid) {
				t.Errorf("once read: can_undo %v, Undo = %v", h.CanUndo, err)
			}
		}
	}
	got := e.str(t, `SELECT status || '|' || title || '|' || EXISTS (SELECT 1 FROM pages WHERE document_id = documents.id AND text <> '')
		FROM documents WHERE id = ?`, id)
	if got != "ready|"+title+"|1" {
		t.Errorf("accepted: %q", got)
	}
	e.waiting(t, trashed, KindExtract)
	if ocr, _, _ := e.calls(); len(ocr) != 1 {
		t.Fatalf("pages per OCR call %v: a trashed scan was sent", ocr)
	}
	e.restore(t, trashed)
	e.status(t, trashed, "ready")
	if ocr, _, _ := e.calls(); len(ocr) != 2 {
		t.Errorf("pages per OCR call %v after restoring", ocr)
	}
}

func TestAnAcceptedScanStaysAcceptedWhileARestartReadsNothing(t *testing.T) {
	for name, refusal := range map[string]int{"key still refused": 401, "every page refused": 400} {
		t.Run(name, func(t *testing.T) {
			e, r := refusingEnv(t)
			r.set(401, "", `{"error":{"message":"Incorrect API key"}}`)
			id := e.upload(t, "scan.pdf", pdfOf("", ""))
			e.status(t, id, "needs_look")
			e.jobsIdle(t)
			st := store.New(e.db)
			if _, err := st.Confirm(context.Background(), e.alex, id); err != nil {
				t.Fatal(err)
			}

			r.set(refusal, "", `{"error":{"message":"no"}}`)
			e.tested(t)
			e.jobsIdle(t)
			doc, err := st.Get(context.Background(), e.alex, id)
			if err != nil {
				t.Fatal(err)
			}
			if doc.Status != "ready" || len(doc.History) == 0 || doc.History[0].Field != "confirmed" || !doc.History[0].CanUndo {
				t.Errorf("status %q, history %+v", doc.Status, doc.History)
			}

			r.set(0, "", "")
			e.tested(t)
			// Pages refused for themselves wait for another model.
			if refusal == 400 {
				e.jobsIdle(t)
				e.status(t, id, "ready")
				if got := e.str(t, `SELECT COUNT(*) FROM pages WHERE document_id = ?`, id); got != "0" {
					t.Errorf("a test read %s refused pages", got)
				}
				e.p.SettingsChanged(context.Background(), settings.KeyAI)
			}
			e.until(t, `SELECT status || '|' || (SELECT COUNT(*) FROM pages WHERE document_id = documents.id) FROM documents WHERE id = ?`,
				[]any{id}, "ready|2")
		})
	}
}

func TestAnAcceptedScanReadAsBlankStaysAcceptedAndIsNotReadAgain(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(401, "", `{"error":{"message":"Incorrect API key"}}`)
	id := e.upload(t, "scan.pdf", pdfOf(""))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if _, err := store.New(e.db).Confirm(context.Background(), e.alex, id); err != nil {
		t.Fatal(err)
	}
	answerPages(e, t, " ")
	r.set(0, "", "")
	e.tested(t)
	e.jobsIdle(t)
	if got := e.str(t, `SELECT status || '|' || ai_blocked FROM documents WHERE id = ?`, id); got != "ready|0" {
		t.Errorf("document %q", got)
	}
}

func TestOnlyASaveThatChangesWhatStoppedADocumentStartsItAgain(t *testing.T) {
	for name, fix := range map[string]func(*refusingAI, *settings.AI){
		"another reading model": func(_ *refusingAI, cfg *settings.AI) { cfg.OCR.Model = "other" },
		"another key":           func(r *refusingAI, _ *settings.AI) { r.key = "-new" },
	} {
		t.Run(name, func(t *testing.T) {
			e, r := refusingEnv(t)
			if err := e.p.Resume(context.Background()); err != nil {
				t.Fatal(err)
			}
			r.set(404, "", `{"error":{"message":"The model does not exist"}}`)
			id := e.upload(t, "scan.pdf", pdfOf(""))
			e.status(t, id, "needs_look")
			e.jobsIdle(t)
			r.set(0, "", "")
			cfg, err := e.set.AI(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			save := func() {
				t.Helper()
				if err := e.set.Put(context.Background(), settings.KeyAI, cfg); err != nil {
					t.Fatal(err)
				}
			}
			jobs := `SELECT COUNT(*) FROM jobs WHERE document_id = ?`
			before := e.str(t, jobs, id)

			save()
			cfg.Classify.Model = "another"
			save()
			if got := e.str(t, jobs, id); got != before {
				t.Fatalf("jobs %s -> %s for a save that changes nothing about reading", before, got)
			}

			r.mu.Lock()
			fix(r, &cfg)
			r.mu.Unlock()
			save()
			e.status(t, id, "ready")
		})
	}
}

func TestARestartDoesNotPayForBlankPagesAgain(t *testing.T) {
	e := newEnv(t, 0)
	var sent []int // images in each reading call
	// The batch and the second page are refused; the first page reads as blank.
	e.onReading(t, func(w http.ResponseWriter, call, images int) bool {
		sent = append(sent, images)
		if call == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
				"type": "message", "content": []any{map[string]any{"type": "output_text", "text": `{"pages":[{"page":1,"text":""}]}`}}}}})
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return true
	})
	id := e.upload(t, "scan.pdf", pdfOf("", ""))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	calls := func() []int {
		e.fake.mu.Lock()
		defer e.fake.mu.Unlock()
		return slices.Clone(sent)
	}
	before := len(calls())

	// Saving the settings starts it again, as another model would.
	e.p.SettingsChanged(context.Background(), settings.KeyAI)
	e.jobsIdle(t)
	if got := calls()[before:]; !slices.Equal(got, []int{1}) {
		t.Fatalf("images per call on the restart %v, want only the refused page", got)
	}

	before = len(calls())
	e.rerun(t, id, "retry")
	e.jobsIdle(t)
	if got := calls()[before:]; len(got) == 0 || got[0] != 2 {
		t.Errorf("images per call on Retry %v, want both pages", got)
	}
}

func TestAnAcceptedScanStaysToBeReadAfterARefusedReadOfItsBlankPages(t *testing.T) {
	e := newEnv(t, 0)
	answerPages(e, t, " ")
	id := e.upload(t, "scan.pdf", pdfOf(""))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) { return nil, ErrNoKey }
	e.rerun(t, id, "text")
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if _, err := store.New(e.db).Confirm(context.Background(), e.alex, id); err != nil {
		t.Fatal(err)
	}
	e.p.RestartStopped(context.Background(), ai.OpenAI)
	e.jobsIdle(t)
	if got := e.str(t, `SELECT status || '|' || ai_blocked FROM documents WHERE id = ?`, id); got != "ready|1" {
		t.Errorf("document %q, want it accepted and still to be read", got)
	}
}

func TestAModelTheProviderRefusesIsSaidInHealthAsOnTheDocument(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(404, "", `{"error":{"message":"The model does not exist"}}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	w := e.health.Warnings()
	if len(w) != 1 || w[0].Fault != health.FaultModel {
		t.Fatalf("warnings %+v", w)
	}
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); !strings.HasPrefix(got, w[0].Message) {
		t.Errorf("reason %q, banner %q", got, w[0].Message)
	}
}

func TestAWorkingKeyRestartsOnlyWhatItsProviderStopped(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(401, "", `{"error":{"message":"Incorrect API key"}}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	r.set(0, "", "")

	e.p.RestartStopped(context.Background(), ai.Anthropic)
	e.status(t, id, "needs_look")

	// An answer that could not be used has been paid for.
	if _, err := e.db.W.Exec(`UPDATE documents SET reason = 'the model''s answer was not in the expected format' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	e.tested(t)
	e.status(t, id, "needs_look")
}

func TestATestNeverReadsAgainWhatTheModelGaveUpOnOrAPersonAccepted(t *testing.T) {
	e := newEnv(t, 0)
	calls := refuseEveryPage(e, t)
	partly := e.upload(t, "partly.pdf", mixedPDF(billText, scanPage))
	e.status(t, partly, "needs_look")
	accepted := e.upload(t, "scan.pdf", mixedPDF(scanPage))
	e.status(t, accepted, "needs_look")
	e.jobsIdle(t)
	// A person accepted it with no text, and a later reading failed.
	e.exec(t, `UPDATE documents SET status = 'ready', reason = '', ai_blocked = 1 WHERE id = ?`, accepted)
	before := e.counted(calls)

	for range 2 {
		e.tested(t)
		e.jobsIdle(t)
	}
	if n := e.counted(calls); n != before {
		t.Errorf("%d more reading calls", n-before)
	}
}

func TestADocumentRefusedForItselfIsNotAskedAgainByATest(t *testing.T) {
	e, r := refusingEnv(t)
	r.set(400, "", `{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"too long"}}`)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); strings.Contains(got, "model") {
		t.Errorf("one document's refusal is blamed on the model: %q", got)
	}
	before := r.asked()
	r.set(0, "", "")
	e.tested(t)
	e.tested(t)
	e.jobsIdle(t)
	if n := r.asked(); n != before {
		t.Errorf("%d more calls to the provider", n-before)
	}
	e.status(t, id, "needs_look")
}

func TestReadingADocumentProvesTheKey(t *testing.T) {
	e := newEnv(t, 0)
	e.exec(t, `INSERT INTO secrets (name, ciphertext, host, set_at, untried) VALUES (?, x'00', '', 1, 1)`, secrets.OpenAIKey)
	e.status(t, e.upload(t, "bill.pdf", pdfOf(billText)), "ready")
	if got := e.str(t, `SELECT untried FROM secrets WHERE name = ?`, secrets.OpenAIKey); got != "0" {
		t.Errorf("untried %s", got)
	}
}
