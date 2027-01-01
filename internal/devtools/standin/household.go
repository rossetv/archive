//go:build dev

package main

// The household that has attributes of its own, which the -attributes flag
// makes: accounts, amounts, teams and a letter that waits with a question.

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/rulecheck"
)

// The sets the flag takes: which attributes are on once the data is made.
const (
	settingsSet = "settings"
	librarySet  = "library"
)

const (
	welcomeFile = "welcome-to-acme-energy.pdf"
	dashFile    = "acme-electricity-2026-04-11.pdf" // prints 1234-5678 where the others print 1234 5678
	schoolSlot  = 3                                 // Sam's school, in library.cols
)

// kept is one paper of the household: what it prints and how the fake AI files it.
type kept struct {
	file   string
	col    int // in library.cols
	lines  []string
	answer map[string]any
}

type letter struct {
	file, sender, title, kind, person string
	date                              time.Time
	tags                              []string
}

func (l letter) paper(col int, body ...string) kept {
	lines := append([]string{l.sender, l.person + " Example", "1 Example Street", l.title, "Date: " + l.date.Format("2 January 2006"), ""}, body...)
	return kept{l.file, col, lines, filing(l.title, l.date.Format("2006-01-02"), l.sender, l.kind, []string{l.person}, "", l.tags...)}
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// bill is the letter of a bill or statement, one of a series.
func bill(slug, sender, what, kind, person string, date time.Time, tags ...string) letter {
	return letter{slug + "-" + date.Format("2006-01-02") + ".pdf", sender, what + " " + date.Format("Jan 2006"), kind, person, date, tags}
}

func pay(amount string, due time.Time) []string {
	return []string{"Amount due: £" + amount, "Please pay by: " + due.Format("2 January 2006")}
}

var householdPapers = makeHousehold()

func makeHousehold() (out []kept) {
	add := func(l letter, body ...string) { out = append(out, l.paper(0, body...)) }
	utilities := []string{"utilities", "home"}

	// Acme Energy, first account: thirteen bills and the welcome letter.
	amounts := []string{"132.08", "118.41", "74.90", "69.35", "88.12", "124.60", "141.22", "109.87", "81.50", "72.04", "93.18", "127.45", "136.90"}
	for i, amount := range amounts {
		date := day(2026, time.December, 11).AddDate(0, -2*i, 0)
		due := date.AddDate(0, 0, 24)
		l := bill("acme-electricity", "Acme Energy", "Electricity bill", "Bill", "Alex", date, utilities...)
		id := "1234 5678"
		if l.file == dashFile {
			id = "1234-5678"
		}
		body := append([]string{"Account number: " + id}, pay(amount, due)...)
		if i > 0 {
			body = append(body, "About: 1 Example Street")
		}
		add(l, body...)
	}
	add(letter{welcomeFile, "Acme Energy", "Welcome to Acme Energy", "Letter", "Alex", day(2024, time.October, 2), utilities},
		"Account number: 1234 5678", "Customer number: AE-20417", "Please quote either number when you call us.")

	for i, amount := range []string{"64.20", "91.75", "57.10", "48.66", "83.30", "96.40"} {
		date := day(2026, time.October, 20).AddDate(0, -4*i, 0)
		body := append([]string{"Account number: 8841 2207", "About: The flat"}, pay(amount, date.AddDate(0, 0, 21))...)
		add(bill("acme-gas", "Acme Energy", "Gas bill", "Bill", "Sam", date, utilities...), body...)
	}
	for i := range 9 {
		id := "4471 0093"
		if i >= 5 {
			id = "4471 0120"
		}
		add(bill("umbrella-statement", "Umbrella Bank", "Account statement", "Statement", "Alex", day(2026, time.November, 1).AddDate(0, -i, -i), "banking"),
			"Account number: "+id, "Your money in and out this month.")
	}
	for i, amount := range []string{"31.20", "34.80", "29.95", "36.10", "33.40", "30.75"} {
		date := day(2026, time.September, 14).AddDate(0, -3*i, 0)
		body := append([]string{"Account number: GW-20418-K", "About: 1 Example Street"}, pay(amount, date.AddDate(0, 0, 14))...)
		add(bill("globex-water", "Globex Water", "Water bill", "Bill", "Sam", date, utilities...), body...)
	}
	for i, amount := range []string{"412.00", "38.50", "398.00", "36.25", "371.50", "35.00"} {
		date := day(2026, time.August, 3).AddDate(0, -5*i, 0)
		about := []string{"The car", "1 Example Street"}[i%2]
		body := append([]string{"Account number: INS 778 201", fmt.Sprintf("Invoice number: IN-%d", 20931-i), "About: " + about}, pay(amount, date.AddDate(0, 0, 28))...)
		add(bill("initech-premium", "Initech Insurance", "Insurance premium", "Insurance", "Alex", date, "insurance", "home"), body...)
	}
	for i, amount := range []string{"23.00", "23.00", "27.45", "23.00"} {
		date := day(2026, time.November, 7).AddDate(0, -i, 0)
		body := append([]string{"Account number: HOOLIALEX", fmt.Sprintf("Invoice number: HM-%d", 1042-i)}, pay(amount, date.AddDate(0, 0, 14))...)
		add(bill("hooli-mobile", "Hooli Mobile", "Mobile invoice", "Invoice", "Alex", date, "utilities"), body...)
	}
	add(letter{"acme-holdings.pdf", "Acme Energy Holdings Ltd", "A change of our company name", "Letter", "Alex", day(2024, time.August, 5), utilities},
		"Nothing about your supply changes.")
	// Neither number is known, so filing asks which is the account.
	add(letter{"stark-service-plan.pdf", "Stark Motors", "Your service plan", "Letter", "Alex", day(2026, time.November, 18), []string{"car"}},
		"Account number: 5530 1188", "Customer number: SM-44019", "Your plan starts on 1 January.")

	return append(out, schoolPapers()...)
}

// schoolPapers are 19 letters: Team on 14 of them, Club on 9, both on 4.
func schoolPapers() (out []kept) {
	const sports, chess = "Riverside Sports Club", "Northgate Chess Society"
	of := [][2]string{{"Under-12s", sports}, {"Under-12s", sports}, {"Chess club", chess}, {"Chess club", chess}}
	for range 6 {
		of = append(of, [2]string{"Under-12s", ""})
	}
	for range 2 {
		of = append(of, [2]string{"Chess club", ""}, [2]string{"Swimming", ""})
	}
	for i := range 5 {
		of = append(of, [2]string{"", []string{sports, chess}[i%2]})
	}
	for i, o := range of {
		var body []string
		what := "School letter"
		if o[0] != "" {
			body, what = append(body, "Team: "+o[0]), o[0]+" fixtures"
		}
		if o[1] != "" {
			body = append(body, "Club: "+o[1])
		}
		if o[0] == "" {
			what = "Membership fee"
		}
		date := day(2026, time.November, 30).AddDate(0, 0, -13*i)
		l := letter{fmt.Sprintf("school-%02d.pdf", i+1), "Example School", what + " " + date.Format("2 Jan 2006"), "Letter", "Sam", date, []string{"school"}}
		out = append(out, l.paper(schoolSlot, body...))
	}
	return out
}

// household makes the household of a set, around the ordinary documents, filing
// its papers as any other so that they get their values the way real ones do.
func (l *library) household(ctx context.Context, set string, docs int, alex int64, opts []ai.Option) {
	p, err := l.a.Auth.PrincipalFor(ctx, alex)
	must(err)
	attrs := &attrchange.Service{DB: l.a.DB}
	checker := ai.New(ai.OpenAI, l.creds.AIKey, opts...)
	_, err = l.a.DB.W.ExecContext(ctx, `UPDATE collections SET name = 'Sam’s school' WHERE id = ?`, l.cols[schoolSlot])
	must(err)

	// Team and Club first: with all the ready-made ones on there is no room for them.
	own := []string{}
	for _, n := range []attrchange.New{
		{Name: "Team", Kind: attributes.One, Rule: "The team or club a document is about"},
		{Name: "Club", Kind: attributes.One, Rule: "The club a letter or a fee comes from"},
	} {
		a, err := attrs.Add(ctx, p, n)
		must(err)
		l.leaveUnsure(ctx, a.Key)
		// As the page does when it adds one, so that a verdict is held.
		_, err = rulecheck.CheckAttribute(ctx, l.a.DB, checker, "gpt-5-mini", rulecheck.Draft{Name: a.Name, Kind: a.Kind, Rule: a.Rule})
		must(err)
		everywhere, in := false, []int64{l.cols[schoolSlot]}
		_, err = attrs.Edit(ctx, p, a.Key, attrchange.Patch{Everywhere: &everywhere, Collections: &in})
		must(err)
		own = append(own, a.Key)
	}
	add := l.adder(ctx, alex)
	file := func(want func(kept) bool) {
		for _, k := range householdPapers {
			if want(k) {
				add(pagesPDF([][]string{k.lines}, nil, ""), k.file, l.cols[k.col])
			}
		}
		l.wait(ctx, 2*time.Minute)
	}
	file(func(k kept) bool { return k.col == schoolSlot })

	ready := []string{"account"}
	if set == librarySet {
		l.turn(ctx, attrs, p, false, own)
		ready = []string{"account", "amount", "due", "expires", "about", "number"}
	}
	l.turn(ctx, attrs, p, true, ready)
	l.fill(ctx, docs, alex)
	// After the other bills. The account is then a known one, so filing asks nothing
	// of the letter, and the account shows its number as the first bill filed prints it.
	late := []string{welcomeFile, dashFile}
	file(func(k kept) bool { return k.col != schoolSlot && !slices.Contains(late, k.file) })
	file(func(k kept) bool { return slices.Contains(late, k.file) })

	main := l.accountID(ctx, "1234 5678")
	must(l.a.Taxonomy.AddID(ctx, p, "account", main, "AE-20417"))
	_, _, err = l.a.Taxonomy.Rename(ctx, p, "account", l.accountID(ctx, "4471 0120"), "Joint account")
	must(err)
	sender := func(name string) (id int64) {
		must(l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM senders WHERE name = ?`, name).Scan(&id))
		return id
	}
	must(l.a.Taxonomy.Merge(ctx, p, "sender", sender("Acme Energy Holdings Ltd"), sender("Acme Energy")))
}

func (l *library) turn(ctx context.Context, attrs *attrchange.Service, p authz.Principal, on bool, keys []string) {
	for _, key := range keys {
		_, err := attrs.Edit(ctx, p, key, attrchange.Patch{On: &on})
		must(err)
	}
}

func (l *library) accountID(ctx context.Context, id string) (value int64) {
	must(l.a.DB.R.QueryRowContext(ctx, `SELECT i.value_id FROM attribute_ids i JOIN attributes a ON a.id = i.attribute_id
		WHERE a.key = 'account' AND i.norm = ?`, idmatch.Norm(id)).Scan(&value))
	return value
}
