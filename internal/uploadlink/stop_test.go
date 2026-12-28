package uploadlink

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
)

// thenStop calls stop once the server has read left bytes of a body.
type thenStop struct {
	io.ReadCloser
	left int
	stop func()
}

func (b *thenStop) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.left -= n; b.left <= 0 {
		b.stop()
	}
	return n, err
}

func TestAnUploadStillArrivingWhenArchiveStopsIsAnsweredAndItsLinkKept(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	stopping, stop := context.WithCancel(context.Background())
	defer stop()
	e.s.Stopping, e.s.Log = stopping, seclog.New(e.d)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = &thenStop{ReadCloser: r.Body, left: pdf("a").Len(), stop: stop}
		e.mux.ServeHTTP(w, r)
	}))
	defer srv.Close()

	body, send := io.Pipe()
	defer func() { _ = send.Close() }()
	// The pipe stays open: the rest never comes.
	go func() { _, _ = io.Copy(send, pdf("a")) }()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/drop", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(TokenHeader, token)
	// Bounded, for a server that never reads it all.
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	var free int
	if err := e.d.R.QueryRow(`SELECT count(*) FROM upload_links WHERE used_at IS NULL AND tries = 0`).Scan(&free); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusServiceUnavailable || free != 1 || e.documents(t) != 0 {
		t.Fatalf("status=%d free=%d", res.StatusCode, free)
	}
	want := `upload_refused 1 {"bytes":16,"kind":"app","link":"*","outcome":"failed","reason":"Archive stopped during the upload"}`
	if got := e.logged(t); len(got) != 1 || got[0] != want {
		t.Fatalf("log: %q", got)
	}
}

func TestAFinishedUploadIsAnsweredInFullWhenItsRequestIsCutOff(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	ctx, cut := context.WithCancel(context.Background())
	defer cut()
	e.s.PublicURL = func(ctx context.Context) (string, error) { return "https://archive.example.com", ctx.Err() }
	// Asked again as the document is made, when the whole file is in.
	inner, asked := e.s.PrincipalFor, 0
	e.s.PrincipalFor = func(ctx context.Context, id int64) (authz.Principal, error) {
		if asked++; asked == 2 {
			cut()
		}
		return inner(ctx, id)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, request(ctx, token, pdf("a")))
	for _, want := range []string{`"status":`, `"title":`, `"url":`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%d %s lacks %s", rec.Code, rec.Body, want)
		}
	}
}
