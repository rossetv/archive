package search_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestAmongEqualMatchesTheNewestDocumentComesFirst(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		for id, date := range []string{"2025-03-01", "2021-03-01", "2023-03-01", "", ""} {
			addDoc(t, tx, int64(id+1), 1, 1, false, "Water bill")
			if date != "" {
				if _, err := tx.Exec(`UPDATE documents SET doc_date = ? WHERE id = ?`, date, id+1); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	finds(t, d, map[string][]int64{"water bill": {1, 3, 2, 5, 4}})
}

func TestATypedAmountComesAboveTheSameNumbersApart(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Receipt", "Total paid £42.50 thank you")
		addDoc(t, tx, 2, 1, 1, false, "Facture", "Total 42,50 EUR")
		addDoc(t, tx, 3, 1, 1, false, "Delivery", "Flat 42, 50 High Street. 42 boxes, 50 screws, 42 nails, 50 washers, 42 bolts, 50 nuts")
	})
	finds(t, d, map[string][]int64{"£42.50": {2, 1, 3}, "42.50": {2, 1, 3}, "42,50": {2, 1, 3}})
}

func TestAnAmountWithAnyKindOfSpaceForThousandsIsFound(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "Total 2\u00a0345,00 EUR")
		addDoc(t, tx, 2, 1, 1, false, "Letter", "Total 6\u202f789,00 EUR")
		addDoc(t, tx, 3, 1, 1, false, "Letter", "Total 3\u2009456 SEK")
	})
	finds(t, d, map[string][]int64{"2345": {1}, "2345,00": {1}, "6789.00": {2}, "3456": {3}, "3\u00a0456": {3}})
}

func TestTwoWordsAndTheOneWordTheyMakeFindEachOther(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Payslip", "Earnings March")
		addDoc(t, tx, 2, 1, 1, false, "Letter", "your time sheets are due")
	})
	finds(t, d, map[string][]int64{
		"pay slip": {1}, "march pay slips": {1}, "earnings pay slip march": {1},
		"timesheet": {2}, "timesheets": {2}, "pay sheet": nil,
		// Pasted by mistake: no query may grow with it.
		strings.Repeat("abc", 3000): nil,
	})
}

func TestAWordBrokenAtTheEndOfALineIsFoundAndMarked(t *testing.T) {
	d := open(t)
	pages := []string{"Your home insur\x02ance cover", "Your home insur-\r\nance cover", "Your home insur\u00ad\nance cover"}
	write(t, d, func(tx *sql.Tx) { addDoc(t, tx, 1, 1, 1, false, "Letter", pages...) })
	for i, p := range pages {
		for q, want := range map[string]int{"insurance": 1, "home insurance": 2} {
			text, ranges, err := search.PageRanges(ctx, d.R, 1, i+1, q)
			got := marked(text, ranges)
			if err != nil || len(got) != want || got[len(got)-1] != strings.Replace(p[10:len(p)-6], "\x02", "", 1) {
				t.Errorf("page %d, %q marks %q, %v", i+1, q, got, err)
			}
		}
	}
	finds(t, d, map[string][]int64{"insurance": {1}, "home insurance": {1}})
}

func TestTheFileNameAndTheMailSubjectStillFindAFiledDocument(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Gas service")
		addDoc(t, tx, 2, 1, 1, false, "Heating")
		for _, q := range []string{
			`UPDATE documents SET filename = 'INV-2024-0042 boiler.pdf' WHERE id = 1`,
			`UPDATE documents SET source = 'email', source_detail = 'robin@example.org' || char(10) || 'Radiator in Flat 3' WHERE id = 2`,
		} {
			if _, err := tx.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		for id, title := range []string{"Gas service", "Heating"} {
			if err := search.IndexMeta(ctx, tx, int64(id+1), title, "", nil, ""); err != nil {
				t.Fatal(err)
			}
		}
	})
	finds(t, d, map[string][]int64{"boiler": {1}, "INV-2024-0042": {1}, "radiator flat 3": {2}, "pdf": nil, "robin": nil})
	hits, err := find(ctx, d.R, alex, query.Filter{Q: "boiler"}, 10, 0)
	if err != nil || len(hits) != 1 || !slices.Equal(marked(hits[0].Text, hits[0].Ranges), nil) {
		t.Fatalf("an unseen field is shown: %+v %v", hits, err)
	}
}

func TestAWordIsSplitOnlyWhereItCannotPassForOthersAndRanksBelowItself(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Note", "car petrol, for estimated work, not ice")
		addDoc(t, tx, 2, 1, 1, false, "Note", "car pet, for est, not ices")
		addDoc(t, tx, 3, 1, 1, false, "Note", "carpet in the forest, notice the carpets")
		addDoc(t, tx, 4, 1, 1, false, "Note", "pay slips pay slip pay slip")
		addDoc(t, tx, 5, 1, 1, false, "Note", "a payslip, with a great many other words said around it to weigh it down")
		addDoc(t, tx, 6, 1, 1, false, "Note", "pay slipway")
	})
	finds(t, d, map[string][]int64{
		"carpet": {3}, "carpets": {3}, "forest": {3}, "notice": {3},
		"payslip": {5, 4}, "payslips": {5, 4},
	})
}

func TestAnAmountIsFoundWithoutItsPence(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "Miete 1.234,00 EUR")
		addDoc(t, tx, 2, 1, 1, false, "Letter", "rent 5 678,56 EUR")
	})
	finds(t, d, map[string][]int64{"1234 miete": {1}, "1234 eur": {1}, "5678 rent": {2}, "5678,56": {2}})
}

func TestASnippetOfAWordBrokenOverTwoLinesShowsItWhole(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) { addDoc(t, tx, 1, 1, 1, false, "Letter", "Your home insur\x02\r\nance cover") })
	for q, want := range map[string][]string{"insurance": {"insurance"}, "home cover": {"home", "cover"}} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil || len(hits) != 1 || hits[0].Text != "Your home insurance cover" || !slices.Equal(marked(hits[0].Text, hits[0].Ranges), want) {
			t.Errorf("%q: %+v %v", q, hits, err)
		}
		text, ranges, err := search.PageRanges(ctx, d.R, 1, 1, q)
		if err != nil || text != "Your home insurance cover" || !slices.Equal(marked(text, ranges), want) {
			t.Errorf("%q: PageRanges %q %v, %v", q, text, ranges, err)
		}
	}
}
