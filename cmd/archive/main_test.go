package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/maintenance"
)

func TestReadLimit(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	max := write("max", "max\n")
	v1 := write("v1", "805306368\n")
	huge := write("huge", "9223372036854771712\n")
	if n, ok := readLimit(max, v1); !ok || n != 805306368 {
		t.Fatalf("falls through unlimited v2 to v1: %d %v", n, ok)
	}
	if _, ok := readLimit(max, huge, filepath.Join(dir, "missing")); ok {
		t.Fatal("unlimited reported as a limit")
	}
}

func TestMemoryLimitFollowsTheContainerOrFallsBack(t *testing.T) {
	if got := memoryLimit(1000<<20, true); got != 800<<20 {
		t.Errorf("container limit 1000 MiB gave %d MiB, want 800", got>>20)
	}
	if got := memoryLimit(0, false); got != defaultMemoryLimit {
		t.Errorf("no container limit gave %d MiB, want the default", got>>20)
	}
}

func TestRecoverWithoutAnInstallFails(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"recover", "--data", t.TempDir()}, &out, &errb); code != 1 || out.Len() != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errb.String())
	}
}

func TestServeAnswersHealthzThenStopsOnCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	data := filepath.Join(t.TempDir(), "data")
	// With maintenance just run, the start runs none: its snapshot would make
	// the data folder again while the test has it moved away.
	a, err := app.New(context.Background(), app.Config{Data: data})
	if err != nil {
		t.Fatal(err)
	}
	err = a.Maintenance.Settings.Put(context.Background(), maintenance.KeyLast, maintenance.Result{At: time.Now()})
	_ = a.Close()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	var out, errb bytes.Buffer
	go func() { done <- run(ctx, []string{"serve", "--data", data, "--addr", addr}, &out, &errb) }()

	var herr error
	for range 100 {
		if herr = healthcheck(ctx, addr); herr == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if herr != nil {
		t.Fatalf("healthcheck: %v (%s)", herr, errb.String())
	}
	if err := os.Rename(data, data+".away"); err != nil {
		t.Fatal(err)
	}
	if err := healthcheck(ctx, addr); err == nil {
		t.Error("healthcheck passes with the data folder gone")
	}
	if err := os.Rename(data+".away", data); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(data, "files", "files")); err != nil {
		t.Fatal(err)
	}
	if err := healthcheck(ctx, addr); err == nil {
		t.Error("healthcheck passes with the files folder gone")
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errb.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
	if err := healthcheck(context.Background(), addr); err == nil {
		t.Fatal("healthcheck passes with no server")
	}
}

func TestShutdownLetsInFlightRequestFinish(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		// Returns only once the request's own context ends or the wait runs out.
		select {
		case <-r.Context().Done():
			http.Error(w, "request context cancelled", http.StatusInternalServerError)
		case <-time.After(300 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveUntilDone(ctx, ln, h, time.Minute, func() {}) }()

	type result struct {
		code int
		err  error
	}
	res := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err != nil {
			res <- result{err: err}
			return
		}
		_ = resp.Body.Close()
		res <- result{code: resp.StatusCode}
	}()
	<-started
	cancel()

	r := <-res
	if r.err != nil || r.code != http.StatusOK {
		t.Fatalf("in-flight request: code=%d err=%v", r.code, r.err)
	}
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

func TestAConnectionThatSentNothingDoesNotHoldUpTheStop(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveUntilDone(ctx, ln, http.NotFoundHandler(), time.Minute, func() {}) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Connections are taken in turn: once this one is answered, the server has the one before.
	resp, err := http.Get("http://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	cancel()
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

func TestARequestStillRunningIsToldToCutItsUploadInTimeToAnswer(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started, cut := make(chan struct{}), make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		select {
		case <-cut:
		case <-time.After(2 * shutdownTimeout):
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveUntilDone(ctx, ln, h, time.Minute, func() { close(cut) }) }()
	go func() {
		<-started
		cancel()
	}()
	resp, err := http.Get("http://" + ln.Addr().String())
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	_ = resp.Body.Close()
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

func TestRecoverRejectsABaseThatIsNotAnHTTPURL(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, err := app.New(ctx, app.Config{Data: dir})
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := a.Auth.EnsureSetupLink(ctx)
	if err == nil {
		_, err = a.Auth.CompleteSetup(ctx, tok, "alex@example.com", "Alex")
	}
	_ = a.Close()
	if err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if code := run(ctx, []string{"recover", "--data", dir, "--base", "not a url"}, &out, &errb); code != 1 || out.Len() != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errb.String())
	}
	if !strings.Contains(errb.String(), "not an absolute http(s) URL") {
		t.Fatalf("not the base error: %q", errb.String())
	}
}

func TestAnOversizedRequestHeaderIsRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveUntilDone(ctx, ln, http.NotFoundHandler(), time.Minute, func() {}) }()
	defer func() {
		cancel()
		<-served
	}()
	req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Big", strings.Repeat("a", 100<<10))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// served runs the real server over h and returns a connection to it.
func served(t *testing.T, h http.Handler, bodyWait time.Duration) (net.Conn, *bufio.Reader) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveUntilDone(ctx, ln, h, bodyWait, func() {}) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = c.Close()
		cancel()
		<-done
	})
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	return c, bufio.NewReader(c)
}

