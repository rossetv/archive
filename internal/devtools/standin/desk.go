//go:build dev

package main

// The household the -desk flag makes, to look at Activity with: that of -board,
// with eight papers that wait for an answer, two of them of several pages, three
// held emails, papers over several days, and changes of the last few days.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
)

const (
	lockedFile = "Pension summary.pdf"
	outageFile = "Scan 21 Dec.pdf" // read while the AI is down
	deskScan   = "Scan 28 Dec.pdf" // in samples, to upload and watch arrive

	day24 = 24 * time.Hour
)

// deskPaper is one paper of the desk: how long before the start it came in, and
// who uploaded it.
type deskPaper struct {
	kept
	ago time.Duration
	who string
}

// deskWaiting are the papers that wait, the oldest first. The locked one and the
// one read while the AI is down are not here: the AI is asked about neither.
var deskWaiting = []deskPaper{
	{doubted("garage-receipt.pdf", 1, "Garage receipt Dec 2026", "2026-12-18", "Stark Motors", "Receipt", nil,
		"type", "It could also be an invoice", "Receipt", alternative("Invoice", "")), 28 * time.Hour, "alex"},
	{doubted("dental-treatment-plan.pdf", 2, "Dental treatment plan", "2026-12-21", "Example Dental Care", "Letter", []string{"Sam"},
		"person", "It could be about either of two people", "Sam", alternative("Alex", "Alex Example")), 20 * time.Hour, "alex"},
	{doubted("science-museum.pdf", schoolSlot, "A day at the science museum", "", "Example School", "Letter", nil,
		"date", "The date is missing: the page says only “Friday 14”", "", alternative("2026-12-14", "Friday 14")), 4*time.Hour + 44*time.Minute, "sam"},
	{doubted("acme-energy-statement.pdf", 0, "Electricity and gas statement Dec 2026", "2026-12-15", "Acme Energy", "Statement", nil,
		"sender", "Someone else may have sent it", "Acme Energy"), 2*time.Hour + 45*time.Minute, "alex"},
}

const lockedAgo, outageAgo = 4 * day24, 7 * day24

// deskLately are the papers that filed themselves.
var deskLately = []deskPaper{
	quiet("council-tax.pdf", 0, "Council tax 2026 to 2027", "2026-12-21", "Example Borough Council", "Bill", "£151.45 a month for ten months", 7*day24+time.Hour, "alex"),
	quiet("bank-statement-nov.pdf", 0, "Account statement Nov 2026", "2026-12-01", "Example Bank", "Statement", "Ends the month at £2,230.43", 7*day24, "alex"),
	quiet("insurance-renewal.pdf", 0, "Home insurance renewal 2027", "2026-12-17", "Initech Insurance", "Insurance", "£214.50, renews by itself on 1 February", 4*day24+4*time.Hour, "alex"),
	quiet("school-report.pdf", schoolSlot, "School report, autumn term", "2026-12-18", "Example School", "Certificate", "Excellent in music, evening on 21 January", 4*day24-2*time.Hour, "sam"),
	quiet("mobile-bill.pdf", 0, "Mobile bill Dec 2026", "2026-12-19", "Hooli Mobile", "Bill", "£14.00 by direct debit on 2 January", 30*time.Hour, "alex"),
	quiet("repeat-prescription.pdf", 2, "Repeat prescription Dec 2026", "2026-12-20", "Example Surgery", "Letter", "Ready at the pharmacy on Wednesday", 22*time.Hour, "alex"),
	quiet("chess-club.pdf", schoolSlot, "Chess club, spring term", "2026-12-22", "Example School", "Letter", "Tuesdays from 12 January, slip to return", 4*time.Hour+45*time.Minute, "sam"),
	quiet("service-plan.pdf", 1, "Your service plan", "2026-12-23", "Stark Motors", "Letter", "Next service in March, nothing to pay", 8*time.Minute, "sam"),
}

func deskKept(file string, col int, title, date, sender, kind string, people []string, note string) kept {
	lines := []string{sender, "1 Example Street", title}
	if date != "" {
		lines = append(lines, "Date: "+date)
	}
	return kept{file, col, append(lines, "", note), filing(title, date, sender, kind, people, note)}
}

func quiet(file string, col int, title, date, sender, kind, note string, ago time.Duration, who string) deskPaper {
	return deskPaper{deskKept(file, col, title, date, sender, kind, nil, note), ago, who}
}

