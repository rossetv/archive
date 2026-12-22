package search_test

import (
	"database/sql"
	"slices"
	"testing"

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
