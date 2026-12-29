package search_test

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

var rankAll = authz.Principal{UserID: 1, Perms: authz.View, AllCollections: true}

func TestAPaperNamedAfterTheWordStandsAboveOneThatMentionsIt(t *testing.T) {
	d := open(t)
	filler := strings.Repeat("The committee met again and noted the minutes of last time. ", 200)
	write(t, d, func(tx *sql.Tx) {
		for id := int64(1); id <= 12; id++ {
			addDoc(t, tx, id, 1, 1, false, fmt.Sprintf("Salary slip %d", id), "gross and net pay, paid on pay-day")
		}
		addDoc(t, tx, 13, 1, 1, false, "Letter from the allotment society", filler+"Ask about salary-sacrifice. "+filler)
		// Found by its sender and by a tag, not by its title.
		addDoc(t, tx, 14, 1, 1, false, "Monthly statement", "figures")
		if err := search.IndexMeta(ctx, tx, 14, "Monthly statement", "Salary Office", nil, ""); err != nil {
			t.Fatal(err)
		}
		addDoc(t, tx, 15, 1, 1, false, "Annual figures", "figures")
		if err := search.IndexMeta(ctx, tx, 15, "Annual figures", "Acme Energy", []string{"salary"}, ""); err != nil {
			t.Fatal(err)
		}
	})
	got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: "salary"})
	if err != nil || len(got) != 15 || got[14] != 13 {
		t.Errorf("ranked %v, %v; want the letter last", got, err)
	}
}

func TestAPersonNamedLiftsAPaperOnlyWhilePeopleAreOn(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "School report", "a term's marks")
		addDoc(t, tx, 2, 1, 1, false, "Parish newsletter", "Robin-Hood day is in June")
		for _, q := range []string{
			`INSERT INTO people (id, name) VALUES (7, 'Robin Quill')`,
			`INSERT INTO document_people (document_id, person_id) VALUES (1, 7)`,
		} {
			if _, err := tx.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if err := search.IndexDetails(ctx, tx, 1, search.Meta{Title: "School report", People: []string{"Robin Quill"}}); err != nil {
			t.Fatal(err)
		}
	})
	rank := func() []int64 {
		got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: "robin"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := rank(); !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("people on: ranked %v", got)
	}
	// As it was before people were turned off: the search row is not rewritten here.
	write(t, d, func(tx *sql.Tx) {
		if _, err := tx.Exec(`UPDATE attributes SET enabled = 0 WHERE key = 'person'`); err != nil {
			t.Fatal(err)
		}
	})
	if got := rank(); !slices.Equal(got, []int64{2, 1}) {
		t.Errorf("people off: ranked %v", got)
	}
}

func TestSmallWordsLiftNothing(t *testing.T) {
	d := open(t)
	about := func(text string) string {
		return strings.Repeat(text+" ", 20)
	}
	aside := func(text string) string {
		filler := strings.Repeat("Nothing else of note was said. ", 100)
		return filler + text + " " + filler
	}
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Loan agreement", about("The mortgage and the rate of the mortgage."))
		addDoc(t, tx, 2, 1, 1, false, "Minutes of the allotment society", aside("Someone asked about a mortgage."))
		addDoc(t, tx, 3, 1, 1, false, "School report", aside("A sum about a mortgage."))
		addDoc(t, tx, 4, 1, 1, false, "Darlehensvertrag", about("Die Hypothek, die Zinsen und die Hypothek."))
		addDoc(t, tx, 5, 1, 1, false, "Die Kleingarten Nachrichten", aside("Eine Frage zur Hypothek."))
		if err := search.IndexDetails(ctx, tx, 3, search.Meta{Title: "School report", People: []string{"Theodora Quill"}}); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`INSERT INTO people (id, name) VALUES (7, 'Theodora Quill')`,
			`INSERT INTO document_people (document_id, person_id) VALUES (3, 7)`,
		} {
			if _, err := tx.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	})
	for q, first := range map[string]int64{
		"the mortgage":    1,
		"The Mortgage of": 1,
		"die Hypothek":    4,
	} {
		got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: q})
		if err != nil || len(got) == 0 || got[0] != first {
			t.Errorf("%q ranked %v, %v; want %d first", q, got, err, first)
		}
	}
}

func TestEverydayWordsOfEachLanguageLiftNothing(t *testing.T) {
	d := open(t)
	filler := strings.Repeat("Nothing else was said. ", 300)
	cases := []struct{ q, title string }{
		{"about the salary", "A letter about a parking permit"},
		{"salary what", "What you need not do"},
		{"salary not", "What you need not do"},
		{"salary you need", "What you need not do"},
		{"Gehalt welches", "Welches Fahrrad passt"},
		{"salaire quand", "Quand planter les tomates"},
		{"nómina cuándo", "Cuándo plantar tomates"},
		{"stipendio quale", "Quale bicicletta scegliere"},
		{"hipoteca que", "O que se passa na horta"},
		{"loon wanneer", "Wanneer tomaten planten"},
		{"salary x", "Annex X"},
		{"зарплата я", "Огород и я"},
	}
	write(t, d, func(tx *sql.Tx) {
		for i, c := range cases {
			id := int64(i)*2 + 1
			addDoc(t, tx, id, 1, 1, false, "Statement", strings.Repeat(c.q+". ", 30))
			addDoc(t, tx, id+1, 1, 1, false, c.title, filler+c.q+". "+filler)
		}
	})
	for i, c := range cases {
		id := int64(i)*2 + 1
		got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: c.q})
		about, other := slices.Index(got, id), slices.Index(got, id+1)
		if err != nil || about < 0 || other < about {
			t.Errorf("%q ranked %v, %v; want %d above %d, %q", c.q, got, err, id, id+1, c.title)
		}
	}
}

