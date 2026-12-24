package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/uploadlink"
)

func (f *fixture) ask(method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader("")))
	return rec
}

func TestNoAddressUnderDropIsRedirectedOrShowsTheApp(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/drop", "/drop/x", "//drop/x", "/drop/x/../y", "/mcp/../drop/x"} {
		rec := f.ask(http.MethodGet, path)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Location") != "" {
			t.Errorf("GET %s = %d to %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestDropHasItsOwnRequestCountAndRecordsWhenItIsFull(t *testing.T) {
	f := newFixture(t)
	for range publicRatePerMinute {
		f.ask(http.MethodGet, "/drop/x/y")
	}
	for _, path := range []string{"/drop/x/y", "/drop/token", "/drop"} {
		if rec := f.ask(http.MethodPost, path); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("%s after the limit = %d", path, rec.Code)
		}
	}
	for _, path := range []string{"/oauth/token", "/oauth/register"} {
		if rec := f.ask(http.MethodPost, path); rec.Code == http.StatusTooManyRequests {
			t.Errorf("%s shares the count of /drop", path)
		}
	}
	if n := f.securityKinds(t, seclog.UploadRefused); n != 1 {
		t.Fatalf("security log holds %d entries, want 1", n)
	}
	entries, _, err := seclog.New(f.app.DB).List(context.Background(), 0, 1)
	if err != nil || len(entries) != 1 || entries[0].IP != "192.0.2.1" {
		t.Fatalf("entry %+v %v", entries, err)
	}
}

func TestUploadLinksRecordInTheSecurityLog(t *testing.T) {
	if newFixture(t).app.Uploads.Log == nil {
		t.Fatal("upload links have no security log")
	}
}

func (f *fixture) link(t *testing.T) string {
	t.Helper()
	l, err := f.app.Uploads.Create(context.Background(), f.alex.UserID, uploadlink.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return l.Token
}

// drop sends body through the app's own handler, with one X-Upload-Token header for each token.
func (f *fixture) drop(method, path string, body io.Reader, tokens ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	for _, token := range tokens {
		req.Header.Add("X-Upload-Token", token)
	}
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, req)
	return rec
}

func (f *fixture) byHeader(token, text string) int {
	return f.drop(http.MethodPost, "/drop", bytes.NewReader(textPDF(text)), token).Code
}

func TestALinkSentToManyTimesAtOnceTakesOneFile(t *testing.T) {
	f := newFixture(t)
	token := f.link(t)
	var wg sync.WaitGroup
	var filed atomic.Int32
	for i := range limits.MaxUploadsAtOnce {
		wg.Go(func() {
			switch c := f.byHeader(token, "file "+strconv.Itoa(i)); c {
			case http.StatusOK:
				filed.Add(1)
			case http.StatusNotFound:
			default:
				t.Errorf("file %d = %d", i, c)
			}
		})
	}
	wg.Wait()
	if got := f.ids(t, f.alex, ""); filed.Load() != 1 || len(got) != 1 {
		t.Fatalf("%d taken, filed %v", filed.Load(), got)
	}
}

// unread is a body nobody may read.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body was read")
	return 0, errors.New("read")
}

func TestADropWithoutOneKnownTokenIsRefusedUnreadAndWithoutTheWriter(t *testing.T) {
	f := newFixture(t)
	token := f.link(t)
	other := f.link(t)
	unknown := strings.Repeat("A", len(token))
	var want string

	held, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_ = f.app.DB.Write(context.Background(), func(*sql.Tx) error {
			close(held)
			<-finish
			return nil
		})
	}()
	<-held
	go func() {
		defer close(done)
		for _, c := range []struct {
			name, path string
			tokens     []string
		}{
			{"unknown", "/drop", []string{unknown}},
			{"missing", "/drop", nil},
			{"empty", "/drop", []string{""}},
			{"twice the same", "/drop", []string{token, token}},
			{"two links", "/drop", []string{token, other}},
			{"two in one line", "/drop", []string{token + ", " + other}},
			{"cut short", "/drop", []string{token[1:]}},
			{"too long", "/drop", []string{token + "A"}},
			{"padded", "/drop", []string{token + "="}},
			{"not base64url", "/drop", []string{token[:len(token)-2] + "+/"}},
			{"in the query", "/drop?token=" + token, nil},
		} {
			rec := f.drop(http.MethodPost, c.path, unread{t}, c.tokens...)
			if want == "" {
				want = rec.Body.String()
			}
			if rec.Code != http.StatusNotFound || rec.Body.String() != want || !strings.Contains(want, "ask once for a new link") {
				t.Errorf("%s = %d %s", c.name, rec.Code, rec.Body)
			}
			if h := rec.Header(); h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" {
				t.Errorf("%s: headers %v", c.name, h)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Error("a refusal waited for the writer")
	}
	close(finish)
	<-done

	var tries int
	if err := f.app.DB.R.QueryRow(`SELECT sum(tries) FROM upload_links`).Scan(&tries); err != nil || tries != 0 {
		t.Fatalf("%d tries counted (%v)", tries, err)
	}
	if c := f.byHeader(token, "still good"); c != http.StatusOK {
		t.Fatalf("the link afterwards = %d", c)
	}
}

