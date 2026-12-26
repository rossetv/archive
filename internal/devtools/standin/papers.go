//go:build dev

package main

// Made-up household papers. Every name, number and address is invented.

import (
	"fmt"
	"strings"
	"time"
)

type paper struct {
	N                                 int
	Title, Date, Sender, Kind, Person string
	Tags                              []string
	Pages                             [][]string
	LowReason                         string
}

var longTitle = "Annual consolidated statement of charges, standing fees, adjustments and refunds for the property at 1 Example Street including the garage and the garden annexe"

type tmpl struct {
	sender, doc, kind string
	tags              []string
	body              []string // {P} person, {A} amount, {D} date, {R} reference, {Y} year
}

var tmpls = []tmpl{
	{"Acme Energy", "Electricity and gas statement", "Bill", []string{"utilities", "home"}, []string{
		"Dear {P},", "Here is your statement for the quarter ending {D}. Your total is {A}, which will be collected by Direct Debit in fourteen days.",
		"Gas used for the boiler and hob: 2,914 kWh. Electricity: 611 kWh.", "Your usage is higher than this time last year, mostly on the coldest weeks of the quarter."}},
	{"Globex Water", "Water and wastewater bill", "Bill", []string{"utilities", "home"}, []string{
		"Dear {P},", "Amount due: {A}. Meter reading 004821 taken on {D}.", "Please tell us if you find a leak. A dripping overflow can waste 400 litres a day."}},
	{"Initech Insurance", "Home insurance renewal", "Insurance", []string{"insurance", "home"}, []string{
		"Dear {P},", "Your buildings and contents policy renews on {D}. The premium for the year is {A}.",
		"Home emergency cover includes the boiler, plumbing and drains, up to 1,000 pounds per claim. A boiler older than fifteen years is excluded unless it has been serviced in the last twelve months.",
		"If you do nothing we will renew your policy automatically."}},
	{"Umbrella Bank", "Current account statement", "Statement", []string{"banking"}, []string{
		"Account holder: {P}. Statement date {D}.", "03  Acme Energy  Direct Debit      128.40", "07  Salary credit               2,314.77",
		"12  O'Example Plumbing boiler repair   186.00", "21  Hooli Mobile                   23.00", "Closing balance {A}"}},
	{"Hooli Mobile", "Mobile phone invoice", "Invoice", []string{"utilities"}, []string{
		"Hello {P},", "Your monthly charge is {A}. You used 11.2 GB of data.", "Nothing to do: we collect payment on {D}."}},
	{"Example Clinic", "Appointment letter", "Letter", []string{"health"}, []string{
		"Dear {P},", "An appointment has been made for you on {D} at 09:40 in Room 3.", "Please bring a list of your current medicines. Telephone us if you cannot attend."}},
	{"Stark Motors", "Car service receipt", "Receipt", []string{"car"}, []string{
		"Customer: {P}. Registration AB00 ABC. Date {D}.", "Annual service, oil and filter, rear wiper blade.", "Total paid: {A}. Next service due in twelve months or 10,000 miles."}},
	{"Wayne Tax Office", "Notice of tax code", "Notice", []string{"tax"}, []string{
		"{P},", "Your tax code for {Y} to the following year is 1257L.", "The estimate of your tax for the year is {A}. Check the figures and tell us if anything has changed."}},
	{"O'Example Plumbing", "Boiler service record", "Certificate", []string{"home", "warranty"}, []string{
		"Customer: {P}, 1 Example Street.", "Boiler: Initech Combi 28 combination boiler, serial 21-4478-AB, installed 2017.",
		"Flue checked, condensate trap cleaned, gas pressure 20 mbar. Boiler pressure topped up to 1.3 bar.",
		"The expansion vessel is weak and should be replaced before winter. Next boiler service due by {D}.", "Charge: {A}"}},
	{"Soylent Foods Ltd", "Payslip", "Statement", []string{"banking", "tax"}, []string{
		"Employee: {P}   Pay date: {D}", "Basic pay            2,750.00", "Income tax             312.40", "National Insurance     136.11", "Pension                123.72", "Net pay              {A}"}},
	{"Example Passport Office", "Passport", "Certificate", []string{"keep-forever"}, []string{
		"PASSPORT   Type P   No. X0000000", "Surname: EXAMPLE", "Given names: {P}", "Nationality: Invented citizen", "Date of issue: {D}", "P<EXAEXAMPLE<<{P}<<<<<<<<<<<<<<<<<<<<"}},
	{"The Very Long Named Mutual Friendly Society of Homeowners and Tenants", "Membership letter", "Letter", []string{"warranty", "kitchen", "2025", "keep-forever", "shared"}, []string{
		"Dear {P},", "Thank you for your continued membership. The yearly subscription of {A} is due on {D}.",
		"Members can book a heating engineer for a boiler check at a reduced rate."}},
	{"Beispiel & Söhne Büro", "Appliance warranty", "Contract", []string{"warranty", "kitchen"}, []string{
		"Warranty holder: {P}", "Dishwasher model MS-440, bought {D} for {A}.", "Parts and labour are covered for five years. Keep this certificate with your receipt."}},
}

