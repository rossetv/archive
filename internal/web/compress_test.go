package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOnlyLargeJSONAnswersToGETAPIAreCompressed(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", 2000)
	raw := func(ctype, disposition string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", ctype)
			if disposition != "" {
				w.Header().Set("Content-Disposition", disposition)
			}
			_, _ = io.WriteString(w, big)
		}
	}
	reg := Routes(Areas{Library: func(r *Registry) {
		bigJSON := func(w http.ResponseWriter, _ *http.Request) { JSON(w, http.StatusTeapot, big) }
		r.HandlePublic("GET", "/api/big", bigJSON)
		r.HandlePublic("POST", "/api/big", bigJSON)
		r.HandlePublic("GET", "/elsewhere", bigJSON)
		r.HandlePublic("GET", "/api/small", func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, "a") })
		r.HandlePublic("GET", "/api/image", raw("image/png", ""))
		r.HandlePublic("GET", "/api/download", raw("application/json", "attachment"))
	}})
	f := newSweepFixture(t)
	h := New(Deps{Auth: f.Auth, Settings: f.Settings, Verifier: noVerifier{}, Static: testShell()}, reg)
	for _, c := range []struct {
		method, path string
		gzipped      bool
	}{
		{"GET", "/api/big", true},
		{"GET", "/api/small", false},
		{"POST", "/api/big", false},
		{"GET", "/elsewhere", false},
		{"GET", "/api/image", false},
		{"GET", "/api/download", false},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		r.Header.Set("X-Archive", "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := serve(h, r)
		if got := rec.Header().Get("Content-Encoding") == "gzip"; got != c.gzipped {
			t.Errorf("%s %s: gzipped %v, want %v", c.method, c.path, got, c.gzipped)
			continue
		}
		if c.gzipped {
			if rec.Code != http.StatusTeapot || gunzip(t, rec.Body) != `"`+big+"\"\n" {
				t.Errorf("%s: status %d or body changed", c.path, rec.Code)
			}
		}
	}
	// A client that does not ask gets the bytes as they are.
	if got := serve(h, httptest.NewRequest("GET", "/api/big", nil)); got.Header().Get("Content-Encoding") != "" || got.Body.Len() < 2000 {
		t.Errorf("unasked: %v", got.Header())
	}
}
