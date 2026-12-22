package pipeline

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/store"
)

func TestRetryAllLeavesOutAPageAPersonHasAlreadyHadReadAgain(t *testing.T) {
	e := newEnv(t, 0)
	refuse, calls := "second", 0
	e.onReading(t, func(w http.ResponseWriter, _, images int) bool {
		calls++
		switch {
		case refuse == "second":
			return refuseSecondPage(w, calls-1, images)
		case refuse == "all":
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		return false
	})
	// read sets how the model answers and waits for the reading that follows.
	read := func(id int64, answer, what, status string) {
		t.Helper()
		e.jobsIdle(t)
		e.fake.mu.Lock()
		refuse, calls = answer, 0
		e.fake.mu.Unlock()
		e.rerun(t, id, what)
		e.status(t, id, status)
		e.jobsIdle(t)
	}
	offered := func(id int64) bool {
		t.Helper()
		w, err := store.New(e.db).Waiting(context.Background(), e.alex)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(w.Retry, id)
	}
	id := e.upload(t, "scans.pdf", mixedPDF(scanPage, scanPage, scanPage))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if !offered(id) {
		t.Fatal("a page not yet tried again is left out")
	}

	read(id, "all", "retry", "needs_look")
	doc, err := store.New(e.db).Get(context.Background(), e.alex, id)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Cause != "unread_pages" || !doc.CanRetry {
		t.Fatalf("on the document itself: %q, retry %v", doc.Cause, doc.CanRetry)
	}
	if offered(id) {
		t.Fatal("Retry all offers a page that was already tried again")
	}

	// Once every page is read, a page that a later reading misses is a new one.
	read(id, "none", "retry", "ready")
	// As a later reading that misses a page leaves it.
	if _, err := e.db.W.Exec(`UPDATE documents SET status = 'needs_look', step = 'retry', missed_pages = '[2]' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if !offered(id) {
		t.Error("a page missed after all were read is left out")
	}
}
