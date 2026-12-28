//go:build dev

package main

// Invented papers that are long, of mixed shapes or very tall, for trying the
// reading of a document. The -pages flag adds them.

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"time"
)

const (
	sans = iota + 1
	bold
	serif
	mono
	monoBold
)

// Colours of the papers, as PDF RGB operands.
const (
	ink   = "0.14 0.13 0.11"
	soft  = "0.42 0.39 0.35"
	rule  = "0.73 0.70 0.64"
	blue  = "0.12 0.37 0.49"
	pale  = "0.87 0.91 0.93"
	rust  = "0.65 0.29 0.12"
	sand  = "0.92 0.90 0.85"
	wood  = "0.45 0.36 0.28"
	till  = "0.97 0.96 0.94"
	green = "0.18 0.42 0.26"
)

// sheet is one page of its own size, drawn with y counted down from the top.
type sheet struct {
	w, h int
	body bytes.Buffer
}

func portrait() *sheet  { return &sheet{w: 595, h: 842} }
func landscape() *sheet { return &sheet{w: 842, h: 595} }

func (s *sheet) text(x, y, size, font int, colour, t string) {
	fmt.Fprintf(&s.body, "BT /F%d %d Tf %s rg %d %d Td (%s) Tj ET\n", font, size, colour, x, s.h-y, latin1(t))
}

// para writes t in lines of up to 78 characters and returns the y below it.
func (s *sheet) para(x, y, size, font int, t string) int {
	for _, l := range wrap(t) {
		s.text(x, y, size, font, ink, l)
		y += size * 3 / 2
	}
	return y
}

func (s *sheet) fill(x, y, w, h int, colour string) {
	fmt.Fprintf(&s.body, "%s rg %d %d %d %d re f\n", colour, x, s.h-y-h, w, h)
}

func (s *sheet) box(x, y, w, h int, colour string) {
	fmt.Fprintf(&s.body, "%s RG 1.2 w %d %d %d %d re S\n", colour, x, s.h-y-h, w, h)
}

func (s *sheet) line(x1, x2, y int) {
	fmt.Fprintf(&s.body, "%s RG 0.7 w %d %d m %d %d l S\n", rule, x1, s.h-y, x2, s.h-y)
}

func sheetsPDF(sheets []*sheet) []byte {
	const first = 8 // after the catalog, the page tree and the five fonts
	kids := make([]string, len(sheets))
	fonts := ""
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", ""}
	for i, name := range []string{"Helvetica", "Helvetica-Bold", "Times-Roman", "Courier", "Courier-Bold"} {
		fonts += fmt.Sprintf("/F%d %d 0 R ", i+1, len(objs)+1)
		objs = append(objs, fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /%s /Encoding /WinAnsiEncoding >>", name))
	}
	for i, s := range sheets {
		kids[i] = fmt.Sprintf("%d 0 R", first+2*i)
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Contents %d 0 R /Resources << /Font << %s>> >> >>", s.w, s.h, first+2*i+1, fonts),
			stream("", s.body.Bytes()))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(sheets))
	return buildPDF(objs, "")
}

