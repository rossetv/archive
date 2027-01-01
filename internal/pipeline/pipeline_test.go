package pipeline

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
)

// fakeAI answers the OpenAI endpoints the way the real ones do.
type fakeAI struct {
	mu             sync.Mutex
	ocrCalls       []int // page images per OCR call
	classifies     int
	embedModels    []string
	classified     map[string]any
	status         int      // when not 0, every request answers with it
	duringClassify func()   // runs while a classify request is being answered
	duringOCR      func()   // runs while an OCR request is being answered
	classifyInputs []string // the input of each classify request
	ocrText        string   // when not empty, what every page is read as
	bodies         []string // every classify request, whole
	// When set, a classify request it says true of is answered with a 400.
	refuse func(body string) bool
	// usage makes each answer report what it used.
	usage bool
}

func newFakeAI(t *testing.T) (*fakeAI, *httptest.Server) {
	t.Helper()
	f := &fakeAI{classified: map[string]any{
		"title": "Electricity bill", "date": "2024-03-01", "sender": "Acme Energy", "type": "Bill",
		"tags": []string{"utilities"}, "people": []string{"Alex"}, "note": "", "matched_collection_rules": []int64{},
		"confidence": "high", "reason": "", "doubts": []any{},
	}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeAI) set(k string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.classified[k] = v
}

func (f *fakeAI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	var body struct {
		Model string `json:"model"`
		Input json.RawMessage
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	if r.URL.Path == "/v1/embeddings" {
		var in []string
		_ = json.Unmarshal(body.Input, &in)
		f.embedModels = append(f.embedModels, body.Model)
		data := make([]map[string]any, len(in))
		for i := range in {
			v := make([]float32, limits.EmbedDims)
			v[i%limits.EmbedDims] = 1
			data[i] = map[string]any{"index": i, "embedding": v}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": 1}})
		return
	}
	images := strings.Count(string(body.Input), "input_image")
	var answer any
	if images > 0 {
		f.ocrCalls = append(f.ocrCalls, images)
		if f.duringOCR != nil {
			f.duringOCR()
		}
		pages := make([]map[string]any, images)
		for i := range pages {
			text := f.ocrText
			if text == "" {
				text = fmt.Sprintf("Scanned words on page %d of this call", i+1)
			}
			pages[i] = map[string]any{"page": i + 1, "text": text}
		}
		answer = map[string]any{"pages": pages}
	} else {
		f.classifies++
		f.classifyInputs = append(f.classifyInputs, string(body.Input))
		f.bodies = append(f.bodies, string(raw))
		if f.refuse != nil && f.refuse(string(raw)) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid schema"}}`))
			return
		}
		if f.duringClassify != nil {
			f.duringClassify()
		}
		answer = f.classified
	}
	text, _ := json.Marshal(answer)
	reply := map[string]any{"status": "completed", "output": []any{map[string]any{
		"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}}
	if f.usage {
		reply["usage"] = map[string]int{"input_tokens": 100, "output_tokens": 10}
	}
	_ = json.NewEncoder(w).Encode(reply)
}

type env struct {
	db   *db.DB
	set  *settings.Store
	p    *Pipeline
	ing  *ingest.Service
	fake *fakeAI
	alex authz.Principal
	coll int64
	// health records the provider's state; noKey makes the key lookup fail.
	health *health.Registry
	noKey  atomic.Bool
	// stop ends the jobs, as stopping the program does.
	stop func()
}

// newEnv wires a pipeline to a fake AI and runs its jobs until the test ends.
func newEnv(t *testing.T, maxAttempts int) *env { return newEnvWith(t, maxAttempts, nil) }

// newEnvWith is newEnv with opener standing in for the PDF engine when not nil.
func newEnvWith(t *testing.T, maxAttempts int, opener PDFOpener) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Which details wait on a doubt: a new Archive has them all guess.
	if _, err := d.W.ExecContext(ctx, `UPDATE attributes SET unsure = iif(builtin IN ('sender', 'type', 'person', 'account'), 'ask', 'leave')`); err != nil {
		t.Fatal(err)
	}
	fake, srv := newFakeAI(t)
	heavy := imaging.NewHeavy()
	engine := pdf.New(pdf.WithHeavy(heavy), pdf.WithIdle(time.Hour))
	if opener == nil {
		opener = engine
	}
	fs := files.New(filepath.Join(t.TempDir(), "files"))
	q := jobs.NewQueue(d)
	e := &env{db: d, set: settings.New(d), fake: fake, health: health.New()}
	e.p = New(Deps{DB: d, Settings: e.set, Files: fs, PDF: opener, Heavy: heavy, Queue: q, Health: e.health,
		Client: func(context.Context, string) (*ai.Client, error) {
			if e.noKey.Load() {
				return nil, ErrNoKey
			}
			return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
		}})
	e.ing = &ingest.Service{DB: d, Files: fs, Queue: q, Now: time.Now}
	choice := settings.AIChoice{Provider: "openai", Model: "fake-model"}
	if err := e.set.Put(ctx, settings.KeyAI, settings.AI{OCR: choice, Classify: choice,
		Embed: settings.AIChoice{Provider: "openai", Model: "embed-a"}}); err != nil {
		t.Fatal(err)
	}
	var uid int64
	err = d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO collections (name, is_default) VALUES ('Documents', 1)`); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT id FROM collections`).Scan(&e.coll); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `INSERT INTO users (email, name, created_at) VALUES ('alex@example.com', 'Alex', 1) RETURNING id`).Scan(&uid)
	})
	if err != nil {
		t.Fatal(err)
	}
	e.alex = authz.Principal{UserID: uid, Perms: authz.View | authz.Upload | authz.Edit, AllCollections: true}

	r := &jobs.Runner{Queue: q, Handlers: e.p.Handlers(), Workers: 2, MaxAttempts: maxAttempts,
		OnRetry: e.p.OnRetry, OnFailed: e.p.OnFailed}
	done := make(chan struct{})
	go func() { defer close(done); _ = r.Run(ctx) }()
	e.stop = func() { cancel(); <-done }
	t.Cleanup(func() {
		e.stop()
		_ = engine.Close()
		_ = d.Close()
	})
	return e
}

