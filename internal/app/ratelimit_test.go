package app

import (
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
