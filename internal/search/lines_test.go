package search_test

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/search"
)

func shown(h search.Hit) []string {
	var out []string
	if h.Text != "" {
		out = append(out, h.Text)
	}
	if h.More != nil {
		out = append(out, h.More.Text)
	}
	return out
}

func TestLinesGivesTheLinesThatHelp(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Boiler service", "Boiler service\nAcme Energy\nAccount number 12345 boiler\n"+
			"The boiler was checked.\nThe engineer was happy.\nNext boiler service due by 3 March 2027.")
		addDoc(t, tx, 2, 1, 1, false, "Letter", "The garden fence is new.\nWe like it.\nThe garden gate is old.\nThe garden is wet.")
		addDoc(t, tx, 3, 1, 1, false, "Payslip", "Gross pay 3,000.00\nNet pay 2,140.50")
		addDoc(t, tx, 4, 1, 1, false, "Payslip", "Nothing to say here.")
		addDoc(t, tx, 5, 1, 1, false, "Scan", "A first page.", "Total to pay £245.00.\nSee the payslip.")
	})
	for _, c := range []struct {
		q    string
		doc  int64
		page int
		want []string
	}{
		{"boiler", 1, 1, []string{"The boiler was checked", "Next boiler service due by 3 March 2027"}},
		{"garden", 2, 1, []string{"The garden fence is new", "The garden gate is old"}},
		{"payslip", 3, 1, []string{"Net pay 2,140.50"}},
		{"payslip", 4, 0, nil},
		{"payslip", 5, 2, []string{"Total to pay £245.00", "See the payslip"}},
	} {
		got, err := search.Lines(ctx, d.R, c.q, []int64{c.doc})
		if err != nil {
			t.Fatal(err)
		}
		h := got[c.doc]
		if !slices.Equal(shown(h), c.want) || h.Page != c.page {
			t.Errorf("%q in %d: page %d %q, want page %d %q", c.q, c.doc, h.Page, shown(h), c.page, c.want)
		}
	}
	got, err := search.Lines(ctx, d.R, "boiler", []int64{1})
	if err != nil {
		t.Fatal(err)
	}
	if h := got[1]; h.More == nil || !slices.Equal(marked(h.More.Text, h.More.Ranges), []string{"boiler"}) {
		t.Errorf("second line = %+v", h.More)
	}
	// A title's word is not marked in the line that stands in for it.
	if got, err = search.Lines(ctx, d.R, "payslip", []int64{3}); err != nil || len(got[3].Ranges) != 0 {
		t.Errorf("payslip = %+v, %v", got[3], err)
	}
}

func TestHelpfulLineIsTheAmountOrTheDay(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Policy", "Amount due", "Your cover renews on 1 May 2027.")
		addDoc(t, tx, 2, 1, 1, false, "Letter", "Dear Alex, thank you.")
	})
	h, ok, err := search.HelpfulLine(ctx, d.R, 1)
	if err != nil || !ok || h.Text != "Your cover renews on 1 May 2027" || h.Page != 2 || len(h.Ranges) != 0 {
		t.Errorf("%+v %v %v", h, ok, err)
	}
	if h, ok, err = search.HelpfulLine(ctx, d.R, 2); err != nil || ok {
		t.Errorf("%+v %v %v", h, ok, err)
	}
}

func TestLinesNeverLoseTheSearchedWordToSums(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Bill", "Total due £84.20\nAmount due £84.20 by 3 March\nThe meter reading was estimated this time")
	})
	got, err := search.Lines(ctx, d.R, "meter", []int64{1})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Total due £84.20", "The meter reading was estimated this time"}
	if h := got[1]; !slices.Equal(shown(h), want) {
		t.Errorf("got %q, want %q", shown(h), want)
	}
}

func TestHelpfulLineReadsOnlyTheFirstFivePages(t *testing.T) {
	d := open(t)
	const sum = "Amount due £84.20"
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Policy", "One.", "Two.", "Three.", "Four.", sum)
		addDoc(t, tx, 2, 1, 1, false, "Policy", "One.", "Two.", "Three.", "Four.", "Five.", sum)
	})
	if h, ok, err := search.HelpfulLine(ctx, d.R, 1); err != nil || !ok || h.Page != 5 {
		t.Errorf("page five: %+v %v %v", h, ok, err)
	}
	if h, ok, err := search.HelpfulLine(ctx, d.R, 2); err != nil || ok {
		t.Errorf("page six: %+v %v %v", h, ok, err)
	}
}
