//go:build dev

package main

// The household the -household, -few and -many flags make, to look at the Library
// with. -household and -few file their papers as any other; -many writes them into
// the database, as filing ten thousand would take hours.

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/pquerna/otp/totp"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/store"
)

// madeUpToday is the day the paper dates are written for. What counts from
// today is set from the day the household is made.
var madeUpToday = time.Date(2026, time.December, 28, 0, 0, 0, 0, time.UTC)

// The folders of -household, in the order their colours go by; -few has the first two.
var homeFolders = []string{"Household", "Car", "Medical", "Sam’s school", "Allotment"}

const (
	home = iota
	car
	medical
	school
	allotment
)

var homePeopleNames = []string{"Alex", "Sam", "Robin"}

type homePaper struct {
	title, date, sender, kind string
	people                    []string
	col                       int
	tags                      []string
	pages                     int
	text, amount, due         string
	appointment               time.Time
	needs                     string // the question it waits with, if any
}

func (d homePaper) file() string {
	slug := strings.FieldsFunc(strings.ToLower(d.title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return strings.Join(slug, "-") + ".pdf"
}

func (o options) madeHome() bool { return o.household || o.few || o.many > 0 }

// homeFlags refuses flags that do not go together.
func (o options) homeFlags() error {
	n := 0
	for _, on := range []bool{o.household, o.few, o.many > 0} {
		if on {
			n++
		}
	}
	switch {
	case n > 1:
		return fmt.Errorf("-household, -few and -many do not go together")
	case o.noPiles && !o.few:
		return fmt.Errorf("-no-piles goes with -few")
	case o.locked && !o.household:
		return fmt.Errorf("-locked goes with -household")
	case n == 1 && (o.empty || o.attributes != "" || o.rules != ""):
		return fmt.Errorf("-household, -few and -many do not go with -empty, -attributes or -rules")
	}
	return nil
}

func pounds(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	whole, cents, _ := strings.Cut(s, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return "£" + whole + "." + cents
}

// homePapers are the 148 papers of -household, or the twenty of -few, newest first.
func homePapers(o options, today time.Time) []homePaper {
	var out []homePaper
	add := func(title, date, sender, kind string, col int, who []string, p homePaper) {
		p.title, p.date, p.sender, p.kind, p.col, p.people = title, date, sender, kind, col, who
		p.pages = max(p.pages, 1)
		out = append(out, p)
	}
	iso := func(y, m, d int) string { return fmt.Sprintf("%d-%02d-%02d", y, m, d) }
	alex, sam, robin := []string{"Alex"}, []string{"Sam"}, []string{"Robin"}
	both := []string{"Alex", "Sam"}
	utilities := []string{"home", "utilities"}

	n := 0
	for y := 2026; y >= 2021; y-- {
		for m := 12; m >= 1; m-- {
			n++
			wobble := func(by float64) float64 { return float64(n*7919%97) / 97 * by }
			month := time.Month(m).String()[:3] + " " + strconv.Itoa(y)
			if m%3 == 0 {
				due := time.Date(y, time.Month(m)+1, 4, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
				amount := pounds(96 + wobble(80))
				if y == 2026 && m == 12 {
					amount, due = "£132.08", today.AddDate(0, 0, 7).Format(time.DateOnly)
				}
				add("Electricity bill "+month, iso(y, m, 11), "Acme Energy", "Bill", home, alex, homePaper{tags: utilities, pages: 2, amount: amount, due: due,
					text: "electricity used kWh standing charge meter reading direct debit account number 1234 5678"})
			}
			if m == 4 || m == 10 {
				add("Water bill "+month, iso(y, m, 2), "Globex Water", "Bill", home, sam, homePaper{tags: utilities, amount: pounds(188 + wobble(40)), due: iso(y, m, 26),
					text: "water and wastewater meter reading leak"})
			}
			if y == 2026 {
				who := sam
				if m%2 == 1 {
					who = alex
				}
				add("Mobile bill "+month, iso(y, m, 7), "Hooli Mobile", "Bill", home, who, homePaper{tags: []string{"phone"}, amount: pounds(19 + wobble(6)),
					text: "data calls texts allowance monthly plan"})
			}
			if y >= 2025 && !(y == 2026 && m == 12) {
				add("Payslip "+month, iso(y, m, 25), "Soylent Foods Ltd", "Payslip", home, alex, homePaper{tags: []string{"work"}, amount: pounds(2410 + wobble(60)),
					text: "gross pay net pay income tax national insurance pension salary"})
			}
			if (y >= 2025 || m == 12) && m%3 == 0 {
				add("Bank statement "+month, iso(y, m, 27), "Umbrella Bank", "Statement", home, both, homePaper{tags: []string{"banking"}, pages: 4,
					text: "current account paid in paid out balance interest"})
			}
		}
		year, since := strconv.Itoa(y), float64(y-2021)
		add("Home insurance "+year, iso(y, 3, 3), "Initech Insurance", "Insurance", home, both, homePaper{tags: []string{"home", "renewal"}, pages: 12, amount: pounds(214 + since*11.4),
			text: "buildings and contents policy schedule boiler and heating cover excess renewal"})
		add("Car insurance "+year, iso(y, 6, 14), "Initech Insurance", "Insurance", car, alex, homePaper{tags: []string{"car", "renewal"}, pages: 8, amount: pounds(388 - since*9.2),
			text: "certificate of motor insurance named driver excess no claims"})
		add("MOT certificate "+year, iso(y, 9, 18), "Stark Motors", "Certificate", car, alex, homePaper{tags: []string{"car"},
			text: "MOT test pass mileage advisory tyres brakes expiry"})
		add("Council tax "+year, iso(y, 3, 12), "Example Council", "Bill", home, both, homePaper{tags: []string{"home", "tax"}, pages: 2, amount: pounds(1688 + since*71),
			text: "council tax band C instalments"})
		add("Boiler service "+year, iso(y, 10, 21), "O’Example Plumbing", "Certificate", home, sam, homePaper{tags: []string{"home"}, amount: pounds(85 + since*4),
			text: "boiler serviced gas safety flue pressure next service heating"})
		add("Tax code "+year, iso(y, 2, 20), "Wayne Tax Office", "Notice", home, alex, homePaper{tags: []string{"tax"}, pages: 2,
			text: "your tax code 1257L for the tax year employer"})
	}

	letter := func(title, date, sender, kind string, col int, who []string, tags string, pages int, amount, text string) {
		add(title, date, sender, kind, col, who, homePaper{tags: strings.Fields(tags), pages: pages, amount: amount, text: text})
	}
	letter("Museum trip, 21 January", "2026-12-18", "Example School", "Letter", school, sam, "school", 1, "", "trip coach packed lunch consent slip return by 12 January")
	out[len(out)-1].due = today.AddDate(0, 0, 15).Format(time.DateOnly)
	letter("School report, autumn 2026", "2026-12-16", "Example School", "Letter", school, sam, "school", 3, "", "progress effort reading maths science teacher comment")
	letter("Parents’ evening", "2026-11-19", "Example School", "Letter", school, sam, "school", 1, "", "appointment five minutes hall")
	letter("Under-12s fixtures, spring", "2026-11-05", "Example School", "Letter", school, sam, "school sport", 1, "", "fixtures home away kick off")
	letter("School report, summer 2026", "2026-07-10", "Example School", "Letter", school, sam, "school", 3, "", "progress effort")
	letter("Swimming badge, 50 metres", "2026-05-22", "Example School", "Certificate", school, sam, "school sport", 1, "", "awarded for swimming 50 metres")
	letter("School place offer", "2025-03-03", "Example School", "Letter", school, sam, "school keep-forever", 1, "", "pleased to offer a place september")
	letter("Eye test, 14 January", "2026-12-21", "Example Clinic", "Letter", medical, robin, "health", 1, "", "appointment eye test bring your glasses ten minutes early")
	out[len(out)-1].appointment = today.AddDate(0, 0, 17)
	letter("Blood test results", "2026-11-13", "Example Clinic", "Letter", medical, robin, "health", 2, "", "results normal range no action needed")
	letter("Vaccination record", "2026-09-30", "Example Clinic", "Certificate", medical, sam, "health keep-forever", 1, "", "flu vaccine batch next due")
	letter("Physiotherapy plan", "2026-04-15", "Example Clinic", "Letter", medical, robin, "health", 2, "", "exercises knee twice a day")
	letter("Dentist receipt", "2026-02-06", "Example Clinic", "Receipt", medical, alex, "health", 1, "£26.80", "check-up")
	letter("Winter tyres", "2026-11-24", "Stark Motors", "Receipt", car, alex, "car", 1, "£348.00", "four winter tyres fitting balancing")
	letter("Car service", "2026-04-28", "Stark Motors", "Bill", car, alex, "car", 1, "£214.50", "oil filter brakes checked service")
	letter("Car purchase agreement", "2023-08-02", "Stark Motors", "Contract", car, both, "car keep-forever", 6, "£9,450.00", "agreement vehicle warranty deposit")
	letter("Parking permit", "2026-01-30", "Example Council", "Notice", car, alex, "car", 1, "", "resident permit zone valid until")
	letter("Garantie Spülmaschine", "2026-11-13", "Beispiel & Söhne", "Contract", home, alex, "kitchen warranty", 4, "£830.08", "Garantie Spülmaschine fünf Jahre Kaufdatum dishwasher warranty")
	letter("Kettle", "2026-12-19", "Corner Hardware", "Receipt", home, sam, "kitchen warranty", 1, "£34.99", "kettle two year guarantee")
	letter("Paint and brushes", "2026-08-08", "Corner Hardware", "Receipt", home, sam, "home", 1, "£61.45", "paint brushes masking tape")
	letter("Tenancy agreement", "2021-04-01", "Example Council", "Contract", home, both, "home keep-forever", 18, "", "tenancy rent deposit landlord")
	letter("Letter from Grandma June", "2026-12-14", "Grandma June", "Letter", home, []string{"Alex", "Sam", "Robin"}, "family keep-forever", 1, "", "dear all looking forward to seeing you at new year")
	letter("Birthday card", "2026-06-03", "Grandma June", "Letter", home, robin, "family", 1, "", "happy birthday robin")
	letter("Plot agreement 2026", "2026-01-12", "Northgate Allotments", "Contract", allotment, robin, "garden", 3, "£48.00", "plot 14 yearly rent water rules shed")
	letter("Seed order", "2026-02-18", "Example Garden Centre", "Receipt", allotment, robin, "garden", 1, "£22.35", "beans courgette tomato seeds")
	letter("Greenhouse panes", "2026-05-02", "Example Garden Centre", "Receipt", allotment, robin, "garden", 1, "£74.00", "six panes clips")
	letter("Water butt rules", "2026-07-29", "Northgate Allotments", "Letter", allotment, robin, "garden", 1, "", "water butt hosepipe committee")

	// The three the AI was not sure about, one of them without a date.
	letter("Service plan", "2026-12-22", "Stark Motors", "Letter", car, alex, "car", 1, "", "service plan monthly payment")
	out[len(out)-1].needs = "Is this for Alex or Sam?"
	letter("Scan 27 December", "", "", "Receipt", home, nil, "", 1, "£12.40", "thank you")
	out[len(out)-1].needs = "No date or sender could be read"
	letter("Refund letter", "2026-12-17", "Globex Water", "Letter", home, sam, "utilities", 1, "£18.20", "refund overpaid")
	out[len(out)-1].needs = "Is the amount £18.20 or £182.00?"

	// One without a date stands as the day before today.
	at := func(d homePaper) string { return cmp.Or(d.date, "2026-12-27") }
	slices.SortStableFunc(out, func(a, b homePaper) int { return strings.Compare(at(b), at(a)) })

	if o.few {
		out = fewPapers(out, o.noPiles)
	}
	return out
}

var fewTitles = regexp.MustCompile(`^(Electricity bill (Dec|Sep|Jun) 2026|Mobile bill (Dec|Nov|Oct) 2026|Bank statement Dec 2026|Payslip Nov 2026|Home insurance 2026|Council tax 2026|Boiler service 2026|Water bill Oct 2026|Kettle|Letter from Grandma June|Car insurance 2026|MOT certificate 2026|Winter tyres|Car service|Service plan|Tenancy agreement)$`)

// fewPapers are twenty, in two folders, of Alex and Sam, with two piles of
// three; noPiles swaps one of each for another paper, so that no three are alike.
func fewPapers(all []homePaper, noPiles bool) []homePaper {
	swap := map[string]string{"Electricity bill Jun 2026": "Tax code 2026", "Mobile bill Oct 2026": "Paint and brushes"}
	var out []homePaper
	for _, d := range all {
		if !fewTitles.MatchString(d.title) {
			continue
		}
		if other, ok := swap[d.title]; ok && noPiles {
			d = all[slices.IndexFunc(all, func(p homePaper) bool { return p.title == other })]
		}
		d.people = slices.DeleteFunc(slices.Clone(d.people), func(p string) bool { return p == "Robin" })
		out = append(out, d)
	}
	return out
}

// addHomePapers makes the fake AI know how to file the papers.
func addHomePapers(papers []homePaper) {
	for _, d := range papers {
		f := filing(d.title, d.date, d.sender, d.kind, d.people, "", d.tags...)
		if d.amount != "" {
			f["amount"] = map[string]string{"figure": d.amount, "currency": ""}
		}
		if d.due != "" {
			f["due"] = d.due
		}
		doubt := func(field, printed string, others ...map[string]any) {
			f["doubts"] = []any{map[string]any{"field": field, "why": d.needs, "printed": printed, "others": append([]map[string]any{}, others...)}}
		}
		if d.needs != "" {
			f["confidence"], f["reason"] = "low", d.needs
			switch d.title {
			case "Scan 27 December":
				// Only a date that cannot be used is asked for where none is believed.
				f["date"] = "27/12"
			case "Service plan":
				doubt("person", "", map[string]any{"value": "Sam", "printed": ""})
			case "Refund letter":
				doubt("amount", "£18.20", map[string]any{"value": "£182.00", "printed": "£182.00"})
			}
		}
		householdPapers = append(householdPapers, kept{file: d.file(), col: d.col, answer: f})
	}
}

// Each sender's letterhead, as the colour of a PDF.
var brands = map[string]string{
	"Acme Energy": "0.12 0.31 0.37", "Globex Water": "0.17 0.42 0.69", "Hooli Mobile": "0.48 0.24 0.62", "Umbrella Bank": "0.61 0.14 0.21",
	"Soylent Foods Ltd": "0.24 0.43 0.28", "Example School": "0.14 0.25 0.43", "Initech Insurance": "0.06 0.42 0.39", "Stark Motors": "0.70 0.25 0.16",
	"Wayne Tax Office": "0.12 0.11 0.09", "Example Clinic": "0.09 0.44 0.54", "Beispiel & Söhne": "0.27 0.29 0.35", "O’Example Plumbing": "0.66 0.32 0.11",
	"Example Council": "0.27 0.40 0.17", "Northgate Allotments": "0.35 0.48 0.23", "Example Garden Centre": "0.25 0.49 0.31",
	"Corner Hardware": "0.35 0.27 0.20", "Grandma June": "0.23 0.29 0.42",
}

// drawn prints a paper's sender, title, date and amount, and the words a search
// is to find it by.
func (d homePaper) drawn() []byte {
	plain := func(s string) string { return strings.ReplaceAll(s, "’", "'") }
	printed := "No date"
	if t, err := time.Parse(time.DateOnly, d.date); err == nil {
		printed = t.Format("2 January 2006")
	}
	var sheets []*sheet
	for page := 1; page <= d.pages; page++ {
		s := portrait()
		colour := cmp.Or(brands[d.sender], ink)
		s.fill(50, 46, 16, 16, colour)
		s.text(74, 60, 16, bold, colour, plain(d.sender))
		s.line(50, 545, 80)
		s.text(50, 112, 10, sans, soft, printed)
		s.text(50, 148, 20, bold, ink, plain(d.title))
		y := 190
		if page == 1 && d.amount != "" {
			s.fill(50, y-22, 495, 54, sand)
			s.text(64, y+12, 24, bold, colour, d.amount)
			y += 70
		}
		// The other amount the question is about.
		if page == 1 && d.title == "Refund letter" {
			y = s.para(50, y, 12, serif, "We first wrote £182.00 in error.")
		}
		y = s.para(50, y, 12, serif, plain(d.text))
		if due, err := time.Parse(time.DateOnly, d.due); err == nil && page == 1 {
			y = s.para(50, y+10, 12, sans, "Please pay by: "+due.Format("2 January 2006"))
		}
		if !d.appointment.IsZero() && page == 1 {
			y = s.para(50, y+10, 12, sans, "Appointment: "+d.appointment.Format("2 January 2006"))
		}
		s.text(50, y+40, 10, sans, soft, fmt.Sprintf("Page %d of %d", page, d.pages))
		sheets = append(sheets, s)
	}
	return sheetsPDF(sheets)
}

// homeUsers makes Alex, who owns everything, Sam, who may change the papers, and
// Robin, who may only view the Household folder.
func (l *library) homeUsers(ctx context.Context, few bool) {
	tok, _, err := l.a.Auth.EnsureSetupLink(ctx)
	must(err)
	alex, err := l.a.Auth.CompleteSetup(ctx, tok, "alex@example.com", "Alex")
	must(err)
	for _, who := range []string{"sam", "robin"} {
		_, err = l.a.Auth.CreateUser(ctx, who+"@example.com", strings.ToUpper(who[:1])+who[1:])
		must(err)
	}
	for who, id := range l.userIDs(ctx) {
		must(l.a.Auth.SetPassword(ctx, id, l.creds.Password))
		code, err := totp.GenerateCode(l.creds.TOTP[who], time.Now())
		must(err)
		must(l.a.Auth.ConfirmTOTP(ctx, id, l.creds.TOTP[who], code, 0, ""))
		// Otherwise the first sign-in within 30 seconds is refused as a replay.
		_, err = l.a.DB.W.ExecContext(ctx, `UPDATE users SET totp_last_step = 0 WHERE id = ?`, id)
		must(err)
	}

	var first int64 // the folder a new install has
	must(l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM collections WHERE is_default`).Scan(&first))
	names := homeFolders
	if few {
		names = names[:2]
	}
	req := api.CollectionsRequest{DefaultID: first, Collections: []api.CollectionInput{{ID: first, Name: names[0]}}}
	for _, name := range names[1:] {
		req.Collections = append(req.Collections, api.CollectionInput{Name: name})
	}
	var held api.CollectionsResponse
	l.ask(ctx, alex, "PUT", "/api/collections", req, &held)
	for _, name := range names {
		var id int64
		must(l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM collections WHERE name = ?`, name).Scan(&id))
		l.cols = append(l.cols, id)
	}

	ids := l.userIDs(ctx)
	join := func(who string, g auth.Group) {
		group, err := l.a.Auth.CreateGroup(ctx, g)
		must(err)
		must(l.a.Auth.SetUserGroups(ctx, ids[who], []int64{group}))
	}
	join("sam", auth.Group{Name: "Adults", Perms: authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash, AllCollections: true})
	join("robin", auth.Group{Name: "Viewers", Perms: authz.View, Collections: l.cols[:1]})
}

// homeFiles makes the details and files the papers, or writes many of them;
// a.Run must be running.
func (l *library) homeFiles(ctx context.Context, o options, papers []homePaper, alex int64, opts []ai.Option) {
	p, err := l.a.Auth.PrincipalFor(ctx, alex)
	must(err)
	attrs := &attrchange.Service{DB: l.a.DB}
	l.turn(ctx, attrs, p, true, []string{"amount", "due"})
	ask := attributes.AskMe
	_, err = attrs.Edit(ctx, p, "amount", attrchange.Patch{Unsure: &ask})
	must(err)
	when, err := attrs.Add(ctx, p, attrchange.New{Name: "Appointment", Kind: attributes.Date, Rule: "The day of an appointment the document makes"})
	must(err)
	l.leaveUnsure(ctx, when.Key)
	_, err = rulecheck.CheckAttribute(ctx, l.a.DB, ai.New(ai.OpenAI, l.creds.AIKey, opts...), "gpt-5-mini",
		rulecheck.Draft{Name: when.Name, Kind: when.Kind, Rule: when.Rule})
	must(err)

	// Made first, so that the faces have their colours in the order drawn.
	who := homePeopleNames
	if o.few {
		who = who[:2]
	}
	for _, name := range who {
		_, err := l.a.DB.W.ExecContext(ctx, `INSERT OR IGNORE INTO people (name) VALUES (?)`, name)
		must(err)
	}
	if o.many > 0 {
		l.manyPapers(ctx, o.many, alex)
		return
	}

	add := l.adder(ctx, alex)
	for _, d := range papers {
		add(d.drawn(), d.file(), l.cols[d.col])
	}
	l.wait(ctx, 10*time.Minute)

	// When each came into Archive, and by which way.
	how := []string{"email", "upload", "email", "claude", "email"}
	now := time.Now()
	must(l.a.DB.Write(ctx, func(tx *sql.Tx) error {
		for i, d := range papers {
			date, err := time.Parse(time.DateOnly, cmp.Or(d.date, "2026-12-27"))
			if err != nil {
				return err
			}
			days := max(0, int(madeUpToday.Sub(date).Hours()/24)-2)
			at := now.Add(-time.Duration(i) * time.Second)
			if days > 0 {
				// A few hours short of whole days, so that a week-old one still counts as this week's.
				at = at.AddDate(0, 0, -days).Add(6 * time.Hour)
			}
			via, detail := how[i%len(how)], ""
			if via == "email" {
				// The sender's address, then the subject, as the mail path stores them.
				detail = "alex@example.com\n" + d.title
			}
			if _, err := tx.ExecContext(ctx, `UPDATE documents SET created_at = ?1, updated_at = ?1, source = ?2, source_detail = ?4 WHERE filename = ?3`,
				at.Unix(), via, d.file(), detail); err != nil {
				return err
			}
		}
		return nil
	}))
	if o.locked {
		l.addLocked(ctx, alex)
	}
}

// manyPapers writes n papers into the database, on a few stored files: forty
// senders with a paper each month for fifteen years, then one-offs.
func (l *library) manyPapers(ctx context.Context, n int, alex int64) {
	const senders, months = 40, 180
	type blob struct {
		sha  string
		size int64
	}
	var blobs []blob
	for i := range 6 {
		sha, size, err := l.a.Files.Put(ctx, bytes.NewReader(pagesPDF(makePaper(9100+i, 1).Pages, nil, "")), 1<<20)
		must(err)
		blobs = append(blobs, blob{sha, size})
	}
	kinds := []string{"Bill", "Letter", "Statement", "Payslip", "Insurance", "Receipt", "Certificate", "Contract", "Notice", "Invoice", "Quote", "Report", "Form", "Policy", "Ticket"}
	firms := []string{"Acme", "Globex", "Hooli", "Umbrella", "Soylent", "Initech", "Stark", "Wayne", "Vandelay", "Wonka"}
	trades := []string{"Energy", "Water", "Mobile", "Bank"}
	now := time.Now()

	must(l.a.DB.Write(ctx, func(tx *sql.Tx) error {
		ref := func(table, name string) (id int64, err error) {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO "+table+" (name) VALUES (?)", name); err != nil { //nolint:gosec // table names are literals below
				return 0, err
			}
			err = tx.QueryRowContext(ctx, "SELECT id FROM "+table+" WHERE name = ?", name).Scan(&id) //nolint:gosec // as above
			return id, err
		}
		var senderIDs, typeIDs, tagIDs, peopleIDs []int64
		for _, r := range []struct {
			table string
			names []string
			ids   *[]int64
		}{
			{"types", kinds, &typeIDs},
			{"tags", []string{"home", "utilities", "banking", "car", "health", "school", "tax", "work"}, &tagIDs},
			{"people", homePeopleNames, &peopleIDs},
		} {
			for _, name := range r.names {
				id, err := ref(r.table, name)
				if err != nil {
					return err
				}
				*r.ids = append(*r.ids, id)
			}
		}
		for i := range senders {
			id, err := ref("senders", firms[i%len(firms)]+" "+trades[i/len(firms)])
			if err != nil {
				return err
			}
			senderIDs = append(senderIDs, id)
		}
		var amount, due int64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(id) FILTER (WHERE key = 'amount'), MAX(id) FILTER (WHERE key = 'due') FROM attributes`).Scan(&amount, &due); err != nil {
			return err
		}

		ids := make([]int64, 0, n)
		for i := range n {
			from := i % senders
			title, date := fmt.Sprintf("Note %d", i), now.AddDate(0, 0, -(i*7)%(months*30))
			kind := (i / senders) % len(kinds)
			if i < senders*months {
				kind = from % len(kinds)
				date = time.Date(now.Year(), now.Month()-time.Month(1+i/senders), 1+from%28, 0, 0, 0, 0, time.UTC)
				title = fmt.Sprintf("%s %s %s %s", firms[from%len(firms)], trades[from/len(firms)], strings.ToLower(kinds[kind]), date.Format("Jan 2006"))
			}
			// Household holds most, then one in eight each.
			col := max(0, from%8-3)
			b := blobs[i%len(blobs)]
			// Spread over the fifteen years, the first of them in this week.
			added := now.Add(-time.Duration(i) * (months * 30 * 24 * time.Hour / time.Duration(n))).Unix()
			var id int64
			if err := tx.QueryRowContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, doc_date, sender_id, type_id, status, filename, mime, sha256, size, pages, source, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, 'ready', ?, 'application/pdf', ?, ?, 1, 'upload', ?, ?) RETURNING id`,
				l.cols[col], alex, title, date.Format(time.DateOnly), senderIDs[from], typeIDs[kind], fmt.Sprintf("many-%d.pdf", i), b.sha, b.size, added, added).Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
			if _, err := tx.ExecContext(ctx, `INSERT INTO document_people (document_id, person_id) VALUES (?, ?)`, id, peopleIDs[from%len(peopleIDs)]); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, id, tagIDs[from%len(tagIDs)]); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO document_details (document_id, attribute_id, amount, currency) VALUES (?, ?, ?, 'GBP')`,
				id, amount, 1000*(10+i%900)); err != nil {
				return err
			}
			// The newest month's are still to be paid.
			if i < senders {
				if _, err := tx.ExecContext(ctx, `INSERT INTO document_details (document_id, attribute_id, text) VALUES (?, ?, ?)`,
					id, due, now.AddDate(0, 0, 1+i).Format(time.DateOnly)); err != nil {
					return err
				}
			}
		}
		return store.Reindex(ctx, tx, ids)
	}))
}
