package classify

import (
	"testing"
	"time"
)

func TestOnlyRealDatesFrom1900ToAYearAheadArePlausible(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for date, want := range map[string]bool{
		"1900-01-01": true,
		"2027-06-15": true,
		"1899-12-31": false,
		"2027-06-16": false,
		"0026-03-01": false,
		"2026-02-30": false,
		"01/03/2026": false,
		"":           false,
	} {
		if got := PlausibleDate(date, now); got != want {
			t.Errorf("PlausibleDate(%q) = %v, want %v", date, got, want)
		}
	}
}
