package search_test

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestWordsInQuotesAreFoundOnlyAsAPhrase(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "Your annual leave is booked")
		addDoc(t, tx, 2, 1, 1, false, "Letter", "The annual review. You may leave early")
		addDoc(t, tx, 3, 1, 1, false, "Annual leave", "Booked days")
		addDoc(t, tx, 4, 1, 1, false, "Letter", "Leave this or that at the annual fair")
		addDoc(t, tx, 5, 1, 1, false, "Letter", "a 19 inch monitor and its stand")
	})
	finds(t, d, map[string][]int64{
		`annual leave`:           {3, 1, 2, 4},
		`"annual leave"`:         {3, 1},
		`“annual leave”`:         {3, 1},
		`"ANNUAL-LEAVE" book`:    {3, 1},
		`book "annual leave"`:    {3, 1},
		`"this OR that"`:         {4},
		`"annual leav"`:          nil,
		`"leave annual"`:         nil,
		`"annual leave" "early"`: nil,
		// A quote still open, or an inch, makes no phrase.
		`"annual early`:         {2},
		`19" monitor stand" 19`: {5},
	})
}

func TestOnlyThePhraseIsMarked(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "The annual fee. Your annual leave is booked under AB 1234 5678 in Łódź")
	})
	for q, want := range map[string][]string{
		`"annual leave"`:           {"annual leave"},
		`"annual leave" booked`:    {"annual leave", "booked"},
		`"annual leave" 12345678`:  {"annual leave", "1234 5678"},
		`"AB12345678"`:             {"AB 1234 5678"},
		`"annual leave" lodz`:      {"annual leave", "Łódź"},
		`"annual leave is" annual`: {"annual", "annual leave is"},
	} {
		text, ranges, err := search.PageRanges(ctx, d.R, 1, 1, q)
		if err != nil || !slices.Equal(marked(text, ranges), want) {
			t.Errorf("%s: PageRanges marks %q, %v, want %q", q, marked(text, ranges), err, want)
		}
	}
	hits, err := find(ctx, d.R, alex, query.Filter{Q: `"annual leave"`}, 10, 0)
	if err != nil || len(hits) != 1 || !slices.Equal(marked(hits[0].Text, hits[0].Ranges), []string{"annual leave"}) {
		t.Errorf("the line shown: %+v, %v", hits, err)
	}
}

func TestAPersonsNameInQuotesLiftsTheirPapers(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "nothing")
		addDoc(t, tx, 2, 1, 1, false, "Letter", "Robin Example, Robin Example, Robin Example")
		if _, err := tx.Exec(`INSERT INTO people (id, name) VALUES (1, 'Robin Example')`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO document_people (document_id, person_id) VALUES (1, 1)`); err != nil {
			t.Fatal(err)
		}
		if err := search.IndexDetails(ctx, tx, 1, search.Meta{Title: "Letter", People: []string{"Robin Example"}}); err != nil {
			t.Fatal(err)
		}
	})
	finds(t, d, map[string][]int64{`"robin example"`: {1, 2}})
}
