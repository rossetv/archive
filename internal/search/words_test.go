package search_test

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestWordsMayBeSpreadOverTheDocument(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 2, false, "Letter", "your account", "the meter reading")
		addDoc(t, tx, 2, 1, 2, false, "Letter", "your account only")
		addDoc(t, tx, 3, 2, 2, false, "Letter", "your account", "the meter reading")
		addDoc(t, tx, 4, 1, 2, true, "Letter", "your account", "the meter reading")
	})
	// "acme" is the sender, the other words sit on different pages.
	f := query.Filter{Q: "acme account meter"}
	hits, err := search.Search(ctx, d.R, alex, f, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(hits); !slices.Equal(got, []int64{1}) {
		t.Fatalf("hits = %v, want [1]", got)
	}
	if n, err := search.Count(ctx, d.R, alex, f); err != nil || n != 1 {
		t.Fatalf("count = %d, %v; want 1", n, err)
	}
	text, ranges, err := search.PageRanges(ctx, d.R, 1, 2, f.Q)
	if err != nil || len(ranges) != 1 || string([]rune(text)[ranges[0][0]:ranges[0][1]]) != "meter" {
		t.Fatalf("PageRanges = %q %v %v", text, ranges, err)
	}
}

func TestPageMatchWinsOverTitleMatch(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Tax notice", "cover sheet", "this tax notice covers the year and much more besides")
		addDoc(t, tx, 2, 1, 1, false, "Tax notice", "unrelated")
	})
	hits, err := search.Search(ctx, d.R, alex, query.Filter{Q: "tax notice"}, 10, 0)
	if err != nil || len(hits) != 2 {
		t.Fatalf("hits=%+v err=%v", hits, err)
	}
	page := map[int64]int{}
	for _, h := range hits {
		page[h.DocID] = h.Page
		if len(h.Ranges) == 0 {
			t.Errorf("document %d has no highlight in %q", h.DocID, h.Text)
		}
	}
	if page[1] != 2 || page[2] != 0 {
		t.Fatalf("pages = %v, want document 1 on page 2 and document 2 on its details", page)
	}
}
