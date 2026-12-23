package oauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rossetv/archive/internal/seclog"
)

func TestSecurityLogLinesAreWrittenWhenTheRequestHasEnded(t *testing.T) {
	e := newEnv(t)
	log := seclog.New(e.s.DB)
	e.s.Log = log
	ctx, end := context.WithCancel(context.Background())
	defer end()
	// The address is asked for just before the line is written, so the request ends there.
	e.s.ClientIP = func(*http.Request) string { end(); return "203.0.113.9" }
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/oauth/authorize", nil)

	e.s.switchAccount(httptest.NewRecorder(), r, e.user, 0, request{})
	e.s.logConnected(ctx, e.user, r, "a client")

	entries, _, err := log.List(context.Background(), 0, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("the log holds %+v, %v", entries, err)
	}
}
