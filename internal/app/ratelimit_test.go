package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestFloodingNewAddressesDoesNotResetACallerAtItsLimit(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	l := newLimiter(2, func() time.Time { return now })
	for i := 0; i < rateMaxKeys-1; i++ {
		l.allow("10.1." + strconv.Itoa(i>>8) + "." + strconv.Itoa(i&255))
	}
	now = now.Add(10 * time.Second)
	l.allow("192.0.2.1")
	l.allow("192.0.2.1")
	if l.allow("192.0.2.1") {
		t.Fatal("third request inside the window allowed")
	}

	now = now.Add(10 * time.Second)
	for i := 0; i < 200; i++ {
		l.allow("10.2." + strconv.Itoa(i>>8) + "." + strconv.Itoa(i&255))
	}
	if l.allow("192.0.2.1") {
		t.Fatal("flooding reset the counter")
	}
	if len(l.hits) > rateMaxKeys {
		t.Fatalf("limiter holds %d callers", len(l.hits))
	}
}

func TestTooManyTriesAnswersInTheShapeTheCallerReads(t *testing.T) {
	h := newLimiter(0, time.Now).limited(http.NotFoundHandler())
	for path, field := range map[string]string{"/api/auth/login": "error", "/oauth/token": "error_description"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", path, nil))
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
			t.Fatalf("%s: %d %q %v", path, rec.Code, rec.Body, err)
		}
		if body[field] != "too many tries; wait a minute and try again" {
			t.Errorf("%s: %v", path, body)
		}
		if field == "error_description" && body["error"] != "temporarily_unavailable" {
			t.Errorf("%s: %v", path, body)
		}
	}
}
