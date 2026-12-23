package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/seclog"
)

func TestSecurityLogLinesAreWrittenWhenTheRequestHasEnded(t *testing.T) {
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := d.W.Exec(`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`); err != nil {
		t.Fatal(err)
	}
	ended, end := context.WithCancel(context.Background())
	end()
	log := seclog.New(d)
	signIn := &AuthDeps{SecLog: log}
	signIn.log(ended, seclog.SessionEnded, 0, nil)
	signIn.logFailed(ended, "password")
	(&Docs{SecLog: log}).audit(httptest.NewRequestWithContext(ended, http.MethodPost, "/", nil), seclog.TrashEmptied, nil)

	gateway := &Server{auth: &auth.Service{DB: d}, seclog: log}
	gateway.accessSignedIn(ended, 1, cfaccess.Claims{Subject: "s"})
	gateway.accessRefused(ended, "sam@example.com")

	entries, _, err := log.List(context.Background(), 0, 10)
	if err != nil || len(entries) != 5 {
		t.Fatalf("the log holds %+v, %v", entries, err)
	}
}