func waterBill() []*sheet {
	var out []*sheet
	for n := 1; n <= 3; n++ {
		s := portrait()
		// A drop of water.
		fmt.Fprintf(&s.body, "%s rg 60 796 m 67 787 70 782 70 777 c 70 764 50 764 50 777 c 50 782 53 787 60 796 c f\n", blue)
		s.text(72, 68, 17, bold, blue, "Brindlewick Water")
		s.text(430, 60, 9, sans, soft, "Account 40 7718 2203")
		s.text(495, 74, 9, sans, soft, fmt.Sprintf("Page %d of 3", n))
		out = append(out, s)
	}
	s := out[0]
	for i, l := range []string{"Odalys and Ferran Verrin", "12 Larkfield Rise", "Brindlewick", "BW4 7QF"} {
		s.text(50, 132+14*i, 10, sans, ink, l)
	}
	s.text(390, 132, 10, sans, ink, "Bill date    2 October 2026")
	s.text(390, 148, 10, sans, ink, "Period    1 July to 30 September")
	s.text(390, 164, 10, sans, ink, "Bill number    2026-3-08841")
	s.text(50, 238, 26, bold, ink, "Your water bill")
	s.text(50, 260, 13, sans, soft, "July to September 2026")
	s.fill(50, 288, 495, 118, pale)
	s.text(70, 318, 12, sans, blue, "Amount due")
	s.text(70, 368, 42, bold, blue, "£86.40")
	s.text(340, 318, 12, sans, blue, "We will collect it on")
	s.text(340, 346, 18, bold, blue, "16 October 2026")
	s.text(340, 368, 10, sans, blue, "by Direct Debit. Nothing to do.")
	s.text(50, 450, 14, bold, ink, "At a glance")
	for i, r := range [][2]string{{"Last bill", "£81.15"}, {"Payment received 16 July, thank you", "-£81.15"}, {"This bill", "£86.40"}, {"Total to pay", "£86.40"}} {
		y := 478 + i*25
		s.text(50, y, 11, sans, ink, r[0])
		s.text(500, y, 11, sans, ink, r[1])
		s.line(50, 545, y+9)
	}
	y := s.para(50, 612, 10, sans, "You used 31 cubic metres of water this quarter, about 340 litres a day. That is 4 cubic metres more than the same quarter last year. A dry August is the usual reason, and page 3 shows how your use compares.")
	s.para(50, y+10, 10, sans, "Your meter was read by our van on 28 September. If the reading on page 2 looks wrong, tell us before the collection date and we will check it with you.")

	s.line(50, 545, 770)
	s.text(50, 788, 8, sans, soft, "Brindlewick Water, Sluice House, Weir Lane, Brindlewick BW1 1AA")
	s.text(50, 801, 8, sans, soft, "Questions: 0555 010 0182, weekdays 8 to 6. Leaks: 0555 010 0199, at any time.")

	s = out[1]
	s.text(50, 132, 24, bold, ink, "Your charges")
	s.fill(50, 178, 495, 54, sand)
	for i, r := range [][2]string{{"Meter", "W-55 20418"}, {"Read on", "28 September"}, {"Last time", "1,204"}, {"This time", "1,235"}, {"Used", "31 m3"}} {
		s.text(66+i*98, 199, 8, sans, soft, r[0])
		s.text(66+i*98, 218, 12, bold, ink, r[1])
	}
	s.text(50, 272, 13, bold, ink, "How it adds up")
	for i, r := range [][4]string{{"Item", "Quantity", "Rate", "Amount"}, {"Water supplied", "31 m3", "£1.70", "£52.70"}, {"Standing charge", "92 days", "£0.154", "£14.20"}, {"Wastewater", "31 m3", "£0.629", "£19.50"}, {"Total due", "", "", "£86.40"}} {
		y := 300 + i*27
		for j, x := range []int{50, 290, 390, 500} {
			s.text(x, y, 11, sans, ink, r[j])
		}
		s.line(50, 545, y+10)
	}
	y = 470
	for _, r := range [][2]string{
		{"Water supplied", "is every litre that went through your meter since the last reading."},
		{"Standing charge", "covers the pipes, the meter and the reading of it, however little you use."},
		{"Wastewater", "is what it costs to take water away and clean it."},
	} {
		s.text(50, y, 11, bold, ink, r[0])
		y = s.para(50, y+16, 10, sans, r[1]) + 12
	}
	s.box(50, 640, 495, 74, blue)
	s.text(68, 664, 11, bold, blue, "On a low income?")
	s.para(68, 682, 10, sans, "The Weir Fund halves the standing charge for homes that qualify. Ask for form WF2 by 30 November.")

	s = out[2]
	s.text(50, 132, 24, bold, ink, "How your use compares")
	s.text(50, 156, 11, sans, soft, "Cubic metres in each quarter")
	for i, q := range []struct {
		name string
		v    int
	}{{"Q3 25", 27}, {"Q4 25", 24}, {"Q1 26", 23}, {"Q2 26", 29}, {"Q3 26", 31}} {
		x, h := 66+i*98, q.v*5
		s.fill(x, 356-h, 62, h, blue)
		s.text(x+24, 348-h, 12, bold, ink, fmt.Sprint(q.v))
		s.text(x+17, 374, 10, sans, soft, q.name)
	}
	s.text(50, 424, 14, bold, ink, "Other ways to pay")
	y = s.para(50, 448, 10, sans, "By phone on 0555 010 0182, or at the counter at Sluice House, Weir Lane, Tuesday to Friday, 9 to 4.")
	s.text(50, y+30, 14, bold, ink, "Moving home")
	s.para(50, y+52, 10, sans, "Give us five days' notice and we will read the meter on the day you leave. The standing charge stops that day.")
	s.box(50, 692, 495, 84, rule)
	s.text(66, 718, 10, sans, ink, "Payment slip: Odalys and Ferran Verrin, 12 Larkfield Rise")
	s.text(440, 744, 24, bold, ink, "£86.40")
	return out
}