func alternative(value, printed string) map[string]any {
	return map[string]any{"value": value, "printed": printed}
}

// doubtAbout is one thing the AI is unsure of; printed is what the page says for
// it, and others what else it could be.
func doubtAbout(field, why, printed string, others ...map[string]any) map[string]any {
	list := []any{}
	for _, o := range others {
		list = append(list, o)
	}
	return map[string]any{"field": field, "why": why, "printed": printed, "others": list}
}

// unsure makes an answer one that waits for a person, and returns it.
func unsure(answer map[string]any, why string, doubts ...map[string]any) map[string]any {
	list := []any{}
	for _, d := range doubts {
		list = append(list, d)
	}
	answer["confidence"], answer["reason"], answer["doubts"] = "low", why, list
	return answer
}

// doubted is a paper the AI is unsure of in one detail; printed is what the page
// says for it, and others what else it could be.
func doubted(file string, col int, title, date, sender, kind string, people []string, field, why, printed string, others ...map[string]any) kept {
	k := deskKept(file, col, title, date, sender, kind, people, "")
	for _, o := range others {
		if p := o["printed"].(string); p != "" {
			k.lines = append(k.lines, p)
		}
	}
	if printed != "" {
		k.lines = append(k.lines, printed)
	}
	unsure(k.answer, why, doubtAbout(field, why, printed, others...))
	return k
}

// renameForDesk words what the board's household has as the desk shows it.
func renameForDesk() {
	for _, k := range householdPapers {
		if k.file == motFile {
			k.answer["title"] = "MOT certificate 2026"
		}
	}
}

// addDeskPapers makes the fake AI know how to file what only the desk has. The
// board's household files every paper known by then, so it comes after that.
func addDeskPapers() {
	for _, p := range slices.Concat(deskLately, deskWaiting) {
		// Only a date that cannot be used is asked for where none is believed.
		if p.file == "science-museum.pdf" {
			p.answer["date"] = "Friday 14"
		}
		householdPapers = append(householdPapers, p.kept)
	}
	for _, p := range deskLong {
		householdPapers = append(householdPapers, p.kept)
	}
	householdPapers = append(householdPapers,
		deskKept(outageFile, 0, "Boiler service record", "2026-12-21", "Example Heating", "Certificate", nil, "Serviced, nothing to do"),
		deskKept(deskScan, 0, "Water bill Dec 2026", "2026-12-28", "Globex Water", "Bill", nil, "£48.60, to pay by 11 January"))
}

// writeDeskScan leaves the scan that is uploaded to watch a paper arrive.
func (l *library) writeDeskScan(ctx context.Context, samples string) {
	p := paper{N: 9500, Pages: [][]string{{"Globex Water", "1 Example Street", "Water bill Dec 2026", "", "£48.60, to pay by 11 January"}}}
	must(os.WriteFile(filepath.Join(samples, deskScan), l.render.scanPDF(ctx, p), 0o600))
}

