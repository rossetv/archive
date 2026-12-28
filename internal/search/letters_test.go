package search_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestLettersWithNoAccentToDropAreFoundTypedPlainlyOrAsWritten(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "Łódź, Søren, Straße, Đorđe, Ægir, Œuvre, Þing, Kadıköy and Ørsted-Łąka")
		addDoc(t, tx, 2, 1, 1, false, "Orzeł", "nothing else")
		addDoc(t, tx, 3, 1, 1, false, "Note", "Bjorn wrote")
	})
	want := map[string][]int64{}
	for _, q := range []string{
		"lodz", "LODZ", "Łódź", "łodz", "soren", "Søren", "strasse", "straße", "dorde", "aegir",
		"oeuvre", "thing", "kadikoy", "orstedlaka", "ørsted-łąka",
	} {
		want[q] = []int64{1}
	}
	want["orzel"], want["Orzeł"] = []int64{2}, []int64{2}
	// Typed with the letter, printed without it.
	want["Bjørn"] = []int64{3}
	finds(t, d, want)
}

func TestAWordFoundByItsPlainLettersIsMarkedAsWritten(t *testing.T) {
	d := open(t)
	page := "Your invoice. " + strings.Repeat("padding before it all. ", 40) + "Sent from Łódź today."
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", page)
		addDoc(t, tx, 2, 1, 1, false, "Orzeł invoice", "nothing else")
	})
	for q, want := range map[string]struct {
		doc          int64
		marked, page []string
	}{
		"lodz":         {1, []string{"Łódź"}, []string{"Łódź"}},
		"invoice lodz": {1, []string{"invoice", "Łódź"}, []string{"invoice", "Łódź"}},
		"orzel":        {2, nil, nil}, // a title is not quoted under itself
		"invoic orzel": {2, nil, nil},
	} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil || len(hits) != 1 || hits[0].DocID != want.doc {
			t.Fatalf("%q: hits=%+v err=%v", q, hits, err)
		}
		if got := marked(hits[0].Text, hits[0].Ranges); !slices.Equal(got, want.marked) {
			t.Errorf("%q marks %q in %q", q, got, hits[0].Text)
		}
		if want.page == nil {
			continue
		}
		text, ranges, err := search.PageRanges(ctx, d.R, want.doc, 1, q)
		if got := marked(text, ranges); err != nil || !slices.Equal(got, want.page) {
			t.Errorf("%q: PageRanges marks %q, %v", q, got, err)
		}
	}
}
