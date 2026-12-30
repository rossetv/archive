package uploadlink

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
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
	e.mux.Handle("POST /drop", e.s.Handler())
	return e
}

// unknown has a token's form and names no link.
var unknown = strings.Repeat("A", 43)

func request(ctx context.Context, token string, body io.Reader) *http.Request {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/drop", body)
	r.Header.Set(TokenHeader, token)
	return r
}

func (e *env) post(token string, body io.Reader) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, request(context.Background(), token, body))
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
	if c := e.post(unknown, pdf("a")).Code; c != 404 {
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
	req := request(context.Background(), token, &endless{})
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
	for i := range limits.UploadLinkTries {
		if c := e.post(token, strings.NewReader(strings.Repeat("x", 100))).Code; c != 413 {
			t.Fatalf("try %d: %d", i+1, c)
		}
	}
	if c := e.post(token, strings.NewReader("x")).Code; c != 404 {
		t.Fatalf("after the last try: %d", c)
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
	req := request(context.Background(), token, nil)
	req.Method = http.MethodGet
	h.ServeHTTP(rec, req)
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

func TestAnswerToADuplicateHasAStatusAndNoTitle(t *testing.T) {
	e := setup(t)
	first := e.upload(t, "boiler.pdf", pdf("a"))
	if first.Title != "boiler.pdf" || first.Status != "processing" {
		t.Fatalf("new: %+v", first)
	}
	if _, err := e.d.W.Exec(`UPDATE documents SET status = 'needs_look', title = 'Boiler service' WHERE id = ?`, first.DocumentID); err != nil {
		t.Fatal(err)
	}
	again := e.upload(t, "copy.pdf", pdf("a"))
	if !again.Duplicate || again.Title != "" || again.Status != "needs" {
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
	if rec := e.post(unknown, pdf("a")); !strings.Contains(rec.Body.String(), "ask once for a new link; if that fails too, skip this file and report it") {
		t.Errorf("unknown: %s", rec.Body)
	}
}

// failing is a PDF whose body breaks off with err.
func failing(err error) io.Reader {
	return io.MultiReader(strings.NewReader("%PDF-1.4\n"), iotest.ErrReader(err))
}

func (e *env) documents(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.d.R.QueryRow(`SELECT count(*) FROM documents`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAStoredUploadUsesUpItsLinkEvenWhenNoDocumentIsMade(t *testing.T) {
	e := setup(t)
	broken := true
	e.s.Ingest.IndexMeta = func(context.Context, *sql.Tx, int64, string, string, []string, string) error {
		if broken {
			return errors.New("broken index")
		}
		return nil
	}
	token := e.link(t)
	rec := e.post(token, pdf("a"))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "same link") {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	broken = false
	if c := e.post(token, pdf("a")).Code; c != 404 {
		t.Fatalf("the link was given back: %d", c)
	}
}

func TestARefusedSendGivesTheLinkBack(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		says string
	}{
		{&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, http.StatusRequestTimeout, "too long"},
		{ingest.ErrNoSpace, http.StatusInsufficientStorage, "disk is nearly full"},
		{io.ErrClosedPipe, http.StatusBadRequest, "same link"},
	} {
		e := setup(t)
		token := e.link(t)
		if rec := e.post(token, failing(tc.err)); rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.says) {
			t.Errorf("%v: code=%d body=%s", tc.err, rec.Code, rec.Body)
		}
		if c := e.post(token, pdf("a")).Code; c != 200 {
			t.Errorf("%v: retry: %d", tc.err, c)
		}
	}
}

type deadlined struct {
	*httptest.ResponseRecorder
	first, at time.Time
}

func (d *deadlined) SetReadDeadline(t time.Time) error {
	if d.first.IsZero() {
		d.first = t
	}
	d.at = t
	return nil
}

func TestAClaimedLinkGetsTheTimeItsSizeNeeds(t *testing.T) {
	e := setup(t)
	for _, c := range []struct {
		length int64
		want   time.Duration
	}{
		// Where no length is declared, the largest file's: 100 MB.
		{-1, 7*time.Minute + 10*time.Second},
		{100 << 20, 7*time.Minute + 10*time.Second},
		{32 << 20, 2*time.Minute + 38*time.Second},
		{3 << 20, 42 * time.Second},
	} {
		w := &deadlined{ResponseRecorder: httptest.NewRecorder()}
		req := request(context.Background(), e.link(t), strings.NewReader("just text"))
		req.ContentLength = c.length
		// The refusal of the text shortens the deadline again, so the first one set is what counts.
		before := time.Now()
		e.mux.ServeHTTP(w, req)
		if w.first.Before(before.Add(c.want)) || w.first.After(time.Now().Add(c.want)) {
			t.Errorf("length %d: %v, want %v", c.length, w.first.Sub(before), c.want)
		}
	}
}

func TestAnAccountSwitchedOffDuringAnUploadFilesNothing(t *testing.T) {
	e := setup(t)
	dead := e.post(unknown, pdf("a"))
	for _, gone := range []error{auth.ErrDisabled, auth.ErrNotFound} {
		calls := 0
		allow := e.s.PrincipalFor
		e.s.PrincipalFor = func(ctx context.Context, id int64) (authz.Principal, error) {
			if calls++; calls > 1 {
				return authz.Principal{}, gone
			}
			return allow(ctx, id)
		}
		rec := e.post(e.link(t), pdf("a"))
		e.s.PrincipalFor = allow
		if rec.Code != dead.Code || rec.Body.String() != dead.Body.String() || !maps.EqualFunc(rec.Header(), dead.Header(), slices.Equal) {
			t.Errorf("%v: code=%d header=%v body=%s", gone, rec.Code, rec.Header(), rec.Body)
		}
	}
	if n := e.documents(t); n != 0 {
		t.Fatalf("%d documents", n)
	}
}

func TestALinkStopsWorkingAfterItsTries(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	for i := range limits.UploadLinkTries {
		if c := e.post(token, strings.NewReader("just text")).Code; c != 415 {
			t.Fatalf("try %d: %d", i+1, c)
		}
	}
	if c := e.post(token, pdf("a")).Code; c != 404 {
		t.Fatalf("after the last try: %d", c)
	}
}

func TestAPersonHasOnlySoManyLinksWaiting(t *testing.T) {
	e := setup(t)
	var first string
	for i := range limits.MaxLiveUploadLinks {
		if token := e.link(t); i == 0 {
			first = token
		}
	}
	full := func() error {
		_, err := e.s.Create(context.Background(), 1, Options{})
		return err
	}
	if err := full(); !errors.Is(err, ErrTooManyLinks) {
		t.Fatalf("one too many: %v", err)
	}
	if c := e.post(first, pdf("a")).Code; c != 200 {
		t.Fatalf("upload: %d", c)
	}
	if err := full(); err != nil {
		t.Fatalf("after one was used: %v", err)
	}
	e.now.Add(int64((16 * time.Minute).Seconds()))
	if err := full(); err != nil {
		t.Fatalf("after they expired: %v", err)
	}
}

func TestOnlySoManyUploadsRunAtOnce(t *testing.T) {
	e := setup(t)
	entered, finish := make(chan struct{}, 100), make(chan struct{})
	allow := e.s.PrincipalFor
	e.s.PrincipalFor = func(ctx context.Context, id int64) (authz.Principal, error) {
		entered <- struct{}{}
		<-finish
		return allow(ctx, id)
	}
	e.exec(t, `INSERT INTO users (id, email, created_at) VALUES (2, 'sam@example.com', 1), (3, 'kim@example.com', 1)`)
	linkOf := func(user int64) string {
		l, err := e.s.Create(context.Background(), user, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return l.Token
	}
	var wg sync.WaitGroup
	start := func(user int64) {
		for i := range limits.MaxUploadsPerPerson {
			token := linkOf(user)
			wg.Add(1)
			go func() {
				defer wg.Done()
				e.post(token, pdf(fmt.Sprint(user, i)))
			}()
			<-entered
		}
	}
	var token string
	refused := func(user int64) {
		token = linkOf(user)
		over := make(chan *httptest.ResponseRecorder)
		go func() { over <- e.post(token, pdf("over")) }()
		select {
		case rec := <-over:
			if rec.Code != 503 || rec.Header().Get("Retry-After") != "10" {
				t.Errorf("one too many of user %d: %d %v", user, rec.Code, rec.Header())
			}
		case <-entered:
			t.Fatalf("one too many of user %d was taken in", user)
		}
	}
	start(1)
	refused(1)
	start(2)
	refused(3)
	if c := e.post(unknown, pdf("a")).Code; c != 404 {
		t.Errorf("unknown link while busy: %d", c)
	}
	close(finish)
	wg.Wait()
	if c := e.post(token, pdf("over")).Code; c != 200 {
		t.Fatalf("once there is room: %d", c)
	}
}

func TestAnUnknownLinkIsAnsweredWhileTheDatabaseIsBeingWritten(t *testing.T) {
	e := setup(t)
	e.s.Log = seclog.New(e.d)
	held, finish, done := make(chan struct{}), make(chan struct{}), make(chan int)
	go func() {
		_ = e.d.Write(context.Background(), func(*sql.Tx) error {
			close(held)
			<-finish
			return nil
		})
	}()
	<-held
	go func() { done <- e.post(unknown, pdf("a")).Code }()
	select {
	case c := <-done:
		close(finish)
		if c != 404 {
			t.Fatalf("code=%d", c)
		}
	case <-time.After(2 * time.Second):
		close(finish)
		<-done
		t.Fatal("it waited for the writer")
	}
}

var anyLink = regexp.MustCompile(`"link":"[0-9a-f]{12}"`)

// logged gives the security log as "kind user ip detail" lines.
func (e *env) logged(t *testing.T) []string {
	t.Helper()
	rows, err := e.d.R.Query(`SELECT kind || ' ' || coalesce(user_id, '-') || ' ' || detail FROM security_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, anyLink.ReplaceAllString(line, `"link":"*"`))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheSecurityLogRecordsUploadsAndRefusals(t *testing.T) {
	e := setup(t)
	e.s.Log = seclog.New(e.d)
	token := e.link(t)
	e.post(token, strings.NewReader("private words"))
	e.upload(t, "private-name.pdf", pdf("a"))
	e.post(token, pdf("a"))
	e.post(unknown, pdf("a"))
	e.post(unknown, pdf("a"))
	want := []string{
		`upload_refused 1 {"bytes":13,"kind":"app","link":"*","outcome":"wrong kind","reason":"not a PDF, JPEG, PNG or HEIC file"}`,
		`upload_link_used 1 {"bytes":16,"document_id":1,"duplicate":false,"kind":"app","link":"*","outcome":"stored"}`,
		`upload_link_used 1 {"bytes":16,"document_id":1,"duplicate":true,"kind":"app","link":"*","outcome":"stored"}`,
		`upload_refused - {"reason":"unknown, used or expired link"}`,
	}
	if got := e.logged(t); !slices.Equal(got, want) {
		t.Fatalf("log:\n%s", strings.Join(got, "\n"))
	}
}

// onEOF runs fn once the whole body has been read.
type onEOF struct {
	r  io.Reader
	fn func()
}

func (o *onEOF) Read(p []byte) (int, error) {
	n, err := o.r.Read(p)
	if errors.Is(err, io.EOF) && o.fn != nil {
		o.fn()
		o.fn = nil
	}
	return n, err
}

func TestAnUploadWhoseLinkIsRemovedWhileItIsSentFilesNothing(t *testing.T) {
	e := setup(t)
	dead := e.post(unknown, pdf("a"))
	rec := e.post(e.link(t), &onEOF{r: pdf("a"), fn: func() {
		if _, err := e.d.W.Exec(`DELETE FROM upload_links`); err != nil {
			t.Error(err)
		}
	}})
	if rec.Code != dead.Code || rec.Body.String() != dead.Body.String() || !maps.EqualFunc(rec.Header(), dead.Header(), slices.Equal) {
		t.Errorf("code=%d header=%v body=%s", rec.Code, rec.Header(), rec.Body)
	}
	if n := e.documents(t); n != 0 {
		t.Fatalf("%d documents", n)
	}
}

func TestARefusalThatUsesTheLastTryAsksForANewLink(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	var last *httptest.ResponseRecorder
	for range limits.UploadLinkTries {
		last = e.post(token, strings.NewReader("just text"))
	}
	if body := last.Body.String(); strings.Contains(body, "same link") || !strings.Contains(body, "new link") {
		t.Fatalf("%d %s", last.Code, body)
	}
}

func TestACollectionNoLongerTheirsIsToldAsSuch(t *testing.T) {
	e := setup(t)
	l, err := e.s.Create(context.Background(), 1, Options{CollectionID: 1})
	if err != nil {
		t.Fatal(err)
	}
	e.s.PrincipalFor = func(context.Context, int64) (authz.Principal, error) {
		return authz.Principal{UserID: 1, Perms: authz.Upload | authz.View, Collections: []int64{2}}, nil
	}
	rec := e.post(l.Token, pdf("a"))
	if body := rec.Body.String(); rec.Code != 403 || !strings.Contains(body, "collection") || !strings.Contains(body, "new link") {
		t.Fatalf("%d %s", rec.Code, body)
	}
}

func TestTheSecurityLogRecordsAnUploadTurnedAwayBeforeItsLinkIsTaken(t *testing.T) {
	for _, c := range []struct {
		name  string
		cause func(*env)
		code  int
		want  string
	}{
		{"too many at once", func(e *env) {
			for i := range limits.MaxUploadsAtOnce {
				e.s.place(&upload{userID: int64(100 + i)}, 0)
			}
		}, 503,
			`upload_refused 1 {"bytes":16,"kind":"app","link":"*","outcome":"busy","reason":"too many uploads at once"}`},
		{"the link cannot be read", func(e *env) { e.exec(t, `ALTER TABLE upload_links RENAME TO elsewhere`) }, 500,
			`upload_refused - {"reason":"link could not be checked"}`},
		{"the link cannot be taken", func(e *env) {
			e.exec(t, `CREATE TRIGGER refuse BEFORE UPDATE ON upload_links BEGIN SELECT RAISE(ABORT, 'no'); END`)
		}, 500, `upload_refused 1 {"bytes":16,"kind":"app","link":"*","outcome":"failed","reason":"link could not be checked"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			e.s.Log = seclog.New(e.d)
			token := e.link(t)
			c.cause(e)
			if got := e.post(token, pdf("a")).Code; got != c.code {
				t.Fatalf("code = %d, want %d", got, c.code)
			}
			if got := e.logged(t); !slices.Equal(got, []string{c.want}) {
				t.Errorf("log: %v", got)
			}
		})
	}
}

func (e *env) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := e.d.W.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func TestAnUploadSucceedsWhenTheSecurityLogCannotBeWritten(t *testing.T) {
	e := setup(t)
	e.s.Log = seclog.New(e.d)
	e.exec(t, `CREATE TRIGGER refuse BEFORE INSERT ON security_log BEGIN SELECT RAISE(ABORT, 'no'); END`)
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	if rec := e.post(e.link(t), pdf("a")); rec.Code != 200 || e.documents(t) != 1 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	for _, want := range []string{"kind=upload_link_used", "document_id=1"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the error line lacks %s: %s", want, &log)
		}
	}
}

func TestALinkThatCannotBeFreedAsksForANewOne(t *testing.T) {
	e := setup(t)
	e.exec(t, `CREATE TRIGGER held BEFORE UPDATE OF used_at ON upload_links WHEN new.used_at IS NULL
		BEGIN SELECT RAISE(ABORT, 'no'); END`)
	rec := e.post(e.link(t), strings.NewReader("hello"))
	if rec.Code != http.StatusUnsupportedMediaType || !strings.Contains(rec.Body.String(), "ask once for a new link") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestARefusalDoesNotLeaveTheLongDeadlineForTheRestOfTheBody(t *testing.T) {
	e := setup(t)
	w := &deadlined{ResponseRecorder: httptest.NewRecorder()}
	e.mux.ServeHTTP(w, request(context.Background(), e.link(t), strings.NewReader("just text")))
	if w.Code != 415 || w.at.After(time.Now().Add(limits.DropReadDeadline)) {
		t.Fatalf("code=%d deadline %v away", w.Code, time.Until(w.at))
	}
}

func TestASenderThatHangsUpIsLoggedAsSuch(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	e := setup(t)
	e.s.Log = seclog.New(e.d)
	e.post(e.link(t), failing(io.ErrUnexpectedEOF))
	want := []string{`upload_refused 1 {"bytes":9,"kind":"app","link":"*","outcome":"broken off","reason":"the sender hung up"}`}
	if got := e.logged(t); !slices.Equal(got, want) || strings.Contains(buf.String(), "level=ERROR") {
		t.Fatalf("log: %v\n%s", got, &buf)
	}
}

func TestOnlyArchivesOwnFailuresLeaveTheTriesAlone(t *testing.T) {
	for _, c := range []struct {
		err   error
		spent bool
	}{
		{ingest.ErrNoSpace, false},
		{io.ErrClosedPipe, true},
		{&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, true},
	} {
		e := setup(t)
		token := e.link(t)
		for range limits.UploadLinkTries {
			e.post(token, failing(c.err))
		}
		if code := e.post(token, pdf("a")).Code; (code == 404) != c.spent {
			t.Errorf("%v: then %d", c.err, code)
		}
	}

	e := setup(t)
	allow := e.s.PrincipalFor
	e.s.PrincipalFor = func(context.Context, int64) (authz.Principal, error) { return authz.Principal{}, errors.New("broken") }
	token := e.link(t)
	var last *httptest.ResponseRecorder
	for range limits.UploadLinkTries + 1 {
		last = e.post(token, pdf("a"))
	}
	if last.Code != 500 || !strings.Contains(last.Body.String(), "same link") {
		t.Fatalf("own failure: %d %s", last.Code, last.Body)
	}
	e.s.PrincipalFor = allow
	if code := e.post(token, pdf("a")).Code; code != 200 {
		t.Fatalf("once mended: %d", code)
	}
}

func TestAFormUploadIsToldToSendTheFileItself(t *testing.T) {
	e := setup(t)
	e.s.Log = seclog.New(e.d)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "bill.pdf")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(part, pdf("a"))
	_ = form.Close()
	req := request(context.Background(), e.link(t), &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 415 || !strings.Contains(rec.Body.String(), "request body") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	want := `upload_refused 1 {"bytes":256,"kind":"app","link":"*","outcome":"wrong kind","reason":"the file was sent as a form"}`
	if got := e.logged(t); len(got) != 1 || got[0] != want {
		t.Fatalf("log: %q", got)
	}
}

func TestTheSenderOfAPaperThatWaitsIsNotToldOfAQuestion(t *testing.T) {
	e := setup(t)
	if rec := e.post(e.link(t), pdf("waits")); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, err := e.d.W.Exec(`UPDATE documents SET status = 'needs_look', step = 'copy', held = 1`); err != nil {
		t.Fatal(err)
	}
	rec := e.post(e.link(t), pdf("waits"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"processing"`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
