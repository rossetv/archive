package search_test

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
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
		if got := ids(hits); !slices.Equal(got, w) {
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
