package uploadlink

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/jobs"
)

var noon = time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)

type env struct {
	s   *Service
	d   *db.DB
	now *atomic.Int64
	mux *http.ServeMux
}

func setup(t *testing.T) *env {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name, is_default) VALUES (1, 'Household', 1)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	now := &atomic.Int64{}
	now.Store(noon.Unix())
	clock := func() time.Time { return time.Unix(now.Load(), 0) }
	e := &env{d: d, now: now, mux: http.NewServeMux()}
	e.s = &Service{
		DB:     d,
		Ingest: &ingest.Service{DB: d, Files: files.New(t.TempDir()), Queue: jobs.NewQueue(d), Now: clock},
		PrincipalFor: func(_ context.Context, id int64) (authz.Principal, error) {
			return authz.Principal{UserID: id, Perms: authz.Upload | authz.View, Collections: []int64{1}}, nil
		},
		Now: clock,
	}
	e.mux.Handle("POST /drop/{token}", e.s.Handler())
	return e
}

func (e *env) post(token string, body io.Reader) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/drop/"+token, body))
	return rec
}

func (e *env) link(t *testing.T) string {
	t.Helper()
	l, err := e.s.Create(context.Background(), 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return l.Token
}

func pdf(tag string) *bytes.Reader { return bytes.NewReader([]byte("%PDF-1.4\n" + tag + "\n%%EOF")) }

func TestUploadFilesDocumentForCreatorAsClaude(t *testing.T) {
	e := setup(t)
	rec := e.post(e.link(t), pdf("a"))
	var out struct {
		DocumentID int64 `json:"document_id"`
		Duplicate  bool  `json:"duplicate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 || out.DocumentID == 0 || out.Duplicate {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	var owner int64
	var source string
	if err := e.d.R.QueryRow(`SELECT owner_id, source FROM documents WHERE id = ?`, out.DocumentID).Scan(&owner, &source); err != nil {
		t.Fatal(err)
	}
	if owner != 1 || source != "claude" {
		t.Fatalf("owner=%d source=%s", owner, source)
	}
}

func TestAnswerCarriesTheDocumentsAddressOnceOneIsSet(t *testing.T) {
	e := setup(t)
	base := ""
	e.s.PublicURL = func(context.Context) (string, error) { return base, nil }
	var out struct {
		DocumentID int64  `json:"document_id"`
		URL        string `json:"url"`
	}
	for i, want := range []string{"", "https://archive.example.com/#/doc/"} {
		rec := e.post(e.link(t), pdf(strconv.Itoa(i)))
		out.URL = ""
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
			t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
		}
		if want != "" {
			want += strconv.FormatInt(out.DocumentID, 10)
		}
		if out.URL != want {
			t.Errorf("url %q, want %q", out.URL, want)
		}
		base = "https://archive.example.com/"
	}
}

func TestLinkWorksOnceUnderConcurrency(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e.post(token, pdf(string(rune('a'+i)))).Code == 200 {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d uploads succeeded", ok.Load())
	}
}

func TestUsedLinkIsRefused(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	e.post(token, pdf("a"))
	if c := e.post(token, pdf("b")).Code; c != 404 {
		t.Fatalf("second use: %d", c)
	}
}

func TestExpiredAndUnknownLinksAreRefused(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	if c := e.post("not-a-token", pdf("a")).Code; c != 404 {
		t.Fatalf("wrong token: %d", c)
	}
	e.now.Add(int64((16 * time.Minute).Seconds()))
	if c := e.post(token, pdf("a")).Code; c != 404 {
		t.Fatalf("expired: %d", c)
	}
}

func TestTokenIsStoredHashed(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	var n int
	if err := e.d.R.QueryRow(`SELECT count(*) FROM upload_links WHERE CAST(token_hash AS TEXT) = ?`, token).Scan(&n); err != nil || n != 0 {
		t.Fatalf("plain token stored: n=%d err=%v", n, err)
	}
}

type endless struct{ n int64 }

func (r *endless) Read(p []byte) (int, error) {
	if r.n == 0 {
		copy(p, "%PDF-1.4\n")
		r.n = int64(len(p))
		return len(p), nil
	}
	r.n += int64(len(p))
	return len(p), nil
}

func TestOversizeStreamIsStoppedAndLinkSurvives(t *testing.T) {
	e := setup(t)
	e.s.MaxBytes = 1 << 16
	token := e.link(t)
	req := httptest.NewRequest(http.MethodPost, "/drop/"+token, &endless{})
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 413 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	if c := e.post(token, pdf("a")).Code; c != 200 {
		t.Fatalf("retry after refusal: %d", c)
	}
}

func TestDeclaredOversizeIsRefusedBeforeReading(t *testing.T) {
	e := setup(t)
	e.s.MaxBytes = 10
	token := e.link(t)
	if c := e.post(token, strings.NewReader(strings.Repeat("x", 100))).Code; c != 413 {
		t.Fatalf("code=%d", c)
	}
}

func TestUnsupportedFileIsRefusedAndLinkSurvives(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	if c := e.post(token, strings.NewReader("just text")).Code; c != 415 {
		t.Fatalf("code=%d", c)
	}
	if c := e.post(token, pdf("a")).Code; c != 200 {
		t.Fatalf("retry: %d", c)
	}
}

func TestHintsNameTheDocument(t *testing.T) {
	e := setup(t)
	l, err := e.s.Create(context.Background(), 1, Options{Filename: "Boiler Invoice.pdf", CollectionID: 1})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.post(l.Token, pdf("a"))
	var out struct {
		DocumentID int64 `json:"document_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	var title string
	if err := e.d.R.QueryRow(`SELECT title FROM documents WHERE id = ?`, out.DocumentID).Scan(&title); err != nil || title != "Boiler Invoice.pdf" {
		t.Fatalf("title=%q err=%v code=%d", title, err, rec.Code)
	}
}

func TestOnlyPostIsAccepted(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	h := e.s.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/drop/"+token, nil))
	if rec.Code != 405 {
		t.Fatalf("code=%d", rec.Code)
	}
}

func TestTokenIsNeverLogged(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	e := setup(t)
	e.s.PrincipalFor = func(context.Context, int64) (authz.Principal, error) { return authz.Principal{}, io.ErrUnexpectedEOF }
	token := e.link(t)
	if c := e.post(token, pdf("a")).Code; c != 500 {
		t.Fatalf("code=%d", c)
	}
	if buf.Len() == 0 {
		t.Fatal("expected the failure to be logged")
	}
	if strings.Contains(buf.String(), token) {
		t.Fatalf("token in log: %s", buf.String())
	}
}

func TestOldExpiredLinksAreDeletedWhenANewOneIsCreated(t *testing.T) {
	e := setup(t)
	old := e.link(t)
	e.now.Add(int64((2 * time.Hour).Seconds()))
	e.link(t)
	if n := count(t, e, old); n != 1 {
		t.Fatalf("a link expired two hours ago was deleted: %d", n)
	}
	e.now.Add(int64((25 * time.Hour).Seconds()))
	e.link(t)
	if n := count(t, e, old); n != 0 {
		t.Fatalf("link expired a day ago still stored: %d", n)
	}
}

func count(t *testing.T, e *env, token string) int {
	t.Helper()
	var n int
	if err := e.d.R.QueryRow(`SELECT COUNT(*) FROM upload_links WHERE token_hash = ?`, hash(token)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLinkOfADisabledCreatorAnswersNotFound(t *testing.T) {
	e := setup(t)
	e.s.PrincipalFor = func(context.Context, int64) (authz.Principal, error) { return authz.Principal{}, auth.ErrDisabled }
	token := e.link(t)
	if c := e.post(token, pdf("a")).Code; c != 404 {
		t.Fatalf("disabled creator: %d, want 404", c)
	}
	var used *int64
	if err := e.d.R.QueryRow(`SELECT used_at FROM upload_links`).Scan(&used); err != nil || used == nil {
		t.Fatalf("the link was put back: used_at=%v err=%v", used, err)
	}
}

type answer struct {
	DocumentID int64  `json:"document_id"`
	Duplicate  bool   `json:"duplicate"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Error      string `json:"error"`
}

func (e *env) upload(t *testing.T, name string, body io.Reader) answer {
	t.Helper()
	l, err := e.s.Create(context.Background(), 1, Options{Filename: name})
	if err != nil {
		t.Fatal(err)
	}
	var out answer
	if rec := e.post(l.Token, body); json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	return out
}

func TestAnswerCarriesTitleAndStatusAlsoForADuplicate(t *testing.T) {
	e := setup(t)
	first := e.upload(t, "boiler.pdf", pdf("a"))
	if first.Title != "boiler.pdf" || first.Status != "processing" {
		t.Fatalf("new: %+v", first)
	}
	if _, err := e.d.W.Exec(`UPDATE documents SET status = 'needs_look', title = 'Boiler service' WHERE id = ?`, first.DocumentID); err != nil {
		t.Fatal(err)
	}
	again := e.upload(t, "copy.pdf", pdf("a"))
	if !again.Duplicate || again.Title != "Boiler service" || again.Status != "needs" {
		t.Fatalf("duplicate: %+v", again)
	}
}

func TestAnUploaderWhoCannotViewGetsNoTitle(t *testing.T) {
	e := setup(t)
	e.s.PrincipalFor = func(context.Context, int64) (authz.Principal, error) {
		return authz.Principal{UserID: 1, Perms: authz.Upload, Collections: []int64{1}}, nil
	}
	if got := e.upload(t, "boiler.pdf", pdf("a")); got.DocumentID == 0 || got.Title != "" || got.Status != "" {
		t.Fatalf("%+v", got)
	}
}

func TestRefusalsSayWhatToDoNext(t *testing.T) {
	e := setup(t)
	if got := e.upload(t, "a.txt", strings.NewReader("just text")); !strings.Contains(got.Error, "same link") {
		t.Errorf("unsupported: %q", got.Error)
	}
	e.s.MaxBytes = 4
	if got := e.upload(t, "a.pdf", pdf("a")); !strings.Contains(got.Error, "same link") {
		t.Errorf("too large: %q", got.Error)
	}
	e.s.MaxBytes = 0
	if rec := e.post("unknown", pdf("a")); !strings.Contains(rec.Body.String(), "new link") {
		t.Errorf("unknown: %s", rec.Body)
	}
}