func TestARequestNoRouteTakesIsNotWaitedForWhenItsBodyStops(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, head string
		want       int
	}{
		{"the server as a whole", "OPTIONS * HTTP/1.1\r\n", http.StatusBadRequest},
		{"an expectation nobody meets", "POST / HTTP/1.1\r\nExpect: nothing\r\n", http.StatusExpectationFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			conn, br := served(t, http.NewServeMux(), 200*time.Millisecond)
			if _, err := io.WriteString(conn, c.head+"Host: a\r\nContent-Length: 10\r\n\r\nabc"); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(br, nil)
			if err != nil {
				t.Fatalf("no answer: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != c.want {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			if _, err := io.Copy(io.Discard, br); err != nil {
				t.Fatalf("connection kept: %v", err)
			}
		})
	}
}

func TestARequestWithNoBodyOutlastsTheBodyWait(t *testing.T) {
	t.Parallel()
	const wait = 100 * time.Millisecond
	conn, br := served(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			w.WriteHeader(http.StatusInternalServerError)
		case <-time.After(3 * wait):
		}
	}), wait)
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: a\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// healthFixture answers health checks over a new database, on a clock the test moves.
func healthFixture(t *testing.T) (*db.DB, *time.Time, func() *httptest.ResponseRecorder) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "files", "files"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "archive.db")
	d, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	h := healthz(http.NotFoundHandler(), d.R, path, func() time.Time { return now })
	return d, &now, func() *httptest.ResponseRecorder {
		// Cut short, so that a read left waiting does not take its whole limit.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/healthz", nil))
		return rec
	}
}

