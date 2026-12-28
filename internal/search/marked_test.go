package search_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestANumberTypedInFullIsMarkedWhole(t *testing.T) {
	d := open(t)
	// The last part of the amount also stands alone, far from it.
	page := "Flat 77 upstairs. " + strings.Repeat("padding before it all. ", 40) +
		"Boiler total 2,314.77 to IBAN GB29 NWBK 6016 1331 9268 19 ref AB.1234.56"
	write(t, d, func(tx *sql.Tx) { addDoc(t, tx, 1, 1, 1, false, "Letter", page) })
	for q, want := range map[string][]string{
		"2314.77":                     {"2,314.77"},
		"2,314.77":                    {"2,314.77"},
		"2314.77 boiler":              {"Boiler", "2,314.77"},
		"gb29 nwbk 6016 1331 9268 19": {"GB29 NWBK 6016 1331 9268 19"},
		"ab.1234.56":                  {"AB.1234.56"},
	} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil || len(hits) != 1 {
			t.Fatalf("%q: hits=%+v err=%v", q, hits, err)
		}
		if got := marked(hits[0].Text, hits[0].Ranges); !slices.Equal(got, want) {
			t.Errorf("%q marks %q in %q", q, got, hits[0].Text)
		}
		text, ranges, err := search.PageRanges(ctx, d.R, 1, 1, q)
		if got := marked(text, ranges); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: PageRanges marks %q, %v", q, got, err)
		}
	}
}

func TestANumberTypedJoinedBesideAWordIsShownAsPrinted(t *testing.T) {
	d := open(t)
	page := "Your policy for 2024. " + strings.Repeat("padding before it all. ", 40) + "Number 8501 2345 678 applies."
	write(t, d, func(tx *sql.Tx) { addDoc(t, tx, 1, 1, 1, false, "Letter", page) })
	for q, want := range map[string][]string{
		"policy 85012345678":      {"policy", "8501 2345 678"},
		"85012345678 policy 2024": {"policy", "2024", "8501 2345 678"},
	} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil || len(hits) != 1 {
			t.Fatalf("%q: hits=%+v err=%v", q, hits, err)
		}
		if got := marked(hits[0].Text, hits[0].Ranges); !slices.Contains(got, want[len(want)-1]) {
			t.Errorf("%q marks %q in %q", q, got, hits[0].Text)
		}
		text, ranges, err := search.PageRanges(ctx, d.R, 1, 1, q)
		if got := marked(text, ranges); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: PageRanges marks %q, %v", q, got, err)
		}
	}
}

func TestANumberPrintedPlainlyKeepsTheSnippetAtTheWords(t *testing.T) {
	d := open(t)
	far := strings.Repeat("padding before it all. ", 40)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "Ref 998877662024 at the top. "+far+"Your boiler service in 2024 is booked.")
		addDoc(t, tx, 2, 1, 1, false, "Other", "Printed 2024-01-05. "+far+"Invoice for the year 2024 attached.")
		addDoc(t, tx, 3, 1, 1, false, "Third", "Ref 998877662024 at the top. "+far+"Your meter reading.")
		if err := search.IndexDetails(ctx, tx, 3, search.Meta{Title: "Third", Date: "2024-01-05"}); err != nil {
			t.Fatal(err)
		}
	})
	for q, want := range map[string]struct {
		doc    int64
		marked []string
	}{
		"boiler 2024":  {1, []string{"boiler", "2024"}},
		"invoice 2024": {2, []string{"2024", "Invoice", "2024"}},
		"meter 2024":   {3, []string{"meter"}},
	} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil || len(hits) != 1 || hits[0].DocID != want.doc {
			t.Fatalf("%q: hits=%+v err=%v", q, hits, err)
		}
		if got := marked(hits[0].Text, hits[0].Ranges); !slices.Equal(got, want.marked) {
			t.Errorf("%q marks %q in %q", q, got, hits[0].Text)
		}
	}
}