func (e *env) upload(t *testing.T, name string, data []byte) int64 {
	t.Helper()
	res, err := e.ing.Ingest(context.Background(), e.alex, ingest.Input{Reader: bytes.NewReader(data), Filename: name, Source: "upload"})
	if err != nil {
		t.Fatal(err)
	}
	return res.DocumentID
}

// until polls q (a query returning one string) until it equals want.
func (e *env) until(t *testing.T, q string, args []any, want string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := e.db.R.QueryRow(q, args...).Scan(&got); err == nil && got == want {
			return
		}
	}
	t.Fatalf("%s: got %q, want %q", q, got, want)
}

func (e *env) status(t *testing.T, id int64, want string) {
	t.Helper()
	e.until(t, `SELECT status FROM documents WHERE id = ?`, []any{id}, want)
}

func (e *env) str(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s sql.NullString
	if err := e.db.R.QueryRow(q, args...).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s.String
}

func (e *env) jobsIdle(t *testing.T) {
	t.Helper()
	e.until(t, `SELECT COUNT(*) FROM jobs WHERE state IN ('queued','running')`, nil, "0")
}

// pdfOf builds a PDF with one page per string; an empty string is a blank page.
func pdfOf(pages ...string) []byte {
	var objs []string
	kids := ""
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, t := range pages {
		kids += fmt.Sprintf("%d 0 R ", 4+2*i)
		body := ""
		if t != "" {
			body = fmt.Sprintf("BT /F1 12 Tf 50 700 Td (%s) Tj ET", t)
		}
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(body), body))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages))
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

const billText = "Electricity bill from Acme Energy for the period ending March. Amount due on receipt of this statement."

