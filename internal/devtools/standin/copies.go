//go:build dev

package main

// The second scans the -copies flag adds to the household of -desk: made-up
// papers that are each here twice, drawn as a scanner would leave them, with
// the fake AI's word on each two.

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	pageW, pageH = 595, 842
	newDPI       = 300
	oldDPI       = 100
	// How far down an old scan lies, as a share of the page: its last line is off it.
	slip = 0.062
)

var (
	scanInk   = color.RGBA{33, 33, 33, 255}
	scanFaint = color.RGBA{110, 110, 110, 255}
	scanRule  = color.RGBA{190, 190, 190, 255}
	scanTeal  = color.RGBA{27, 87, 96, 255}
	scanPale  = color.RGBA{214, 224, 222, 255}
	scanPen   = color.RGBA{35, 52, 135, 255}
	scanRed   = color.RGBA{170, 66, 52, 255}
)

// canvas is one page: what is drawn on it, and the text a scanner reads there,
// which lies unseen over the picture.
type canvas struct{ drawn, read bytes.Buffer }

func rgb(c color.RGBA) string {
	return fmt.Sprintf("%.3f %.3f %.3f", float64(c.R)/255, float64(c.G)/255, float64(c.B)/255)
}

// write draws s with its baseline y points from the top. Fonts: 1 plain, 2
// bold, 3 the hand that signs, 4 the hand that writes.
func (c *canvas) write(x, y, size, font int, col color.RGBA, s string) {
	fmt.Fprintf(&c.drawn, "BT %s rg /F%d %d Tf %d %d Td (%s) Tj ET\n", rgb(col), font, size, x, pageH-y, latin1(s))
}

// print is write for print, which the scanner reads.
func (c *canvas) print(x, y, size, font int, col color.RGBA, s string) {
	c.write(x, y, size, font, col, s)
	fmt.Fprintf(&c.read, "BT 3 Tr /F1 %d Tf %d %d Td (%s) Tj ET\n", size, x, pageH-y, latin1(s))
}

func (c *canvas) fill(x, y, w, h int, col color.RGBA) {
	fmt.Fprintf(&c.drawn, "%s rg %d %d %d %d re f\n", rgb(col), x, pageH-y-h, w, h)
}

func (c *canvas) signature() {
	c.write(54, 492, 23, 3, scanPen, "Pat Sample")
	fmt.Fprintf(&c.drawn, "%s RG 1.6 w 52 %d m 90 %d 130 %d 180 %d c S\n", rgb(scanPen), pageH-495, pageH-488, pageH-501, pageH-490)
}

func (c *canvas) stamp(who string) {
	const x, y, r, k = 500.0, float64(pageH - 478), 37.0, 37 * 0.5523
	fmt.Fprintf(&c.drawn, "%s RG 2 w %.1f %.1f m %.1f %.1f %.1f %.1f %.1f %.1f c %.1f %.1f %.1f %.1f %.1f %.1f c %.1f %.1f %.1f %.1f %.1f %.1f c %.1f %.1f %.1f %.1f %.1f %.1f c S\n",
		rgb(scanRed), x+r, y, x+r, y+k, x+k, y+r, x, y+r, x-k, y+r, x-r, y+k, x-r, y,
		x-r, y-k, x-k, y-r, x, y-r, x+k, y-r, x+r, y-k, x+r, y)
	for i, s := range []string{"EXAMPLE", who, "- PAID -"} {
		c.write(500-len(s)*5/2, 468+i*12, 8, 2, scanRed, s)
	}
}

// guarantee is one of the made-up guarantees.
type guarantee struct{ what, number, amount, fitted, until, date string }