var clauses = []string{"The home", "The term", "The rent", "The deposit", "Bills and services", "Care of the home", "Repairs", "Entry by the landlord",
	"Keys and locks", "The garden", "Pets", "Smoking", "Alterations", "Insurance", "Ending the agreement", "Leaving the home", "Disputes"}

var duties = []string{"give notice in writing", "keep the rooms aired", "report any fault within a week", "pay on the first of the month",
	"leave the fittings where they are", "ask before changing anything", "allow a visit on a day's notice"}

func agreement() []*sheet {
	const pages = 48
	out := make([]*sheet, 0, pages)
	for n := 1; n <= pages; n++ {
		s := portrait()
		if n == 17 || n == 31 {
			s = landscape()
		}
		s.text(70, s.h-40, 8, serif, soft, "Tenancy agreement, 4 Quillon Mews")
		s.text(s.w-120, s.h-40, 8, serif, soft, fmt.Sprintf("Page %d of %d", n, pages))
		s.line(70, s.w-70, s.h-56)
		out = append(out, s)
		switch n {
		case 1:
			s.text(70, 220, 30, serif, ink, "Tenancy agreement")
			s.text(70, 254, 16, serif, soft, "4 Quillon Mews, Brindlewick")
			s.para(70, 320, 12, serif, "Made on 11 December 2026 between Quillon Lettings, acting for the landlord, and Ferran Verrin and Odalys Verrin, the tenants. The plan of the home is on page 17 and the list of its contents on page 31.")
		case 17:
			plan(s)
		case 31:
			inventory(s)
		default:
			topic := clauses[n%len(clauses)]
			s.text(70, 110, 11, sans, soft, fmt.Sprintf("Clause %d", n))
			s.text(70, 148, 26, serif, ink, topic)
			y := 200
			for i := range 4 {
				y = s.para(70, y, 11, serif, fmt.Sprintf("%d.%d  On the matter of %s, the tenant will %s. Part %d of this clause applies from month %d of the term.",
					n, i+1, strings.ToLower(topic), duties[(n+i)%len(duties)], i+1, (n+i)%12+1)) + 16
			}
			switch n {
			case 6, 23, 44:
				s.para(70, y, 11, serif, "The standing charge for water, gas and electricity is paid by the tenant for every day of the term.")
			}
		}
	}
	return out
}

