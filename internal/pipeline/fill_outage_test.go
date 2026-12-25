package pipeline

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestAnOutageDropsNoDocumentOfAFillAndPausesLongerEachTime(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.file(t, "Passport of Alex")
	e.file(t, "Passport of Sam")
	e.on(t, "expires")
	e.fake.set("expires", "2031-05-05")
	e.queueFill(t, "expires")
	e.jobsIdle(t)

	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	p := New(e.p.Deps)
	p.Now = func() time.Time { return now }
	down := func(status int) {
		e.fake.mu.Lock()
		e.fake.status = status
		e.fake.mu.Unlock()
	}
	step := func() time.Duration {
		wait, _ := p.fillOne(context.Background())
		now = now.Add(wait)
		return wait
	}

	down(http.StatusServiceUnavailable)
	var waits []time.Duration
	for range 6 {
		waits = append(waits, step())
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	if !slices.Equal(waits, want) {
		t.Errorf("waited %v, want %v", waits, want)
	}
	// Both have had a turn, so one that always fails cannot hold up the rest.
	if got := e.str(t, `SELECT COUNT(*) || ' ' || SUM(tries) || ' ' || SUM(after > 0) FROM attribute_fills`); got != "2 0 2" {
		t.Fatalf("fills, tries and fills put off = %s, want 2 0 2", got)
	}

	down(0)
	for range 2 {
		step()
	}
	if got := e.str(t, `SELECT COUNT(*) || ' ' || (SELECT COUNT(*) FROM document_details) FROM attribute_fills`); got != "0 2" {
		t.Errorf("fills left and values filled = %s, want 0 2", got)
	}
	// A later outage starts from the short pause again.
	e.exec(t, `DELETE FROM document_details`)
	e.queueFill(t, "expires")
	down(http.StatusServiceUnavailable)
	if got := step(); got != time.Minute {
		t.Errorf("the next outage waits %v first", got)
	}
}