func TestADigitOrACharacterThatIsAWordStillLifts(t *testing.T) {
	d := open(t)
	filler := strings.Repeat("Nothing else was said. ", 300)
	qs := []string{"7", "x", "report 7", "report 水", "report 집"}
	write(t, d, func(tx *sql.Tx) {
		for i, q := range qs {
			id := int64(i)*2 + 1
			// The last word alone names the paper.
			last := q[strings.LastIndex(q, " ")+1:]
			addDoc(t, tx, id, 1, 1, false, "Annex "+last, filler+"report. "+filler)
			addDoc(t, tx, id+1, 1, 1, false, "Diary", strings.Repeat(q+". ", 30))
		}
	})
	for i, q := range qs {
		id := int64(i)*2 + 1
		got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: q})
		if named, diary := slices.Index(got, id), slices.Index(got, id+1); err != nil || named < 0 || diary < named {
			t.Errorf("%q ranked %v, %v; want %d above %d", q, got, err, id, id+1)
		}
	}
}

func TestAShortWordThatMeansSomethingStillLifts(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		for i, title := range []string{"Car", "Tax", "AXA", "E.ON", "Ella"} {
			id := int64(i)*2 + 1
			addDoc(t, tx, id, 1, 1, false, title+" letter", strings.Repeat("the figures came ", 500))
			addDoc(t, tx, id+1, 1, 1, false, "Diary", strings.Repeat("the "+title+" came up. ", 30))
		}
	})
	for q, first := range map[string]int64{"the car": 1, "tax": 3, "AXA": 5, "e.on": 7, "Ella came": 9} {
		got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: q})
		if err != nil || len(got) == 0 || got[0] != first {
			t.Errorf("%q ranked %v, %v; want %d first", q, got, err, first)
		}
	}
}

func TestSmallWordsLiftWhenNothingElseIsTyped(t *testing.T) {
	d := open(t)
	filler := strings.Repeat("Nothing else was said. ", 300)
	write(t, d, func(tx *sql.Tx) {
		for i, title := range []string{"Ticket from El Al", "Note for Al", "Menu of El Greco", "School report"} {
			addDoc(t, tx, int64(i)+1, 1, 1, false, title, filler+"el, al, an, le. "+filler)
		}
		addDoc(t, tx, 5, 1, 1, false, "Diary", strings.Repeat("el al an le ", 30))
		for _, q := range []string{
			`INSERT INTO people (id, name) VALUES (7, 'An Le')`,
			`INSERT INTO document_people (document_id, person_id) VALUES (4, 7)`,
		} {
			if _, err := tx.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	})
	for q, above := range map[string][]int64{
		"al":    {1, 2},
		"El Al": {1}, // not what holds only one of the two
		"an":    {4},
		"le":    {4},
		"Le An": {4},
		"el le": {}, // no title or name holds both
	} {
		got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: q})
		if err != nil || len(got) != 5 {
			t.Errorf("%q ranked %v, %v", q, got, err)
			continue
		}
		lifted := slices.Sorted(slices.Values(got[:slices.Index(got, 5)]))
		if !slices.Equal(lifted, above) {
			t.Errorf("%q lifted %v; want %v", q, lifted, above)
		}
	}
}

func TestASmallWordBesideAnotherLeavesTheLiftingToIt(t *testing.T) {
	d := open(t)
	filler := strings.Repeat("Nothing else was said. ", 300)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter to Al Quill", filler+filler)
		addDoc(t, tx, 2, 1, 1, false, "Ricorso al comune", filler+"Quill. "+filler)
		addDoc(t, tx, 3, 1, 1, false, "Diary", strings.Repeat("Al Quill came by. ", 30))
	})
	for _, q := range []string{"Al Quill", "Quill Al"} {
		got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: q})
		if err != nil || !slices.Equal(got, []int64{1, 3, 2}) {
			t.Errorf("%q ranked %v, %v; want the letter, the diary, the appeal", q, got, err)
		}
	}
}

func TestAWordTypedAsOneLiftsATitleThatPrintsItAsTwo(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Credit card", strings.Repeat("The figures of the month. ", 300))
		addDoc(t, tx, 2, 1, 1, false, "Diary", strings.Repeat("The credit card came up. ", 30))
	})
	got, err := search.Rank(ctx, d.R, rankAll, query.Filter{Q: "creditcard"})
	if err != nil || !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("ranked %v, %v; want the paper named after it first", got, err)
	}
}
