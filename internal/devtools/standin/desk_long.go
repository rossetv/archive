//go:build dev

package main

import "time"

// Two papers of several pages that wait on the desk, whose answers are printed
// on different ones.

const (
	coverFile = "boiler-cover-renewal.pdf"
	clubFile  = "holiday-club-form.pdf"
)

// deskLong are those two, the oldest first. Alex uploaded both.
var deskLong = []struct {
	kept
	ago   time.Duration
	pages func() []*sheet
}{
	{kept{file: clubFile, answer: unsure(
		filing("Holiday club, February 2027", "2026-12-19", "Example School", "Letter", []string{"Sam"}, ""),
		"It has a letter and a form to fill in",
		doubtAbout("type", "It has a letter and a form to fill in", "Dear families", alternative("Form", "Booking form")),
		doubtAbout("person", "Two names are on the form", "Sam Example", alternative("Alex", "Alex Example")))},
		6 * time.Minute, holidayClub},
	{kept{file: coverFile, answer: unsure(
		filing("Boiler cover renewal", "2026-12-04", "Example Heating", "Letter", nil, ""),
		"The paper has three dates",
		doubtAbout("date", "The paper has three dates", "4 December 2026",
			alternative("2027-01-12", "12 January 2027"), alternative("2026-11-20", "20 November 2026")))},
		3 * time.Minute, boilerCover},
}

func boilerCover() []*sheet {
	head := func(n string) *sheet {
		s := portrait()
		s.fill(0, 0, 595, 10, rust)
		s.text(50, 62, 18, bold, rust, "Example Heating")
		s.text(490, 62, 9, sans, soft, "Page "+n+" of 3")
		return s
	}
	a, b, c := head("1"), head("2"), head("3")
	for i, l := range []string{"Alex Example", "1 Example Street", "Exampleton EX1 1EX"} {
		a.text(50, 110+15*i, 11, sans, ink, l)
	}
	a.text(395, 110, 11, sans, ink, "4 December 2026")
	a.text(395, 125, 11, sans, soft, "Plan 0000 1111")
	a.text(50, 196, 22, bold, ink, "Your boiler cover is due to renew")
	y := a.para(50, 230, 11, sans, "Your cover for the boiler and seven radiators runs out soon. You do not have to do anything: it carries on by itself, at the price below, unless you tell us not to.")
	a.fill(50, y+14, 495, 92, sand)
	a.text(70, y+42, 11, sans, soft, "New price, each month")
	a.text(70, y+84, 32, bold, rust, "£14.20")
	a.text(330, y+42, 11, sans, soft, "Last year")
	a.text(330, y+78, 20, bold, ink, "£13.65")
	y = a.para(50, y+140, 11, sans, "The next page says what is covered and when we last came to you. The last page is yours to sign and send back if anything has changed at home.")
	a.para(50, y+16, 11, sans, "Thank you for staying with us for another year.")
	b.text(50, 122, 18, bold, ink, "What is covered")
	for i, r := range [][2]string{{"Boiler and controls", "Covered"}, {"Seven radiators and valves", "Covered"}, {"Hot water tank", "Covered"}, {"Pipes under the floor", "Not covered"}, {"One service each year", "Included"}} {
		y := 156 + 27*i
		b.text(50, y, 11, sans, ink, r[0])
		b.text(420, y, 11, sans, ink, r[1])
		b.line(50, 545, y+10)
	}
	b.text(50, 330, 18, bold, ink, "Your last service")
	b.para(50, 360, 11, sans, "We serviced the boiler on 20 November 2026. The engineer found nothing to put right and left the pressure at 1.4 bar.")
	c.text(50, 122, 18, bold, ink, "If anything has changed")
	c.para(50, 152, 11, sans, "Tell us about a new boiler, more radiators or a new address, sign below and send this page back in the envelope.")
	for i, l := range []string{"New boiler, make and model", "Number of radiators", "New address"} {
		c.text(50, 226+48*i, 10, sans, soft, l)
		c.line(50, 545, 250+48*i)
	}
	c.text(50, 400, 10, sans, soft, "Signed")
	c.text(56, 424, 17, serif, blue, "Alex Example")
	c.line(50, 280, 430)
	c.text(330, 400, 10, sans, soft, "Send back by")
	c.text(330, 424, 14, bold, ink, "12 January 2027")
	return []*sheet{a, b, c}
}

func holidayClub() []*sheet {
	head := func(n string) *sheet {
		s := portrait()
		s.fill(50, 46, 34, 34, green)
		s.text(96, 69, 17, bold, green, "Example School")
		s.text(490, 69, 9, sans, soft, "Page "+n+" of 4")
		return s
	}
	a, b, c, d := head("1"), head("2"), head("3"), head("4")
	a.text(50, 128, 11, sans, ink, "19 December 2026")
	a.text(50, 176, 11, sans, ink, "Dear families,")
	y := a.para(50, 206, 11, sans, "The holiday club runs again in the February half-term, from nine to three each day, in the school hall and on the playing field. There are forty places.")
	y = a.para(50, y+12, 11, sans, "The days are on the next page. To book, fill in the form and hand it in at the office before the end of January. Payment is made on the first morning.")
	a.para(50, y+12, 11, sans, "With kind regards, the club team")
	b.text(50, 130, 18, bold, ink, "The five days")
	for i, r := range [][2]string{{"Monday", "Clay and paint"}, {"Tuesday", "Football and rounders"}, {"Wednesday", "A walk to the farm"}, {"Thursday", "Baking"}, {"Friday", "A play for parents, at two"}} {
		b.text(50, 166+30*i, 12, bold, ink, r[0])
		b.text(170, 166+30*i, 12, sans, ink, r[1])
		b.line(50, 545, 178+30*i)
	}
	c.text(50, 130, 18, bold, ink, "Booking form")
	for i, r := range [][2]string{{"Name of the child", "Sam Example"}, {"Class", "4B"}, {"Days", "Monday, Tuesday, Friday"}, {"Allergies", "None"}} {
		c.text(50, 170+48*i, 10, sans, soft, r[0])
		c.text(56, 194+48*i, 15, serif, blue, r[1])
		c.line(50, 545, 200+48*i)
	}
	d.text(50, 130, 18, bold, ink, "Who may collect")
	d.text(50, 170, 10, sans, soft, "Name of the parent")
	d.text(56, 194, 15, serif, blue, "Alex Example")
	d.line(50, 545, 200)
	d.para(50, 240, 11, sans, "Only the person named here may collect a child, unless you ring the office first.")
	return []*sheet{a, b, c, d}
}