func (g guarantee) page(signed, stamped bool) *canvas {
	c := &canvas{}
	c.fill(0, 0, pageW, 10, scanTeal)
	c.print(42, 60, 17, 2, scanTeal, "Example Windows")
	c.print(430, 55, 8, 1, scanFaint, "2 Example Trading Estate")
	c.print(430, 67, 8, 1, scanFaint, "Exampleton EX2 2EX")
	for i, s := range []string{"Alex Example", "1 Example Street", "Exampleton EX1 1EX"} {
		c.print(42, 103+13*i, 9, 1, scanInk, s)
	}
	c.print(490, 103, 9, 1, scanInk, g.date)
	c.print(42, 180, 19, 2, scanInk, "Ten-year guarantee: "+strings.ToLower(g.what))
	c.print(42, 205, 9, 1, scanInk, "We guarantee the "+strings.ToLower(g.what)+" below against faults in the glass, the frames and")
	c.print(42, 217, 9, 1, scanInk, "our work for ten years from the day of the fitting.")
	for i, row := range [][2]string{{"Fitted on", g.fitted}, {"Work", g.what + ", white frames"}, {"Finish", "Sealed and tested, two keys"}, {"Fitted by", "Pat Sample"}} {
		y := 255 + 25*i
		c.print(42, y, 9, 1, scanFaint, row[0])
		c.print(170, y, 9, 1, scanInk, row[1])
		c.fill(42, y+8, 511, 1, scanRule)
	}
	c.fill(42, 350, 511, 54, scanPale)
	c.print(55, 368, 8, 1, scanFaint, "Paid in full")
	c.print(55, 390, 14, 2, scanTeal, g.amount)
	c.print(170, 368, 8, 1, scanFaint, "Guaranteed until")
	c.print(170, 390, 14, 2, scanTeal, g.until)
	c.print(42, 435, 9, 1, scanInk, "Keep this page. We ask for it, signed, with any claim.")
	c.fill(42, 500, 153, 1, scanFaint)
	c.print(42, 512, 7, 1, scanFaint, "Signed for Example Windows")
	c.fill(240, 500, 155, 1, scanFaint)
	c.print(240, 512, 7, 1, scanFaint, "Date")
	c.write(255, 492, 12, 4, scanPen, "12 / 3 / 24")
	if signed {
		c.signature()
	}
	if stamped {
		c.stamp("WINDOWS")
	}
	c.fill(42, 770, 511, 1, scanRule)
	c.print(42, 800, 8, 1, scanInk, "Guarantee number "+g.number+". Quote it with any claim.")
	return c
}

// lessons is the first two pages of the agreement; a third is left blank.
func lessons(page int) *canvas {
	c := &canvas{}
	c.fill(0, 0, pageW, 10, scanTeal)
	c.print(42, 60, 17, 2, scanTeal, "Example School of Motoring")
	title, lines := "Driving lessons agreement", []string{
		"This agreement is between Example School of Motoring and Alex Example of",
		"1 Example Street, Exampleton, for a course of driving lessons in a school car.",
		"The course is 20 lessons of 60 minutes each, at 34.00 a lesson, paid in advance.",
		"Lessons begin at the home address, or at another place agreed the day before.",
		"A lesson cancelled with less than 48 hours of notice is charged in full.",
		"The school may change the instructor, and says so as soon as it knows of it.",
	}
	if page == 2 {
		title, lines = "Terms of the course", []string{
			"The pupil brings a valid provisional licence to every lesson of the course.",
			"The school insures the car, the pupil and the instructor during each lesson.",
			"Either side may end the agreement with 14 days of written notice to the other.",
			"Lessons paid and not yet taken are then paid back, less a fee of 25.00.",
			"Complaints are made in writing to the school, which answers within 10 days.",
		}
	}
	c.print(42, 120, 17, 2, scanInk, title)
	for i, l := range lines {
		c.print(42, 160+24*i, 9, 1, scanInk, l)
	}
	if page == 2 {
		c.signature()
		c.fill(42, 500, 153, 1, scanFaint)
		c.print(42, 512, 7, 1, scanFaint, "Signed for the school")
	}
	return c
}

// vector is one page as a born-digital PDF, to be drawn and then scanned.
func (c *canvas) vector() []byte {
	font := func(name string) string {
		return "<< /Type /Font /Subtype /Type1 /BaseFont /" + name + " /Encoding /WinAnsiEncoding >>"
	}
	return buildPDF([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Contents 4 0 R /Resources << /Font << /F1 5 0 R /F2 6 0 R /F3 7 0 R /F4 8 0 R >> >> >>", pageW, pageH),
		stream("", c.drawn.Bytes()), font("Helvetica"), font("Helvetica-Bold"), font("Times-Italic"), font("Helvetica-Oblique")}, "")
}

