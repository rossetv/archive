package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/seclog"
)

func TestSecurityLogLinesAreWrittenWhenTheRequestHasEnded(t *testing.T) {
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ended, end := context.WithCancel(context.Background())
	end()
	log := seclog.New(d)
	signIn := &AuthDeps{SecLog: log}
	signIn.log(ended, seclog.SessionEnded, 0, nil)
	signIn.logFailed(ended, "password")
	(&Docs{SecLog: log}).audit(httptest.NewRequestWithContext(ended, http.MethodPost, "/", nil), seclog.TrashEmptied, nil)

	entries, _, err := log.List(context.Background(), 0, 10)
	if err != nil || len(entries) != 3 {
		t.Fatalf("the log holds %+v, %v", entries, err)
	}
}
