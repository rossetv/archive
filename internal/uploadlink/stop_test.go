package uploadlink

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rossetv/archive/internal/seclog"
)

func TestAnUploadStillArrivingWhenArchiveStopsIsAnsweredAndItsLinkKept(t *testing.T) {
	e := setup(t)
	token := e.link(t)
	stopping, stop := context.WithCancel(context.Background())
	defer stop()
	e.s.Stopping, e.s.Log = stopping, seclog.New(e.d)
	srv := httptest.NewServer(e.mux)
	defer srv.Close()

	body, send := io.Pipe()
	defer func() { _ = send.Close() }()
	go func() {
		_, _ = io.Copy(send, pdf("a"))
		// The rest never comes.
		stop()
	}()
	res, err := http.Post(srv.URL+"/drop/"+token, "application/pdf", body)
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
	want := `upload_refused 1 {"reason":"Archive stopped during the upload"}`
	if got := e.logged(t); len(got) != 1 || got[0] != want {
		t.Fatalf("log: %q", got)
	}
}