// picture is the page as a scanner leaves it: the new ones sharp and in colour,
// the old ones coarse, grey and lying too low on the glass.
func (l *library) picture(ctx context.Context, c *canvas, old bool, lies float64) []byte {
	f := filepath.Join(l.render.dir, "render-copy.pdf")
	must(os.WriteFile(f, c.vector(), 0o600))
	defer func() { _ = os.Remove(f) }()
	doc, err := l.render.eng.Open(ctx, f)
	must(err)
	defer func() { _ = doc.Close(ctx) }()
	dpi := newDPI
	if old {
		dpi = oldDPI
	}
	w, h := pageW*dpi/72, pageH*dpi/72
	data, err := doc.ViewPageAt(ctx, 1, w)
	must(err)
	src, err := jpeg.Decode(bytes.NewReader(data))
	must(err)
	b := src.Bounds()
	if !old {
		// The engine draws no page at quite this size.
		img := image.NewRGBA(image.Rect(0, 0, w+1, h+1))
		for y := range h + 1 {
			for x := range w + 1 {
				img.Set(x, y, src.At(b.Min.X+x*b.Dx()/(w+1), b.Min.Y+y*b.Dy()/(h+1)))
			}
		}
		return toJPEG(img)
	}
	grey := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(grey, grey.Bounds(), image.NewUniform(color.Gray{150}), image.Point{}, draw.Src)
	down := int(lies * float64(b.Dy()))
	draw.Draw(grey, grey.Bounds().Add(image.Pt(0, down)), src, b.Min, draw.Src)
	noise := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // the same grain every time
	for y := range b.Dy() {
		for x := range b.Dx() {
			v := float64(grey.GrayAt(x, y).Y)
			if y >= down {
				v = 45 + v*0.72
			}
			// The lid's shadow along the right side.
			v -= 50 * math.Max(0, float64(x)/float64(b.Dx())-0.8) / 0.2
			grey.SetGray(x, y, color.Gray{uint8(min(255, max(0, v+float64(noise.IntN(11)-5))))})
		}
	}
	return toJPEG(grey)
}

// scanned is the scan of the pages as a PDF: a picture of each, with the text a
// scanner read laid unseen over it. A nil page is a blank one with no picture.
// width is the page's in points; an old scan that is cut lies too low.
func (l *library) scanned(ctx context.Context, pages []*canvas, old, cut bool, width int) []byte {
	lies := 0.0
	if cut {
		lies = slip
	}
	kids := []string{}
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"}
	for _, c := range pages {
		page := len(objs) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
		if c == nil {
			objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] >>", width, pageH))
			continue
		}
		pic := l.picture(ctx, c, old, lies)
		size, err := jpeg.DecodeConfig(bytes.NewReader(pic))
		must(err)
		space := "/DeviceRGB"
		if old {
			space = "/DeviceGray"
		}
		read := c.read.Bytes()
		if cut {
			// What lies off the picture was never read.
			var on []string
			for _, line := range strings.Split(string(read), "\n") {
				if !strings.Contains(line, "Quote it with any claim") {
					on = append(on, line)
				}
			}
			read = []byte(strings.Join(on, "\n"))
		}
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Contents %d 0 R /Resources << /XObject << /Im %d 0 R >> /Font << /F1 3 0 R >> >> >>", width, pageH, page+1, page+2),
			stream("", append(fmt.Appendf(nil, "q %d 0 0 %d 0 0 cm /Im Do Q\n", width, pageH), read...)),
			stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter /DCTDecode",
				size.Width, size.Height, space), pic))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages))
	return buildPDF(objs, "")
}

// secondScan is one paper that is here twice.
type secondScan struct {
	slug, title, sender, kind, date string
	g                               guarantee
	// newSigned and the like are what each scan carries.
	newSigned, newStamped, oldSigned, oldStamped bool
	// The old scan is cut where it lies too low.
	cut bool
	// realNumber is the new scan's amount where it differs by a digit.
	realNumber string
	// sure: under -keeps the AI is certain that the two are one paper.
	sure bool
	// down: the AI gives no answer about the two.
	down bool
	// filedBoth: both were here before there was a check.
	filedBoth bool
	// oldCol is the old scan's collection, as householdPapers counts them.
	oldCol int
	// old is the day the old one came, and since that of the new one where both
	// were here before.
	old, since time.Time
	pages      bool // the driving lessons, of several pages
}