func plan(s *sheet) {
	s.text(70, 70, 20, serif, ink, "Plan of the home")
	s.text(70, 92, 9, serif, soft, "Ground floor left, first floor right. Measures in metres. Not to scale.")
	for _, r := range []struct {
		x, y, w, h int
		name, size string
	}{
		{75, 115, 235, 155, "Kitchen", "4.1 by 3.2"}, {310, 115, 160, 93, "Hall", "2.8 by 1.9"}, {310, 208, 160, 62, "Store", "2.8 by 1.2"},
		{75, 270, 395, 185, "Living room", "6.9 by 3.8"}, {75, 455, 395, 65, "Yard", "6.9 by 2.1"},
		{525, 115, 135, 175, "Bedroom 1", "3.9 by 3.6"}, {660, 115, 110, 115, "Bathroom", "3.2 by 2.3"}, {660, 230, 110, 60, "Landing", "3.2 by 1.2"},
		{525, 290, 245, 165, "Bedroom 2", "7.1 by 3.4"},
	} {
		s.box(r.x, r.y, r.w, r.h, ink)
		s.text(r.x+r.w/2-28, r.y+r.h/2, 11, serif, ink, r.name)
		s.text(r.x+r.w/2-22, r.y+r.h/2+14, 9, serif, soft, r.size)
	}
}

func inventory(s *sheet) {
	s.text(70, 70, 20, serif, ink, "Schedule of contents")
	rows := [][4]string{{"Room", "Item", "Condition", "Number"}, {"Kitchen", "Electric cooker with four rings", "Good", "1"}, {"Kitchen", "Fridge and freezer", "Good", "1"},
		{"Kitchen", "Table with four chairs", "Scratched top", "1"}, {"Hall", "Coat hooks", "Good", "6"}, {"Living room", "Two-seat sofa, grey", "Clean", "1"},
		{"Living room", "Bookcase", "Good", "2"}, {"Bedroom 1", "Double bed and mattress", "New", "1"}, {"Bedroom 2", "Wardrobe", "Door sticks", "1"},
		{"Bathroom", "Mirrored cabinet", "Good", "1"}, {"Yard", "Water butt", "Fair", "1"}}
	for i, r := range rows {
		y := 112 + i*36
		font := serif
		if i == 0 {
			font = bold
			s.fill(70, y-18, 702, 28, sand)
		}
		for j, x := range []int{78, 230, 530, 700} {
			s.text(x, y, 11, font, ink, r[j])
		}
		s.line(70, 772, y+12)
	}
}

// receipt is a till receipt on a table, seven times as tall as it is wide.
func receipt() []*sheet {
	s := &sheet{w: 400, h: 2800}
	s.fill(0, 0, s.w, s.h, wood)
	s.fill(38, 34, 324, s.h-68, till)
	s.text(83, 92, 25, monoBold, ink, "PEBBLE & THYME")
	s.text(130, 116, 13, mono, ink, "Kitchen and garden")
	s.text(98, 136, 12, mono, ink, "3 Tollgate Yard, Brindlewick")
	s.text(97, 164, 12, mono, ink, "Sat 5 December 2026  11:42")
	s.text(128, 182, 12, mono, ink, "Till 2   Served by Runa")
	s.line(58, 342, 200)
	type item struct {
		name  string
		pence int
	}
	y, total, count := 240, 0, 0
	row := func(name string, pence, font int, colour string) {
		s.text(58, y, 14, font, colour, fmt.Sprintf("%-22s%7.2f", name, float64(pence)/100))
		y += 34
	}
	for _, g := range []struct {
		name  string
		items []item
	}{
		{"KITCHEN", []item{{"Cast iron pan 26cm", 3400}, {"Wooden spoon x3", 750}, {"Tea towels, pair", 900}, {"Glass jar 1l x4", 1400}, {"Bread tin", 1125}, {"Peeler", 450}, {"Measuring jug", 680}, {"Oven gloves", 1200}}},
		{"GARDEN", []item{{"Secateurs", 2200}, {"Twine, green", 320}, {"Broad bean seed", 295}, {"Tulip bulbs x30", 1350}, {"Terracotta pot 20cm", 875}, {"Terracotta pot 14cm", 525}, {"Seed tray x2", 600}, {"Leaf rake", 1840}}},
		{"PANTRY", []item{{"Heather honey", 780}, {"Oat biscuits x2", 560}, {"Plum chutney", 495}, {"Loose tea 250g", 840}, {"Sea salt", 375}, {"Rapeseed oil", 690}}},
		{"BAKERY", []item{{"Seeded loaf", 340}, {"Rye loaf", 360}, {"Cinnamon buns x4", 620}, {"Cheese scones x2", 390}, {"Oat flapjack", 210}, {"Ginger cake", 575}, {"Crusty rolls x6", 300}}},
		{"HARDWARE", []item{{"Picture hooks", 185}, {"Fuse wire", 140}, {"Wood glue", 465}, {"Sandpaper pack", 320}, {"Door wedge x2", 250}, {"Garden gloves", 750}, {"Torch batteries x4", 420}}},
		{"GIFTS", []item{{"Beeswax candle x2", 1500}, {"Wrapping paper x3", 975}, {"Ribbon, red", 260}, {"Card, robin", 280}, {"Card, holly", 280}}},
	} {
		s.text(58, y, 13, monoBold, ink, g.name)
		y += 32
		sub := 0
		for _, i := range g.items {
			row(i.name, i.pence, mono, ink)
			sub += i.pence
			count++
		}
		total += sub
		row("Subtotal", sub, mono, soft)
		y += 30
	}
	s.line(58, 342, y)
	y += 40
	row("TOTAL GBP", total, monoBold, ink)
	row("Card **** 0000", total, mono, ink)
	y += 20
	for _, l := range []string{fmt.Sprintf("%d items", count), "The cast iron pan has a", "25 year guarantee.", "Keep this receipt.", "", "Thank you for shopping", "with us."} {
		s.text(58, y, 13, mono, ink, l)
		y += 30
	}
	return []*sheet{s}
}