func TestABusyWriterDoesNotMakeTheProgramUnhealthy(t *testing.T) {
	d, _, ask := healthFixture(t)
	tx, err := d.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE t (a)`); err != nil {
		t.Fatal(err)
	}
	// NotFound is the stand-in for the program's own answer.
	if got := ask().Code; got != http.StatusNotFound {
		t.Fatalf("status = %d", got)
	}
}

func TestADatabaseThatCannotBeReadIsUnhealthyAndSaysNoMore(t *testing.T) {
	d, _, ask := healthFixture(t)
	_ = d.R.Close()
	rec := ask()
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != "unhealthy\n" {
		t.Fatalf("answer = %d %q", rec.Code, rec.Body)
	}
}

func TestASlowReadIsUnhealthyOnlyAfterALongSilence(t *testing.T) {
	d, now, ask := healthFixture(t)
	// Every reader is taken, as under a heavy load.
	for range d.R.Stats().MaxOpenConnections {
		c, err := d.R.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
	}
	// Nobody asked for an hour: the silence starts with the first check that gets no answer.
	*now = now.Add(time.Hour)
	if got := ask().Code; got != http.StatusNotFound {
		t.Fatalf("the first check with no answer: %d", got)
	}
	*now = now.Add(healthSilence - time.Second)
	if got := ask().Code; got != http.StatusNotFound {
		t.Fatalf("soon after it: %d", got)
	}
	*now = now.Add(2 * time.Second)
	if got := ask().Code; got != http.StatusServiceUnavailable {
		t.Fatalf("long after it: %d", got)
	}
}

func TestAFullDiskIsNotAReasonToRestart(t *testing.T) {
	d, _, _ := healthFixture(t)
	if _, err := d.W.Exec(`PRAGMA max_page_count = 1`); err != nil {
		t.Fatal(err)
	}
	_, err := d.W.Exec(`CREATE TABLE t AS SELECT zeroblob(16 << 20)`)
	if err == nil || !restartWouldNotHelp(err) {
		t.Fatalf("error = %v", err)
	}
}

func TestAStartDoesNotHideThatTheStoredFilesAreGone(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	a, err := app.New(ctx, app.Config{Data: data})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.DB.W.Exec(`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1);
		INSERT INTO documents (collection_id, owner_id, title, filename, mime, sha256, source, created_at, updated_at)
		SELECT id, 1, 'Bill', 'b.pdf', 'application/pdf', printf('%064d', 1), 'upload', 1, 1 FROM collections WHERE is_default`)
	_ = a.Close()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(ctx)
	done := make(chan int, 1)
	var out, errb bytes.Buffer
	go func() { done <- run(ctx, []string{"serve", "--data", data, "--addr", addr}, &out, &errb) }()
	defer func() {
		cancel()
		<-done
	}()
	var herr error
	for range 100 {
		// Until the server answers at all.
		if herr = healthcheck(ctx, addr); herr == nil || strings.Contains(herr.Error(), "status") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if herr == nil || !strings.Contains(herr.Error(), "503") {
		t.Errorf("healthcheck = %v", herr)
	}
	if _, err := os.Stat(filepath.Join(data, "files", "files")); err == nil {
		t.Error("the start made the folder again")
	}
}

func TestALostFilesFolderIsNotMadeAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, holds string
		lost        bool
	}{
		{"a new or empty archive", `SELECT 1`, false},
		{"documents", `INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1);
			INSERT INTO documents (collection_id, owner_id, title, filename, mime, sha256, source, created_at, updated_at)
			SELECT id, 1, 'Bill', 'b.pdf', 'application/pdf', printf('%064d', 1), 'upload', 1, 1 FROM collections WHERE is_default`, true},
		{"only held mail", `INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at)
			VALUES ('alex@example.com', 1, printf('%064d', 1), 1, 2)`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			data := t.TempDir()
			a, err := app.New(ctx, app.Config{Data: data})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Close() })
			if _, err := a.DB.W.Exec(c.holds); err != nil {
				t.Fatal(err)
			}
			folder := filepath.Join(data, "files", "files")
			// Whatever app.New made, the start under test finds no folder.
			if err := os.RemoveAll(folder); err != nil {
				t.Fatal(err)
			}
			if err := keepStoredFiles(ctx, a, data); err != nil {
				t.Fatal(err)
			}
			_, _, err = a.Files.Put(ctx, strings.NewReader("x"), 1)
			if c.lost && err == nil {
				t.Error("the upload was stored")
			}
			if _, err := os.Stat(folder); (err != nil) != c.lost {
				t.Errorf("folder: %v", err)
			}
		})
	}
}

func TestServeRefusesAMalformedHandoverSetting(t *testing.T) {
	t.Setenv("ARCHIVE_HANDOVER", "https://budget.example.com/drop#")
	var out, errb bytes.Buffer
	// Cancelled, so that a start that goes ahead ends at once.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code := run(ctx, []string{"serve", "--data", t.TempDir(), "--addr", "127.0.0.1:0"}, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "ARCHIVE_HANDOVER") {
		t.Fatalf("code=%d err=%q", code, errb.String())
	}
}