func windows(slug, what, number, amount, fitted, until, date string) secondScan {
	return secondScan{slug: slug, title: what + " guarantee", sender: "Example Windows", kind: "Certificate",
		g:         guarantee{what, number, amount, fitted, until, ""},
		date:      date,
		newSigned: true, newStamped: true, oldSigned: true, oldStamped: true, cut: true,
		old: time.Date(2024, 3, 16, 12, 0, 0, 0, time.Local)}
}

// secondScans are the pairs, in the order they come in: the last is on top of
// the pile.
func secondScans() []secondScan {
	june := time.Date(2025, 6, 3, 12, 0, 0, 0, time.Local)

	archived := windows("gutter", "Gutters", "EW-1212-3434", "£615.00", "14 June 2023", "14 June 2033", "2023-06-15")
	archived.title, archived.filedBoth, archived.since = "Gutter guarantee", true, june
	lesson := secondScan{slug: "lessons", title: "Driving lessons agreement", sender: "Example School of Motoring", kind: "Contract",
		date: "2025-06-01", newSigned: true, oldSigned: true, old: june, pages: true}
	hidden := windows("roof", "Roof light", "EW-5656-7878", "£5,330.00", "27 September 2023", "27 September 2033", "2023-09-28")
	hidden.oldCol = 2 // Medical, which Sam and Robin do not see
	digit := windows("skylight", "Skylight", "EW-8888-9999", "£2,150.00", "9 May 2023", "9 May 2033", "2023-05-10")
	digit.realNumber, digit.cut = "£2,180.00", false
	none := windows("porch", "Porch", "EW-6666-7777", "£940.00", "8 April 2023", "8 April 2033", "2023-04-09")
	none.down = true
	both := windows("conservatory", "Conservatory", "EW-4444-5555", "£7,915.00", "21 January 2024", "21 January 2034", "2024-01-22")
	both.newSigned, both.oldStamped, both.cut = false, false, false
	signed := windows("back-door", "Back door", "EW-2222-3333", "£1,260.00", "5 February 2024", "5 February 2034", "2024-02-06")
	signed.newSigned = false
	usual := windows("window", "Window", "EW-0000-1111", "£3,480.00", "11 March 2024", "11 March 2034", "2024-03-12")

	usual.sure = fake.keeps

	all := []secondScan{archived, lesson, hidden, digit, none, both, signed, usual}
	for i := range all {
		if d, err := time.Parse(time.DateOnly, all[i].date); err == nil {
			all[i].g.date = d.Format("2 January 2006")
		}
	}
	return all
}

// files are the names the new and the old scan come in under.
func (s secondScan) files() (newFile, oldFile string) {
	return s.slug + "-scan.pdf", s.slug + "-first-scan.pdf"
}

// width is that of the pair's pages in points, its own, by which the fake AI
// knows the two scans apart from all others.
func width(i int) int { return pageW + 1 + i }

// addCopyPapers makes the fake AI know how to file the scans.
func addCopyPapers() {
	for _, s := range secondScans() {
		newFile, oldFile := s.files()
		for _, file := range []string{newFile, oldFile} {
			householdPapers = append(householdPapers, kept{file: file, answer: filing(s.title, s.date, s.sender, s.kind, []string{"Alex"}, "")})
		}
	}
}