func certificate() []*sheet {
	front := portrait()
	front.fill(0, 0, 595, 12, rust)
	front.text(50, 66, 21, bold, rust, "Tamberline Heating")
	front.text(50, 86, 9, sans, soft, "Unit 6, Foundry Court, Brindlewick BW3 9LD")
	front.text(440, 66, 12, bold, ink, "No. TH-20933")
	front.text(50, 140, 24, bold, ink, "Boiler service certificate")
	front.fill(50, 166, 495, 90, sand)
	front.text(64, 188, 9, sans, soft, "Date of service")
	front.text(64, 212, 17, bold, ink, "03/11/2026")
	front.text(280, 188, 9, sans, soft, "Address")
	front.text(280, 208, 11, sans, ink, "12 Larkfield Rise, Brindlewick")
	front.text(64, 232, 9, sans, soft, "Engineer: Bram Oakhurst")
	front.text(280, 232, 9, sans, soft, "Appliance: Calder 24 combi, serial CB24-118-7702")
	front.text(50, 306, 14, bold, ink, "What was checked")
	for i, r := range [][3]string{{"Gas pressure at the meter", "21.2 mbar", "Pass"}, {"Burner pressure", "13.0 mbar", "Pass"}, {"Flue, joints and terminal", "Sound", "Pass"},
		{"Flue gases, CO to CO2", "0.0011", "Pass"}, {"Heat exchanger", "Cleaned", "Pass"}, {"Condensate trap", "Cleaned and refilled", "Pass"},
		{"Expansion vessel", "Topped up to 1.0 bar", "Pass"}, {"Safety valve", "Weeping slightly", "Advice"}, {"Carbon monoxide alarm", "Tested, good until 2029", "Pass"}} {
		y, colour := 336+i*28, green
		if r[2] != "Pass" {
			colour = rust
		}
		front.text(50, y, 11, sans, ink, r[0])
		front.text(270, y, 11, sans, ink, r[1])
		front.text(500, y, 11, bold, colour, r[2])
		front.line(50, 545, y+10)
	}
	front.text(495, 800, 9, sans, soft, "Page 1 of 2")

	back := portrait()
	back.fill(0, 0, 595, 12, rust)
	back.text(50, 70, 18, bold, ink, "Fennimore Boiler Register")
	back.text(50, 90, 9, sans, soft, "Record of a service, entered for the household")
	y := back.para(50, 140, 11, sans, "This service has been entered in the register against the appliance at 12 Larkfield Rise. Keep both pages together: the next person to work on the boiler will ask to see them.")
	y = back.para(50, y+20, 11, sans, "Advice given: replace the safety valve before the next heating season. The next service is due within twelve months.")
	back.box(50, y+30, 495, 90, rust)
	back.text(66, y+56, 11, bold, rust, "Signed for the engineer")
	back.text(66, y+88, 16, serif, ink, "Bram Oakhurst")
	back.text(495, 800, 9, sans, soft, "Page 2 of 2")
	return []*sheet{front, back}
}

