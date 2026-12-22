package ai

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAHundredCallsShareAHandfulOfConnections(t *testing.T) {
	var opened atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	s.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			opened.Add(1)
		}
	}
	s.Start()
	t.Cleanup(s.Close)
	for range 100 {
		if err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := opened.Load(); n > 4 {
		t.Fatalf("%d connections for 100 calls", n)
	}
	if transport.IdleConnTimeout <= 0 {
		t.Fatal("idle connections are never closed")
	}
}
