package classify

import (
	"slices"
	"testing"
)

func TestDatesInFiguresAreToldFromOtherNumbers(t *testing.T) {
	full, short := []FigureDate{{4, 2, 2026, false}}, []FigureDate{{4, 2, 2026, true}}
	for line, want := range map[string][]FigureDate{
		"Received 04/02/2026 by post":    full,
		"Received on 4.2.26.":            short,
		"Date:4.2.26":                    short,
		"Lisbon (04-02-26), by post":     short,
		"From 4.2.26, 10:30 to 28.02.26": {{4, 2, 2026, true}, {28, 2, 2026, true}},
		"Born 4.2.69":                    {{4, 2, 1969, true}},
		"Call 10.4.2.26":                 nil,
		"Call 4.2.26.33":                 nil,
		"Call 01-04-02-26":               nil,
		"Ref AB-4.2.26":                  nil,
		"Ref 4.2.26/17":                  nil,
		"Ref 4.2.26-B":                   nil,
		"Ref 4.2.26B":                    nil,
		"Ref 4.2.265":                    nil,
		"Total 4.2.26,50":                nil,
		"Total 1,4.2.26":                 nil,
		"Version 4.2.2":                  nil,
		"Printed 2026-04-02":             nil,
		"Mixed 4.2/26":                   nil,
		"No date 45.02.26":               nil,
		"No month either way 25.13.26":   nil,
	} {
		if got := FigureDates(line, func(FigureDate) bool { return true }); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", line, got, want)
		}
	}
}