func minuteBook() []*sheet {
	out := make([]*sheet, 500)
	for i := range out {
		s := portrait()
		s.text(70, 90, 14, serif, ink, "Brindlewick Allotment Society minute book")
		s.text(70, 140, 40, serif, ink, fmt.Sprintf("Page %d of %d", i+1, len(out)))
		out[i] = s
	}
	return out
}

type pageSample struct {
	name, file string
	sheets     func() []*sheet
	filing     map[string]any
}

func filing(title, date, sender, kind string, people []string, note string, tags ...string) map[string]any {
	return map[string]any{"title": title, "date": date, "sender": sender, "type": kind, "tags": append([]string{}, tags...), "people": append([]string{}, people...),
		"note": note, "matched_collection_rules": []int64{}, "confidence": "high", "reason": "", "doubts": []any{}}
}

// The last one added tops the library.
var pageSamples = []pageSample{
	{"book", "allotment-minute-book.pdf", minuteBook, filing("Allotment society minute book", "2025-03-14", "Brindlewick Allotment Society", "Record", nil, "")},
	{"receipt", "pebble-and-thyme-receipt.pdf", receipt, filing("Pebble & Thyme receipt", "2026-12-05", "Pebble & Thyme", "Receipt", []string{"Odalys"}, "The pan has a 25 year guarantee.", "guarantee")},
	{"certificate", "scan_20261214_1902.pdf", certificate, doubtful(filing("Boiler service certificate", "2026-11-03", "Tamberline Heating", "Certificate", nil, "", "home"))},
	{"agreement", "scan_20261211_2204.pdf", agreement, filing("Tenancy agreement, 4 Quillon Mews", "2026-12-11", "Quillon Lettings", "Contract", []string{"Ferran", "Odalys"}, "Signed copy. The plan of the home is on page 17.", "tenancy")},
	{"bill", "brindlewick_2026_q3.pdf", waterBill, filing("Water bill, July to September", "2026-10-02", "Brindlewick Water", "Bill", []string{"Odalys", "Ferran"}, "Paid by direct debit on the 16th. Amount due 86.40.", "utilities")},
}

func doubtful(f map[string]any) map[string]any {
	f["confidence"], f["reason"] = "low", "Two names are printed and the date can be read two ways"
	alternative := func(value, printed string) []any { return []any{map[string]any{"value": value, "printed": printed}} }
	f["doubts"] = []any{
		map[string]any{"field": "sender", "why": "Two names are printed.", "printed": "Tamberline Heating", "others": alternative("Fennimore Boiler Register", "Fennimore Boiler Register")},
		map[string]any{"field": "date", "why": "It can be read two ways.", "printed": "03/11/2026", "others": alternative("2026-03-11", "03/11/2026")},
	}
	return f
}

// addPageSamples sends the papers through the app's own pipeline; a.Run must be running.
func (l *library) addPageSamples(ctx context.Context, alex int64) {
	add := l.adder(ctx, alex)
	for _, s := range pageSamples {
		add(sheetsPDF(s.sheets()), s.file, l.cols[0])
	}
	l.wait(ctx, 2*time.Minute)
}

// pageSampleIDs finds the papers by their file names, so a restart finds them too.
func (l *library) pageSampleIDs(ctx context.Context) map[string]int64 {
	ids := map[string]int64{}
	for _, s := range pageSamples {
		var id int64
		if err := l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM documents WHERE filename = ?`, s.file).Scan(&id); err != nil {
			log.Printf("no page sample %s: %v", s.name, err)
			continue
		}
		ids[s.name] = id
	}
	return ids
}
