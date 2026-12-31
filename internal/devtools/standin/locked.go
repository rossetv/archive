//go:build dev

package main

// The locked papers: the made-up passwords that open them, and those the
// -locked flag adds to the household.

import (
	"context"
	"fmt"
	"time"

	"github.com/rossetv/archive/internal/store"
)

// The only two passwords of the stand-in's locked PDFs, so that one typed
// opens several papers and leaves others.
const (
	heron = "heron"
	tide  = "tide"
)

// lockedSamples are the locked PDFs among the data folder's samples.
var lockedSamples = []struct {
	file, password string
	n              int // of makePaper
}{
	{"password-protected.pdf", heron, 9004},
	{"locked-heron-1.pdf", heron, 9041},
	{"locked-heron-2.pdf", heron, 9042},
	{"locked-heron-3.pdf", heron, 9043},
	{"locked-tide-1.pdf", tide, 9044},
	{"locked-tide-2.pdf", tide, 9045},
}

type lockedPaper struct {
	file, password, sender, colour, title, kind, tag string
	date                                             time.Time
	rows                                             [][2]string
	amount                                           string
}

// lockedPapers are the household's, the one to be in front first: 24 payslips,
// then 2 bank statements.
func lockedPapers() (out []lockedPaper) {
	for i := range 24 {
		// Day 0 is the last day of the month before.
		d := day(2027, time.January-time.Month(i), 0)
		out = append(out, lockedPaper{
			file: "Payslip " + d.Format("2006-01") + ".pdf", password: heron,
			sender: "Juniper Works", colour: "0.18 0.42 0.31", title: "Payslip, " + d.Format("January 2006"), kind: "Payslip", tag: "work", date: d,
			rows:   [][2]string{{"Pay for the month", "£2,310.00"}, {"Tax and insurance", "£402.15"}, {"Paid to your account", "£1,907.85"}},
			amount: "£1,907.85",
		})
	}
	for i := range 2 {
		d := day(2026, time.November-time.Month(i), 0)
		out = append(out, lockedPaper{
			file: "Brightwater " + d.Format("2006-01") + ".pdf", password: tide,
			sender: "Brightwater Savings", colour: "0.14 0.31 0.48", title: "Statement, " + d.Format("January 2006"), kind: "Statement", tag: "banking", date: d,
			rows: [][2]string{{"Balance", "£1,204.60"}},
		})
	}
	return out
}

func (p lockedPaper) pdf() []byte {
	s := portrait()
	s.fill(50, 46, 16, 16, p.colour)
	s.text(74, 60, 16, bold, p.colour, p.sender)
	s.line(50, 545, 80)
	s.text(50, 112, 10, sans, soft, p.date.Format("2 January 2006"))
	s.text(50, 148, 20, bold, ink, p.title)
	for i, r := range p.rows {
		s.text(50, 196+24*i, 12, sans, ink, r[0])
		s.text(460, 196+24*i, 12, sans, ink, r[1])
	}
	s.text(50, 300, 10, sans, soft, "Page 1 of 1")

	const encObj = 7
	enc, trailer, dict := lock(p.password, encObj)
	font := "<< /Type /Font /Subtype /Type1 /BaseFont /%s /Encoding /WinAnsiEncoding >>"
	return buildPDF([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [5 0 R] /Count 1 >>",
		fmt.Sprintf(font, "Helvetica"), fmt.Sprintf(font, "Helvetica-Bold"),
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 6 0 R /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> >>",
		stream("", enc(6, s.body.Bytes())), dict}, trailer)
}

// addLockedAnswers makes the fake AI know how to file the household's locked
// papers once they are opened.
func addLockedAnswers() {
	for _, p := range lockedPapers() {
		f := filing(p.title, p.date.Format(time.DateOnly), p.sender, p.kind, []string{"Alex"}, "", p.tag)
		if p.amount != "" {
			f["amount"] = map[string]string{"figure": p.amount, "currency": ""}
		}
		householdPapers = append(householdPapers, kept{file: p.file, col: home, answer: f})
	}
}

// addLocked files the locked papers in the Household folder; a.Run must be
// running, and the rest of the household filed.
func (l *library) addLocked(ctx context.Context, alex int64) {
	add := l.adder(ctx, alex)
	var ids []int64
	for _, p := range lockedPapers() {
		ids = append(ids, add(p.pdf(), p.file, l.cols[home]))
	}
	l.wait(ctx, 2*time.Minute)

	// The household's questions wait behind them.
	_, err := l.a.DB.W.ExecContext(ctx, `UPDATE documents SET created_at = created_at - 60, updated_at = updated_at - 60 WHERE status = 'needs_look' AND reason <> ?`, store.ReasonLocked)
	must(err)
	now := time.Now().Unix()
	for i, id := range ids {
		_, err := l.a.DB.W.ExecContext(ctx, `UPDATE documents SET created_at = ?1, updated_at = ?1 WHERE id = ?2`, now-int64(i), id)
		must(err)
	}
}
