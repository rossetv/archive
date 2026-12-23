package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/seclog"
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
