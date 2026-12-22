package search_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestOnlySingleNumbersAndReferencesAreFoundByTheirEnd(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "Account 8501 2345 678, due 12/03/2024")
	})
	for q, want := range map[string][]int64{"345678": {1}, "032024": nil} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if got := ids(hits); !slices.Equal(got, want) {
			t.Errorf("%q finds %v, want %v", q, got, want)
		}
	}
}

// finds checks which documents each query finds, the first named first.
func finds(t *testing.T, d *db.DB, want map[string][]int64) {
	t.Helper()
	for q, w := range want {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		var got []int64
		for _, h := range hits {
			got = append(got, h.DocID)
		}
		if !slices.Equal(got, w) {
			t.Errorf("%q finds %v, want %v", q, got, w)
		}
	}
}

func TestACodeEndingInSIsNotTreatedAsAPlural(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "model MS440S manual, a 1990s report")
	})
	finds(t, d, map[string][]int64{"MS440S manual": {1}, "1990s report": {1}})
}

func TestPluralsFindSingularsAndBack(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "one company, tax, box, watch, dish, glass and policy")
		addDoc(t, tx, 2, 1, 1, false, "Letter", "many companies, taxes, boxes, watches, dishes, glasses and policies")
	})
	for _, pair := range [][2]string{{"company", "companies"}, {"tax", "taxes"}, {"box", "boxes"},
		{"watch", "watches"}, {"dish", "dishes"}, {"glass", "glasses"}, {"policy", "policies"}} {
		for _, w := range pair {
			// Followed by a word, so that it is not taken as still being typed.
			hits, err := find(ctx, d.R, alex, query.Filter{Q: w + " letter"}, 10, 0)
			if err != nil || len(hits) != 2 {
				t.Errorf("%q finds %v, %v; want both", w, ids(hits), err)
			}
		}
	}
}

func TestAnAmountIsFoundWithoutItsThousandsComma(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "total 2,314.77 due")
	})
	finds(t, d, map[string][]int64{"2314.77": {1}, "2,314.77": {1}, "2314 due": {1}})
}

func TestADateTypedInNumbersPutsTheDocumentOfThatDateFirst(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		// Printing the date over and over must not outrank being of that date.
		addDoc(t, tx, 1, 1, 1, false, "Letter", "12/03/2024 12/03/2024 12/03/24 12/03/24 12th March 2024")
		addDoc(t, tx, 2, 1, 1, false, "Boiler", "service record")
		if _, err := tx.Exec(`UPDATE documents SET doc_date = '2024-03-12' WHERE id = 2`); err != nil {
			t.Fatal(err)
		}
		if err := search.IndexDetails(ctx, tx, 2, search.Meta{Title: "Boiler", Date: "2024-03-12"}); err != nil {
			t.Fatal(err)
		}
	})
	finds(t, d, map[string][]int64{"2024-03-12": {2, 1}, "12/03/2024": {2, 1}, "12/03/24": {2, 1}, "12.3.2024": {2}})
	finds(t, d, map[string][]int64{"12th March 2024 boiler": {2}, "12 March 2024 letter": {1}})
}

func TestAMatchByAnotherSpellingShowsAndMarksWhatIsPrinted(t *testing.T) {
	d := open(t)
	long := strings.Repeat("padding before it all. ", 40)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter",
			long+"Pay to IBAN GB29 NWBK 6016 1331 9268 19 by Friday. "+long)
		addDoc(t, tx, 2, 1, 1, false, "Other", "Write to our e-mail desk about São-Paulo, total 2,314.77")
	})
	for q, want := range map[string]struct {
		doc    int64
		marked string
	}{
		"GB29NWBK60161331926819": {1, "GB29 NWBK 6016 1331 9268 19"},
		"926819":                 {1, "GB29 NWBK 6016 1331 9268 19"},
		"email":                  {2, "e-mail"},
		"saopaulo":               {2, "São-Paulo"},
		"2314":                   {2, "2,314"},
	} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil || len(hits) != 1 || hits[0].DocID != want.doc || hits[0].Page != 1 {
			t.Errorf("%q: hits=%+v err=%v", q, hits, err)
			continue
		}
		if got := marked(hits[0].Text, hits[0].Ranges); !slices.Equal(got, []string{want.marked}) || len(hits[0].Text) > 300 {
			t.Errorf("%q marks %q in %q", q, got, hits[0].Text)
		}
		text, ranges, err := search.PageRanges(ctx, d.R, want.doc, 1, q)
		if got := marked(text, ranges); err != nil || !slices.Equal(got, []string{want.marked}) {
			t.Errorf("%q: PageRanges marks %q, %v", q, got, err)
		}
	}
}

func marked(text string, ranges [][2]int) []string {
	var out []string
	for _, r := range ranges {
		out = append(out, string([]rune(text)[r[0]:r[1]]))
	}
	return out
}