func TestACodeInThePathGetsTheDeadLinksAnswerUnreadAndUnlogged(t *testing.T) {
	log, old := &lines{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	f := newFixture(t)
	token := f.link(t)
	for _, path := range []string{"/drop/" + token, "/drop/" + token + "?filename=a.pdf", "/drop%23" + token, "/drop/%23" + token,
		"/%64rop%23" + token, "//drop%23" + token, "/drop/", "/drop/a/b"} {
		for _, tokens := range [][]string{nil, {token}} {
			rec := f.drop(http.MethodPost, path, unread{t}, tokens...)
			if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "ask once for a new link") ||
				strings.Contains(rec.Body.String(), token) || rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("POST %s with %d codes = %d %s", path, len(tokens), rec.Code, rec.Body)
			}
			for _, method := range []string{http.MethodGet, http.MethodPut} {
				if rec := f.drop(method, path, unread{t}, tokens...); rec.Code != http.StatusNotFound || rec.Header().Get("Location") != "" {
					t.Errorf("%s %s = %d %s", method, path, rec.Code, rec.Body)
				}
			}
		}
	}
	if n := f.securityKinds(t, seclog.UploadRefused); n != 0 || strings.Contains(log.String(), token) {
		t.Errorf("%d entries in the security log, and the program's log:\n%s", n, log)
	}
	if c := f.byHeader(token, "at last"); c != http.StatusOK {
		t.Fatalf("the link afterwards = %d", c)
	}
}

func TestATokenInTheHeaderOpensNoOtherAddressOrMethod(t *testing.T) {
	f := newFixture(t)
	token := f.link(t)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/drop", 405},
		{"HEAD", "/drop", 405},
		{"PUT", "/drop", 405},
		{"OPTIONS", "/drop", 405},
		{"POST", "/drop/", 404},
		{"POST", "//drop", 404},
		{"POST", "/drop/.", 404},
		{"POST", "/x/../drop", 404},
		{"POST", "/%64rop", 404},
		{"POST", "/drop%2F", 404},
		{"POST", "/DROP", 405},
		{"POST", "/api/documents", 403},
	} {
		rec := f.drop(c.method, c.path, bytes.NewReader(textPDF("elsewhere")), token)
		name := c.method + " " + c.path
		if rec.Code != c.want || rec.Header().Get("Location") != "" {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
		if c.path == "/drop" && (rec.Header().Get("Allow") != "POST" || rec.Header().Get("Cache-Control") != "no-store") {
			t.Errorf("%s: headers %v", name, rec.Header())
		}
	}
	if c := f.byHeader(token, "at last"); c != http.StatusOK {
		t.Fatalf("the link afterwards = %d", c)
	}
}

func TestAFileSentByHeaderTakesItsNameFromTheAddress(t *testing.T) {
	f := newFixture(t)
	rec := f.drop(http.MethodPost, "/drop?filename=Boiler%20bill.pdf", bytes.NewReader(textPDF("Boiler")), f.link(t))
	var name string
	if err := f.app.DB.R.QueryRow(`SELECT filename FROM documents`).Scan(&name); err != nil || name != "Boiler bill.pdf" {
		t.Fatalf("%d %s: named %q (%v)", rec.Code, rec.Body, name, err)
	}
}

// lines is a log that may be read while it is written.
type lines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestNoLogHoldsATokenFromTheHeaderOrAnAddress(t *testing.T) {
	log, old := &lines{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	f := newFixture(t)
	used, broken := f.link(t), f.link(t)
	all := func(token string) {
		f.byHeader(token, "a file")
		f.drop(http.MethodPost, "/drop", strings.NewReader("just text"), token, token)
		f.drop(http.MethodPost, "/drop/"+token, strings.NewReader("just text"))
		f.drop(http.MethodGet, "/drop", nil, token)
	}
	all(used)
	if _, err := f.app.DB.W.Exec(`CREATE TRIGGER refuse BEFORE UPDATE ON upload_links BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	all(broken)
	if !strings.Contains(log.String(), "upload link claim failed") {
		t.Fatalf("the failure was not logged: %s", log)
	}
	var kept string
	if err := f.app.DB.R.QueryRow(`SELECT group_concat(kind || detail) FROM security_log`).Scan(&kept); err != nil || !strings.Contains(kept, seclog.UploadLinkUsed) {
		t.Fatalf("security log %q (%v)", kept, err)
	}
	for _, token := range []string{used, broken} {
		if strings.Contains(log.String(), token) || strings.Contains(kept, token) {
			t.Errorf("a token was logged:\n%s\n%s", log, kept)
		}
	}
}