// deskLife adds what the desk shows on top of the board's household, and then
// sets back when each thing happened; a.Run must be running.
func (l *library) deskLife(ctx context.Context, ms *mailServer, ctl *control, ids map[string]int64) {
	alex, now := ids["alex"], time.Now()
	stamp := func(query string, ago time.Duration, args ...any) {
		_, err := l.a.DB.W.ExecContext(ctx, query, append([]any{now.Add(-ago).Unix()}, args...)...)
		must(err)
	}
	add := func(p deskPaper) {
		l.adder(ctx, ids[p.who])(pagesPDF([][]string{p.lines}, nil, ""), p.file, l.cols[p.col])
	}

	addDeskPapers()
	l.trashWaiting(ctx, alex) // only those added below wait
	for _, p := range deskLately {
		add(p)
	}
	l.addAmerican(ctx, alex) // for the run to have something to change
	l.wait(ctx, 2*time.Minute)
	l.deskRun(ctx, alex)

	// What made the household is of weeks ago, so that the newest changes are those below.
	for _, table := range []string{"value_changes", "attribute_changes"} {
		_, err := l.a.DB.W.ExecContext(ctx, `UPDATE `+table+` SET at = at - ?`, int64(20*day24/time.Second))
		must(err)
	}
	stamp(`UPDATE reprocess_runs SET started_at = ?1, ended_at = ?1 + 60`, 3*day24)
	for field, ago := range map[string]time.Duration{"tags": 17 * time.Hour, "collection": 5 * time.Hour} {
		stamp(`UPDATE history SET at = ? WHERE via_claude = 1 AND field = ?`, ago, field)
	}

	p, err := l.a.Auth.PrincipalFor(ctx, alex)
	must(err)
	attrs := &attrchange.Service{DB: l.a.DB}
	const changed = 3 * time.Hour // the four, within ten minutes of each other
	rule := "What kind of paper it is. A receipt shows what was paid; an invoice asks to be paid."
	_, err = attrs.Edit(ctx, p, "type", attrchange.Patch{Rule: &rule})
	must(err)
	stamp(`UPDATE attribute_changes SET at = ? WHERE id = (SELECT MAX(id) FROM attribute_changes)`, changed+7*time.Minute)
	l.turn(ctx, attrs, p, true, []string{"expires"})
	stamp(`UPDATE attribute_changes SET at = ? WHERE id = (SELECT MAX(id) FROM attribute_changes)`, changed+5*time.Minute)
	var tags api.TaxonomyResponse
	l.ask(ctx, alex, "GET", "/api/taxonomy/tag", nil, &tags)
	i := slices.IndexFunc(tags.Values, func(v api.Value) bool { return v.Name == "banking" })
	_, _, err = l.a.Taxonomy.Rename(ctx, p, "tag", tags.Values[i].ID, "bank accounts")
	must(err)
	stamp(`UPDATE value_changes SET at = ? WHERE id = (SELECT MAX(id) FROM value_changes)`, changed+3*time.Minute)
	warranty, err := attrs.Add(ctx, p, attrchange.New{Name: "Warranty", Kind: attributes.Date, Rule: "When the warranty of what was bought ends"})
	must(err)
	l.leaveUnsure(ctx, warranty.Key)
	stamp(`UPDATE attribute_changes SET at = ? WHERE id = (SELECT MAX(id) FROM attribute_changes)`, changed)
	l.wait(ctx, 2*time.Minute)

	outage := l.deskOutage(ctx, alex)
	locked := l.adder(ctx, alex)(lockedPDF(paper{Pages: [][]string{{"Pension summary", "1 Example Street"}}}, heron), lockedFile, l.cols[0])
	for _, w := range deskWaiting {
		add(w)
	}
	for _, p := range deskLong {
		l.adder(ctx, alex)(sheetsPDF(p.pages()), p.file, l.cols[0])
	}
	l.wait(ctx, 2*time.Minute)

	l.deskHeld(ctx, ms, ctl, stamp)

	// Everything else is older than anything set below.
	_, err = l.a.DB.W.ExecContext(ctx, `UPDATE documents SET created_at = created_at - ?`, int64(30*day24/time.Second))
	must(err)
	came := func(ago time.Duration, file string) {
		stamp(`UPDATE documents SET created_at = ? WHERE filename = ?`, ago, file)
	}
	for _, d := range slices.Concat(deskLately, deskWaiting) {
		came(d.ago, d.file)
	}
	for _, p := range deskLong {
		came(p.ago, p.file)
	}
	came(13*time.Minute, billFile)
	came(18*time.Hour+30*time.Minute, motFile)
	stamp(`UPDATE documents SET created_at = ? WHERE id = ?`, lockedAgo, locked)
	stamp(`UPDATE documents SET created_at = ? WHERE id = ?`, outageAgo, outage)
}

// trashWaiting clears what of the household's filler waits for an answer.
func (l *library) trashWaiting(ctx context.Context, alex int64) {
	var waiting api.DocumentsResponse
	l.ask(ctx, alex, "GET", "/api/documents?status=needs&limit=200", nil, &waiting)
	if len(waiting.Documents) == 0 {
		return
	}
	ids := []int64{}
	for _, d := range waiting.Documents {
		ids = append(ids, d.ID)
	}
	var trashed map[string]any
	l.ask(ctx, alex, "POST", "/api/bulk", map[string]any{"ids": ids, "op": "trash"}, &trashed)
}