func TestTextPDFIsExtractedClassifiedEmbeddedAndReady(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "scan0001.pdf", pdfOf(billText))
	e.status(t, id, "ready")

	if len(e.fake.ocrCalls) != 0 {
		t.Errorf("a born-digital PDF was sent to OCR: %v", e.fake.ocrCalls)
	}
	if got := e.str(t, `SELECT source FROM pages WHERE document_id = ? AND page = 1`, id); got != "layer" {
		t.Errorf("page source %q", got)
	}
	if got := e.str(t, `SELECT d.title || '|' || s.name || '|' || d.doc_date FROM documents d JOIN senders s ON s.id = d.sender_id WHERE d.id = ?`, id); got != "Electricity bill|Acme Energy|2024-03-01" {
		t.Errorf("classified as %q", got)
	}
	if got := e.str(t, `SELECT COUNT(*) FROM embeddings WHERE document_id = ? AND model = 'embed-a'`, id); got != "1" {
		t.Errorf("embeddings %s", got)
	}
	hits, err := search.Rank(context.Background(), e.db.R, e.alex, queryQ("Acme"))
	if err != nil || len(hits) != 1 || hits[0] != id {
		t.Errorf("keyword search found %v, %v", hits, err)
	}
	if got := e.str(t, `SELECT COUNT(*) FROM history WHERE document_id = ? AND user_id IS NULL AND field IN ('title','sender','tags')`, id); got != "3" {
		t.Errorf("history entries %s", got)
	}
}

func TestScannedPDFIsReadInBatchesOfAtMostFourPages(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "scan.pdf", pdfOf("", "", "", "", "", ""))
	e.status(t, id, "ready")

	if fmt.Sprint(e.fake.ocrCalls) != "[4 2]" {
		t.Errorf("pages per OCR call %v, want [4 2]", e.fake.ocrCalls)
	}
	if got := e.str(t, `SELECT COUNT(*) FROM pages WHERE document_id = ? AND source = 'ai' AND text <> ''`, id); got != "6" {
		t.Errorf("pages read by the model %s", got)
	}
	if got := e.str(t, `SELECT pages FROM documents WHERE id = ?`, id); got != "6" {
		t.Errorf("page count %s", got)
	}
}