var filler = []string{
	"Keep this document for your records. If anything here looks wrong, write to us within thirty days.",
	"You can manage your account online at any time. We will never ask for your password by telephone.",
	"If you are finding it hard to pay, please talk to us. There are several ways we can help.",
	"Calls may be recorded for training. Lines are open Monday to Friday, eight until six.",
}

var firstNames = []string{"Alex", "Sam", "Robin", ""}

func wrap(s string) []string {
	var out []string
	line := ""
	for _, w := range strings.Split(s, " ") {
		if line != "" && len(line)+len(w) > 78 {
			out = append(out, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	return append(out, line)
}

// makePaper is deterministic in n, so the fake AI's answer matches the text.
// The odd cases (long title, no date, low confidence) only apply to 100..8999.
func makePaper(n, pages int) paper {
	t := tmpls[n%len(tmpls)]
	d := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, (n*37)%2150)
	who := firstNames[n%4]
	name := who
	if name == "" {
		name = "Householder"
	}
	p := paper{N: n, Sender: t.sender, Kind: t.kind, Person: who, Tags: t.tags, Date: d.Format("2006-01-02"), Title: t.doc + " " + d.Format("Jan 2006")}
	r := strings.NewReplacer("{P}", name, "{A}", fmt.Sprintf("£%d.%02d", 18+(n*7)%900, (n*13)%100), "{D}", d.Format("2 January 2006"), "{Y}", d.Format("2006"))
	for page := 1; page <= pages; page++ {
		lines := []string{t.sender, t.doc, fmt.Sprintf("Reference REF-%04d    Page %d of %d", n, page, pages), d.Format("2 January 2006"), ""}
		if page == 1 {
			for _, b := range t.body {
				lines = append(lines, wrap(r.Replace(b))...)
			}
		} else {
			lines = append(lines, fmt.Sprintf("Section %d. Terms and details", page))
			lines = append(lines, wrap(r.Replace(t.body[(page-1)%len(t.body)]))...)
			if page%4 == 0 {
				lines = append(lines, wrap("Claims for a broken boiler must be reported within seven days of the fault.")...)
			}
		}
		for i := range (n + page) % 5 {
			lines = append(lines, "")
			lines = append(lines, wrap(filler[(n+i+page)%len(filler)])...)
		}
		p.Pages = append(p.Pages, lines)
	}
	if n >= 100 && n < 9000 {
		switch {
		case n%13 == 0:
			p.Title = fmt.Sprintf("%s (%d)", longTitle, n)
		case n%13 == 1:
			p.Title = fmt.Sprintf("Pneumonoultramicroscopicsilicovolcanoconiosis_scan_final_v2_FINAL_%d", n)
		case n%11 == 0:
			p.Date = ""
		case n%17 == 0:
			p.LowReason = "The scan is faint and two different dates appear on it"
		}
	}
	return p
}

func (p paper) filing() map[string]any {
	conf := "high"
	if p.LowReason != "" {
		conf = "low"
	}
	people := []string{} // null is no answer
	if p.Person != "" {
		people = append(people, p.Person)
	}
	return map[string]any{"title": p.Title, "date": p.Date, "sender": p.Sender, "type": p.Kind, "tags": p.Tags, "people": people,
		"note": "", "matched_collection_rules": []int64{}, "confidence": conf, "reason": p.LowReason, "doubts": []any{}}
}

func (p paper) text(page int) string { return strings.Join(p.Pages[(page-1)%len(p.Pages)], "\n") }