// deskRun reads the filed documents again by an instruction, as the person who
// saved it does from Settings, and waits for the end.
func (l *library) deskRun(ctx context.Context, alex int64) {
	var rules api.RulesResponse
	l.ask(ctx, alex, "GET", "/api/rules", nil, &rules)
	i := slices.IndexFunc(rules.Rules, func(r api.FilingRule) bool { return strings.HasPrefix(r.Text, "Money:") })
	subjects := []api.ReprocessSubject{{Rules: []string{rules.Rules[i].Text}}}
	var estimate api.Estimate
	l.ask(ctx, alex, "POST", "/api/reprocess/estimate", api.EstimateRequest{Subjects: subjects}, &estimate)
	var runs api.RunsResponse
	l.ask(ctx, alex, "POST", "/api/reprocess", api.ReprocessRequest{Subjects: subjects, Agreed: estimate.Agreed}, &runs)
	for deadline := time.Now().Add(3 * time.Minute); runs.Runs[0].State != "ended"; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			must(fmt.Errorf("the run never ended: %+v", runs.Runs[0]))
		}
		l.ask(ctx, alex, "GET", "/api/reprocess", nil, &runs)
	}
}

// deskOutage files one paper while the AI is down, and leaves it waiting until a
// person tries again.
func (l *library) deskOutage(ctx context.Context, alex int64) int64 {
	fake.set("error500", 0)
	id := l.adder(ctx, alex)(pagesPDF([][]string{{"Example Heating", "1 Example Street", "Boiler service record"}}, nil, ""), outageFile, l.cols[0])
	// Its job would try again within a minute: once the queue has put it back, it
	// is put off for good. It must stay, or the embedding would mark the paper done.
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		res, err := l.a.DB.W.ExecContext(ctx, `UPDATE jobs SET run_after = ?2 WHERE document_id = ?1 AND kind = 'classify' AND state = 'queued'
			AND EXISTS (SELECT 1 FROM documents WHERE id = ?1 AND status = 'needs_look')`, id, time.Now().AddDate(100, 0, 0).Unix())
		must(err)
		if n, _ := res.RowsAffected(); n > 0 {
			break
		}
		if time.Now().After(deadline) {
			must(fmt.Errorf("%s was never left waiting", outageFile))
		}
	}
	fake.set("ok", 0)
	return id
}

// deskHeld sends the three emails of strangers.
func (l *library) deskHeld(ctx context.Context, ms *mailServer, ctl *control, stamp func(string, time.Duration, ...any)) {
	picture := func(n int, name string) attachment {
		return attachment{"image/jpeg", name, toJPEG(l.render.scanImage(ctx, makePaper(n, 1), 1, true))}
	}
	forged := false
	for _, m := range []struct {
		ago   time.Duration
		words string
		mail  mailRequest
		files []attachment
	}{
		{15 * time.Hour, "Hi! Here are the pictures from the trip, finally.",
			mailRequest{From: "stranger@example.net", Subject: "Re: holiday photos"},
			[]attachment{picture(9502, "IMG_0442.jpg"), picture(9503, "IMG_0443.jpg")}},
		{7 * time.Hour, "FINAL NOTICE. Open the attached invoice at once to avoid extra charges.",
			mailRequest{From: "billing@example.net", Authenticated: &forged,
				Subject: "Your invoice is attached and overdue, please respond immediately to avoid further action"},
			[]attachment{{"application/pdf", "invoice_8841.pdf", pagesPDF([][]string{{"Invoice 8841", "Pay at once"}}, nil, "")}}},
		{85 * time.Minute, "Dear parents, the class photo is ready. The order form is attached; please return it by 15 January. With kind regards, the studio.",
			mailRequest{From: "office@example.net", Subject: "Class photos: order form"},
			[]attachment{{"application/pdf", "Order form.pdf", pagesPDF([][]string{{"Example Photo Studio", "Class photos: order form", "Please return by 15 January"}}, nil, "")}}},
	} {
		m.mail.Again, ctl.last = true, m.files
		msg, _, err := ctl.message(ctx, m.mail)
		must(err)
		// The words, as the first part.
		const head = "boundary=XX\r\n\r\n"
		msg = bytes.Replace(msg, []byte(head), []byte(head+"--XX\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n"+m.words+"\r\n"), 1)
		ms.append(inbox, msg)
		l.creds.Arrived = append(l.creds.Arrived, msg)
		must(l.a.Mail.Poll(ctx))
		stamp(`UPDATE held_mail SET received_at = ? WHERE subject = ?`, m.ago, m.mail.Subject)
	}
}