func TestPersonSetFieldsSurviveReclassify(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")

	title := "My own title"
	st := store.New(e.db)
	if _, err := st.Edit(ctx, e.alex, id, api.PatchRequest{Title: &title, People: &[]api.SetRef{{Name: "Sam"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.Exec(`INSERT INTO document_people SELECT ?, id FROM people WHERE name = 'Alex'`, id); err != nil {
		t.Fatal(err)
	}
	e.fake.set("title", "Another title")
	e.fake.set("people", []string{"Robin", "Sam"})
	e.fake.set("sender", "Beta Water")

	e.rerun(t, id, "classify")
	e.until(t, `SELECT COUNT(*) FROM history WHERE document_id = ? AND field = 'sender'`, []any{id}, "2")
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT title FROM documents WHERE id = ?`, id); got != title {
		t.Errorf("title overwritten: %q", got)
	}
	if got := e.str(t, `SELECT s.name FROM documents d JOIN senders s ON s.id = d.sender_id WHERE d.id = ?`, id); got != "Beta Water" {
		t.Errorf("sender not replaced: %q", got)
	}
	if got := e.str(t, `SELECT set_by_person & 1 FROM documents WHERE id = ?`, id); got != "1" {
		t.Errorf("title lost its person-set mark")
	}
	if got := e.str(t, `SELECT group_concat(name) FROM (SELECT name FROM document_people JOIN people p ON p.id = person_id WHERE document_id = ? ORDER BY name)`, id); got != "Alex,Sam" {
		t.Errorf("people replaced: %q", got)
	}
}

func TestTemporaryAIFailureRetriesAndShowsWhyTheDocumentWaits(t *testing.T) {
	e := newEnv(t, 5)
	e.fake.mu.Lock()
	e.fake.status = http.StatusServiceUnavailable
	e.fake.mu.Unlock()
	id := e.upload(t, "bill.pdf", pdfOf(billText))

	e.until(t, `SELECT state || ':' || (last_error <> '') FROM jobs WHERE kind = 'classify'`, nil, "queued:1")
	if got := e.str(t, `SELECT status || '|' || reason FROM documents WHERE id = ?`, id); got != "needs_look|AI provider unavailable, will retry" {
		t.Errorf("status and reason %q while a retry is pending", got)
	}
}

func TestAIFailureThatExhaustsRetriesNeedsALook(t *testing.T) {
	e := newEnv(t, 1)
	e.fake.mu.Lock()
	e.fake.status = http.StatusServiceUnavailable
	e.fake.mu.Unlock()
	id := e.upload(t, "bill.pdf", pdfOf(billText))

	e.status(t, id, "needs_look")
	if got := e.str(t, `SELECT step || '|' || reason FROM documents WHERE id = ?`, id); !strings.HasPrefix(got, "retry|") {
		t.Errorf("fix and reason %q", got)
	}
}

func TestRefusedKeyNeedsALookWithoutRetrying(t *testing.T) {
	e := newEnv(t, 0)
	e.fake.mu.Lock()
	e.fake.status = http.StatusUnauthorized
	e.fake.mu.Unlock()
	id := e.upload(t, "bill.pdf", pdfOf(billText))

	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT state FROM jobs WHERE kind = 'classify'`); got != "done" {
		t.Errorf("job state %q", got)
	}
}

func TestChangingTheEmbeddingModelReembedsEveryDocument(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	a := e.upload(t, "a.pdf", pdfOf(billText))
	b := e.upload(t, "b.pdf", pdfOf(billText+" Second copy."))
	e.status(t, a, "ready")
	e.status(t, b, "ready")
	e.jobsIdle(t)

	cfg, _ := e.set.AI(ctx)
	cfg.Embed.Model = "embed-b"
	if err := e.set.Put(ctx, settings.KeyAI, cfg); err != nil {
		t.Fatal(err)
	}
	e.p.SettingsChanged(ctx, settings.KeyAI)
	e.until(t, `SELECT COUNT(DISTINCT document_id) FROM embeddings WHERE model = 'embed-b'`, nil, "2")
	if got := e.str(t, `SELECT COUNT(*) FROM embeddings WHERE model = 'embed-a'`); got != "0" {
		t.Errorf("%s vectors of the old model remain", got)
	}
	e.jobsIdle(t)
	st, err := e.p.ReindexStatus(ctx)
	if err != nil || st.Running || st.Percent != 100 {
		t.Errorf("reindex status %+v, %v", st, err)
	}
}

func TestRerunChecksPermissionAndScope(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")

	viewer := authz.Principal{UserID: e.alex.UserID, Perms: authz.View, AllCollections: true}
	if _, _, err := e.p.Rerun(ctx, viewer, []int64{id}, "classify", 0); !errors.Is(err, store.ErrForbidden) {
		t.Errorf("viewer: %v", err)
	}
	stranger := authz.Principal{UserID: e.alex.UserID + 100, Perms: authz.View | authz.Edit, Collections: []int64{e.coll + 100}}
	if n, _, err := e.p.Rerun(ctx, stranger, []int64{id}, "classify", 0); err != nil || n != 0 {
		t.Errorf("out of scope queued %d, %v", n, err)
	}
	if _, _, err := e.p.Rerun(ctx, e.alex, []int64{id}, "bogus", 0); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("unknown what: %v", err)
	}
	e.rerun(t, id, "text")
	e.status(t, id, "ready")
	if len(e.fake.ocrCalls) == 0 {
		t.Error("re-reading the text did not use the reading model")
	}
}

func queryQ(q string) query.Filter { return query.Filter{Q: q} }

func TestFieldSetWhileTheModelWorkedIsKept(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	title := "Set mid-run"
	e.fake.mu.Lock()
	e.fake.duringClassify = func() {
		id := int64(1)
		if _, err := store.New(e.db).Edit(ctx, e.alex, id, api.PatchRequest{Title: &title}); err != nil {
			t.Error(err)
		}
	}
	e.fake.mu.Unlock()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT title FROM documents WHERE id = ?`, id); got != title {
		t.Errorf("title %q, want the person's", got)
	}
}

func TestRerunReplacesAQueuedJobAndRefusesARunningOne(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	// A queued embed is what a model change leaves behind for every document.
	if _, err := e.db.W.Exec(`INSERT INTO jobs (document_id, kind, run_after, created_at, updated_at) VALUES (?, 'embed', ?, 1, 1)`,
		id, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if n, busy, err := e.p.Rerun(ctx, e.alex, []int64{id}, "text", 0); err != nil || n != 1 || busy != 0 {
		t.Fatalf("rerun queued %d, busy %d, %v", n, busy, err)
	}
	// Workers keep running, so the new chain may already be past extract: check the old job went and only one chain lives.
	if got := e.str(t, `SELECT count(*) FROM jobs WHERE document_id = ? AND kind = 'embed' AND run_after > ? AND state IN ('queued','running')`, id, time.Now().Unix()); got != "0" {
		t.Errorf("%s queued embed jobs left, want the rerun to replace it", got)
	}
	if got := e.str(t, `SELECT count(*) FROM jobs WHERE document_id = ? AND state IN ('queued','running')`, id); got != "0" && got != "1" {
		t.Errorf("%s live jobs, want at most one chain", got)
	}

	e.jobsIdle(t)
	e.status(t, id, "ready")
	if _, err := e.db.W.Exec(`INSERT INTO jobs (document_id, kind, state, run_after, created_at, updated_at) VALUES (?, 'embed', 'running', 1, 1, 1)`, id); err != nil {
		t.Fatal(err)
	}
	if n, busy, err := e.p.Rerun(ctx, e.alex, []int64{id}, "text", 0); err != nil || n != 0 || busy != 1 {
		t.Fatalf("rerun of a running document: queued %d, busy %d, %v", n, busy, err)
	}
	if got := e.str(t, `SELECT status FROM documents WHERE id = ?`, id); got != "ready" {
		t.Errorf("status %q after a refused rerun", got)
	}
}

func TestNameHintsComeOnlyFromTheOwnersDocuments(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	var sam int64
	if err := e.db.W.QueryRow(`INSERT INTO users (email, name, created_at) VALUES ('sam@example.com', 'Sam', 1) RETURNING id`).Scan(&sam); err != nil {
		t.Fatal(err)
	}
	other := authz.Principal{UserID: sam, Perms: authz.View | authz.Upload | authz.Edit, AllCollections: true}
	e.fake.set("sender", "Hidden Sender")
	res, err := e.ing.Ingest(ctx, other, ingest.Input{Reader: bytes.NewReader(pdfOf(billText)), Filename: "sam.pdf", Source: "upload"})
	if err != nil {
		t.Fatal(err)
	}
	e.status(t, res.DocumentID, "ready")
	e.jobsIdle(t)

	e.fake.set("sender", "Beta Water")
	id := e.upload(t, "alex.pdf", pdfOf(billText+" Alex copy."))
	e.status(t, id, "ready")
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	for _, in := range e.fake.classifyInputs {
		if strings.Contains(in, "alex.pdf") && strings.Contains(in, "Hidden Sender") {
			t.Errorf("another user's sender reached the hints: %s", in)
		}
	}
}

func TestEmbedFailureOnAReadyDocumentKeepsItReady(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	last := e.str(t, `SELECT MAX(id) FROM jobs`)

	e.fake.mu.Lock()
	e.fake.status = http.StatusUnauthorized
	e.fake.mu.Unlock()
	cfg, _ := e.set.AI(ctx)
	cfg.Embed.Model = "embed-b"
	if err := e.set.Put(ctx, settings.KeyAI, cfg); err != nil {
		t.Fatal(err)
	}
	e.p.SettingsChanged(ctx, settings.KeyAI)
	e.until(t, `SELECT COUNT(*) FROM jobs WHERE kind = 'embed' AND state = 'done' AND id > ?`, []any{last}, "1")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT status FROM documents WHERE id = ?`, id); got != "ready" {
		t.Errorf("status %q after a failed re-embed", got)
	}
}

func TestRerunDoesNotDeleteAnotherRerunsQueuedChain(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	// What a text rerun leaves behind until a worker claims it.
	if _, err := e.db.W.Exec(`UPDATE documents SET status = 'processing', step = 'reading' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.Exec(`INSERT INTO jobs (document_id, kind, payload, run_after, created_at, updated_at) VALUES (?, 'extract', '{"force_ocr":true}', ?, 1, 1)`,
		id, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if n, busy, err := e.p.Rerun(ctx, e.alex, []int64{id}, "classify", 0); err != nil || n != 0 || busy != 1 {
		t.Fatalf("second rerun queued %d, busy %d, %v", n, busy, err)
	}
	if got := e.str(t, `SELECT group_concat(kind || payload) FROM jobs WHERE document_id = ? AND state = 'queued'`, id); got != `extract{"force_ocr":true}` {
		t.Errorf("queued jobs %q, want the first rerun's forced extract", got)
	}
}

func TestReembedSkipsADocumentInTheMiddleOfARerun(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if _, err := e.db.W.Exec(`UPDATE documents SET status = 'processing', step = 'reading' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.Exec(`INSERT INTO jobs (document_id, kind, run_after, created_at, updated_at) VALUES (?, 'extract', ?, 1, 1)`,
		id, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	cfg, _ := e.set.AI(ctx)
	cfg.Embed.Model = "embed-b"
	if err := e.set.Put(ctx, settings.KeyAI, cfg); err != nil {
		t.Fatal(err)
	}
	if err := e.p.Reembed(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT COUNT(*) FROM jobs WHERE document_id = ? AND kind = 'embed' AND state IN ('queued','running')`, id); got != "0" {
		t.Errorf("%s embed jobs queued mid-chain", got)
	}
}

func TestResumeSendsAProcessingDocumentWithNoJobToNeedsALook(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if _, err := e.db.W.Exec(`UPDATE documents SET status = 'processing', step = 'reading' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.p.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT status || '/' || step FROM documents WHERE id = ?`, id); got != "needs_look/"+fixRetry {
		t.Errorf("document is %q, want needs_look with the retry fix", got)
	}
}

func (e *env) setProviderStatus(code int) {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	e.fake.status = code
}

// wake brings every queued retry due now.
func (e *env) wake(t *testing.T) {
	t.Helper()
	if _, err := e.db.W.Exec(`UPDATE jobs SET run_after = 0 WHERE state = 'queued'`); err != nil {
		t.Fatal(err)
	}
	e.p.Queue.Wake()
}

func (e *env) providerFailing() bool {
	for _, w := range e.health.Warnings() {
		if w.Part == health.AIOpenAI {
			return true
		}
	}
	return false
}

func TestEmbedThatFailsForGoodAfterAnOutageEndsWithTheUsualFailure(t *testing.T) {
	e := newEnv(t, 2)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)

	// Re-embedding a document that is still on its way fails every try.
	e.setProviderStatus(http.StatusServiceUnavailable)
	if _, err := e.db.W.Exec(`UPDATE documents SET status = 'processing' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.p.DB.Write(ctx, func(tx *sql.Tx) error { return e.p.next(ctx, tx, id, KindEmbed, nil) }); err != nil {
		t.Fatal(err)
	}
	e.p.Queue.Wake()
	e.until(t, `SELECT reason FROM documents WHERE id = ?`, []any{id}, reasonProviderDown)
	e.wake(t)
	e.until(t, `SELECT reason FROM documents WHERE id = ?`, []any{id}, "Processing failed after several tries")
}

func TestEmbedWaitingOnTheProviderIsNotTakenForAFinishedDocument(t *testing.T) {
	e := newEnv(t, 5)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)

	// The last step of the chain hits an outage, then loses its key.
	if _, err := e.db.W.Exec(`UPDATE documents SET status = 'needs_look', reason = ? WHERE id = ?`, reasonProviderDown, id); err != nil {
		t.Fatal(err)
	}
	e.noKey.Store(true)
	if err := e.p.embed(context.Background(), jobs.Job{DocumentID: id, Kind: KindEmbed}); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != "Set a model and its key in Settings" {
		t.Errorf("reason %q", got)
	}
}

func TestDocumentWaitingOnAnOutageIsReadyOnceMeaningSearchIsTurnedOff(t *testing.T) {
	e := newEnv(t, 5)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)

	if _, err := e.db.W.Exec(`UPDATE documents SET status = 'needs_look', reason = ? WHERE id = ?`, reasonProviderDown, id); err != nil {
		t.Fatal(err)
	}
	cfg, _ := e.set.AI(ctx)
	cfg.Embed = settings.AIChoice{}
	if err := e.set.Put(ctx, settings.KeyAI, cfg); err != nil {
		t.Fatal(err)
	}
	if err := e.p.embed(ctx, jobs.Job{DocumentID: id, Kind: KindEmbed}); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT status FROM documents WHERE id = ?`, id); got != "ready" {
		t.Errorf("status %q, want ready", got)
	}
}

func TestPermanentAIErrorLeavesTheProviderWarningOff(t *testing.T) {
	e := newEnv(t, 0)
	e.setProviderStatus(http.StatusBadRequest)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if e.providerFailing() {
		t.Errorf("a refused request marked the provider failing: %+v", e.health.Warnings())
	}
}

func TestProviderWarningFollowsOutageAndRecovery(t *testing.T) {
	e := newEnv(t, 5)
	e.setProviderStatus(http.StatusServiceUnavailable)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.until(t, `SELECT reason FROM documents WHERE id = ?`, []any{id}, reasonProviderDown)
	if !e.providerFailing() {
		t.Error("an outage did not mark the provider failing")
	}
	e.setProviderStatus(0)
	e.wake(t)
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if e.providerFailing() {
		t.Errorf("the warning stayed after recovery: %+v", e.health.Warnings())
	}
}

func TestPhotoSentDuringAnOutageIsReadWhenTheProviderReturns(t *testing.T) {
	e := newEnv(t, 5)
	e.setProviderStatus(http.StatusServiceUnavailable)
	id := e.upload(t, "photo.jpg", jpegPhoto())
	e.until(t, `SELECT reason FROM documents WHERE id = ?`, []any{id}, reasonProviderDown)

	e.setProviderStatus(0)
	e.wake(t)
	e.status(t, id, "ready")
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != "" {
		t.Errorf("a finished photo keeps the reason %q", got)
	}
}

func jpegPhoto() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 40, 50))
	for i := range img.Pix {
		img.Pix[i] = uint8(i)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func TestSenderRuleStillHoldsAfterClassification(t *testing.T) {
	e := newEnv(t, 1)
	var private int64
	err := e.db.W.QueryRow(`INSERT INTO collections (name) VALUES ('Private') RETURNING id`).Scan(&private)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.Exec(`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'sender', '*@example.com', ?)`, private); err != nil {
		t.Fatal(err)
	}
	res, err := e.ing.Ingest(context.Background(), e.alex, ingest.Input{Reader: bytes.NewReader(pdfOf("Water bill")),
		Filename: "bill.pdf", Source: "email", VerifiedFrom: "billing@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	e.status(t, res.DocumentID, "ready")
	if got := e.str(t, `SELECT collection_id FROM documents WHERE id = ?`, res.DocumentID); got != strconv.FormatInt(private, 10) {
		t.Errorf("classification moved it to collection %s, want %d", got, private)
	}
}

const peopleOfQuery = `SELECT group_concat(name) FROM (SELECT name FROM document_people JOIN people p ON p.id = person_id WHERE document_id = ? ORDER BY name)`

func TestADocumentIsFiledUnderEveryoneTheModelNames(t *testing.T) {
	e := newEnv(t, 1)
	e.p.Now = func() time.Time { return time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC) }
	e.fake.set("people", []string{"Alex Example", "Sam Example"})
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	if got := e.str(t, peopleOfQuery, id); got != "Alex Example,Sam Example" {
		t.Errorf("people = %q", got)
	}
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	if len(e.fake.classifyInputs) == 0 || !strings.Contains(e.fake.classifyInputs[0], `\"today\":\"2026-03-09\"`) {
		t.Errorf("sent %q", e.fake.classifyInputs)
	}
}