// copyLife adds the second scans; a.Run must be running.
func (l *library) copyLife(ctx context.Context, ids map[string]int64) {
	addCopyPapers()
	add := l.adder(ctx, ids["alex"])
	came := func(id int64, at time.Time) {
		_, err := l.a.DB.W.ExecContext(ctx, `UPDATE documents SET created_at = ? WHERE id = ?`, at.Unix(), id)
		must(err)
	}
	exec := func(query string, args ...any) {
		_, err := l.a.DB.W.ExecContext(ctx, query, args...)
		must(err)
	}
	for i, s := range secondScans() {
		newFile, oldFile := s.files()
		var newer, older []*canvas
		if s.pages {
			newer, older = []*canvas{lessons(1), lessons(2), nil}, []*canvas{lessons(1), lessons(2)}
		} else {
			g := s.g
			if s.realNumber != "" {
				g.amount = s.realNumber
			}
			newer, older = []*canvas{g.page(s.newSigned, s.newStamped)}, []*canvas{s.g.page(s.oldSigned, s.oldStamped)}
		}
		data := l.scanned(ctx, older, true, s.cut, width(i))
		if s.sure {
			// To be added again once Archive has dropped it.
			must(os.WriteFile(filepath.Join(l.render.dir, "samples", oldFile), data, 0o600))
		}
		first := add(data, oldFile, l.cols[s.oldCol])
		l.wait(ctx, 2*time.Minute)
		came(first, s.old)
		if s.filedBoth {
			// The second is filed with nothing to be compared with, and then both
			// are put before the check, as papers from before it are.
			exec(`DELETE FROM copy_prints WHERE document_id = ?`, first)
		}
		second := add(l.scanned(ctx, newer, false, false, width(i)), newFile, l.cols[0])
		l.wait(ctx, 2*time.Minute)
		if s.filedBoth {
			came(second, s.since)
			exec(`DELETE FROM copy_prints WHERE document_id = ?`, second)
			exec(`INSERT INTO copy_check_due (document_id) VALUES (?), (?)`, first, second)
			l.a.Copies.Upgrade(ctx)
			l.a.Copies.Wake()
		}
		state := "open"
		if s.sure {
			state = "answered"
		}
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
			var found int
			must(l.a.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM copy_pairs WHERE state = ? AND new_id = ? AND old_id = ?`, state, second, first).Scan(&found))
			if found == 1 {
				break
			}
			if time.Now().After(deadline) {
				must(fmt.Errorf("the pair of %s is not %s", newFile, state))
			}
		}
		log.Printf("second scan %s: %d over %d", s.slug, second, first)
	}
}

// copyLook answers the question about two scans, and reports false for any other
// request. An empty answer is one that says nothing, as from an AI that is down.
func copyLook(pics []string, raw []byte) (map[string]any, bool) {
	if len(pics) == 0 || !bytes.Contains(raw, []byte("same_document")) {
		return nil, false
	}
	first, err := base64.StdEncoding.DecodeString(pics[0])
	if err != nil {
		return nil, false
	}
	size, err := jpeg.DecodeConfig(bytes.NewReader(first))
	if err != nil {
		return map[string]any{}, true
	}
	for i, s := range secondScans() {
		// The picture is 1200 high, as wide as the page is to its height.
		if int(math.Round(1200*float64(width(i))/pageH)) == size.Width && !s.down {
			return s.look(), true
		}
	}
	return map[string]any{}, true
}

// box is a place on a page of pageW by pageH points, in its fractions.
func box(x, y, w, h float64) map[string]any {
	return map[string]any{"x": x / pageW, "y": y / pageH, "w": w / pageW, "h": h / pageH}
}

func (s secondScan) look() map[string]any {
	seen := func(signed, stamped, cut bool) map[string]any {
		c := "no"
		if cut {
			c = "last_line"
		}
		return map[string]any{"signed": signed, "stamped": stamped, "handwritten": !s.pages, "cut": c}
	}
	lower := 0.0
	if s.cut {
		lower = slip * pageH
	}
	differences := []any{}
	// Where a thing is on the new scan, and on the old one.
	differ := func(what string, inNew bool, x, y, w, h float64) {
		onNew, onOld := box(x, y, w, h), box(x, y+lower, w, h)
		in, present, missing := "second", onOld, onNew
		if inNew {
			in, present, missing = "first", onNew, onOld
		}
		differences = append(differences, map[string]any{"what": what, "in": in,
			"page_present": 1, "box_present": present, "page_missing": 1, "box_missing": missing})
	}
	if s.newSigned != s.oldSigned {
		differ("signature", s.newSigned, 46, 470, 150, 27)
	}
	if s.newStamped != s.oldStamped {
		differ("stamp", s.newStamped, 461, 439, 78, 78)
	}
	if s.cut {
		// The last place on the old page: what was there is off it.
		differences = append(differences, map[string]any{"what": "last_line", "in": "first",
			"page_present": 1, "box_present": box(40, 791, 260, 13), "page_missing": 1, "box_missing": box(40, 828, 260, 13)})
	}
	numbers := []any{}
	if s.realNumber != "" {
		numbers = append(numbers, "unsure")
	}
	return map[string]any{"same_document": true, "certainly_same": s.sure, "first": seen(s.newSigned, s.newStamped, false), "second": seen(s.oldSigned, s.oldStamped, s.cut),
		"sharper": "first", "better": "first", "numbers": numbers, "differences": differences}
}