func TestAnAnswerThatNamesNobodyKeepsThePeopleThere(t *testing.T) {
	for name, c := range map[string]struct {
		key    string
		value  any
		status string
	}{
		"an empty list": {"people", []string{}, "ready"},
		"the old shape": {"person", "Robin", "needs_look"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 1)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "ready")
			e.jobsIdle(t)
			e.fake.set(c.key, c.value)
			if c.key == "person" {
				e.fake.mu.Lock()
				delete(e.fake.classified, "people")
				e.fake.mu.Unlock()
			}
			e.rerun(t, id, "classify")
			e.jobsIdle(t)
			e.status(t, id, c.status)
			if got := e.str(t, peopleOfQuery, id); got != "Alex" {
				t.Errorf("people = %q", got)
			}
		})
	}
}

func TestPeopleSetByHandWhileTheModelWorksAreLeftAlone(t *testing.T) {
	e := newEnv(t, 1)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	e.fake.set("people", []string{"Robin", "Sam"})
	e.fake.mu.Lock()
	e.fake.duringClassify = func() {
		_, _ = e.db.W.Exec(`UPDATE documents SET set_by_person = ?`, int64(classify.FieldPerson))
	}
	e.fake.mu.Unlock()
	e.rerun(t, id, "classify")
	e.jobsIdle(t)
	if got := e.str(t, peopleOfQuery, id); got != "Alex" {
		t.Errorf("people = %q", got)
	}
}
