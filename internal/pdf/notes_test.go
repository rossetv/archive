package pdf

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"testing"
	"time"
)

// annot is an annotation on notedPDF's page. Its appearance, if it has one,
// draws in a box of its own rectangle's size with the font F1.
type annot struct {
	dict, appearance string
	x, y, w, h       int
}

// freeText is a note typed onto the page.
func freeText(text string, x, y int) annot {
	return annot{"/Subtype /FreeText /Contents (" + text + ")", "BT /F1 18 Tf 2 5 Td (" + text + ") Tj ET", x, y, 200, 24}
}

// noted is what notedPDF makes its file from.
type noted struct {
	content string // of the page
	page    string // more entries of the page's dictionary
	catalog string // more entries of the catalog; %s stands for the annotations
	// form is more entries of each appearance's dictionary.
	form string
	// inherit leaves the page's resources to the page tree.
	inherit bool
}

// notedPDF is one 612x792 page with annotations.
func notedPDF(n noted, annots ...annot) []byte {
	const res = "/Resources << /Font << /F1 3 0 R >> >>"
	refs := ""
	var objs []string
	for _, a := range annots {
		id := 6 + len(objs)
		refs += fmt.Sprintf("%d 0 R ", id)
		ap := ""
		if a.appearance != "" {
			ap = fmt.Sprintf("/AP << /N %d 0 R >>", id+1)
		}
		objs = append(objs, fmt.Sprintf("<< /Type /Annot /Rect [%d %d %d %d] %s %s >>", a.x, a.y, a.x+a.w, a.y+a.h, a.dict, ap))
		if a.appearance != "" {
			objs = append(objs, stream(fmt.Sprintf("/Type /XObject /Subtype /Form /BBox [0 0 %d %d] %s", a.w, a.h, cmp.Or(n.form, res)), a.appearance))
		}
	}
	catalog, page, tree := n.catalog, res, ""
	if strings.Contains(catalog, "%s") {
		catalog = fmt.Sprintf(catalog, refs)
	}
	if n.inherit {
		page, tree = "", res
	}
	return build(append([]string{
		"<< /Type /Catalog /Pages 2 0 R " + catalog + " >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 " + tree + " >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 5 0 R /Annots [%s] %s %s >>", refs, page, n.page),
		stream("", n.content),
	}, objs...), "")
}

const line = "BT /F1 18 Tf 50 700 Td (Water bill) Tj ET"

func open(t *testing.T, e *Engine, data []byte) *Doc {
	t.Helper()
	d, err := e.Open(context.Background(), write(t, data))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	return d
}

func pageText(t *testing.T, d *Doc) string {
	t.Helper()
	text, err := d.PageText(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return text.Kept
}

func picture(t *testing.T, d *Doc) image.Image {
	t.Helper()
	data, _, _, err := d.RenderPage(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// inked reports whether anything but white is drawn in the rectangle, given in
// the points of a 612x792 page.
func inked(img image.Image, x, y, w, h int) bool {
	b := img.Bounds()
	for px := x * b.Dx() / 612; px < (x+w)*b.Dx()/612; px++ {
		for py := (792 - y - h) * b.Dy() / 792; py < (792-y)*b.Dy()/792; py++ {
			r, g, bl, _ := img.At(px, py).RGBA()
			if min(r, g, bl) < 0xc000 {
				return true
			}
		}
	}
	return false
}

func reportsNotes(t *testing.T, d *Doc) bool {
	t.Helper()
	got, err := d.HasNotes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestWhatIsAddedToAPageIsDrawnReadAndFound(t *testing.T) {
	e := newEngine(t, time.Minute)
	for name, n := range map[string]struct {
		catalog string
		a       annot
		text    string // that it adds to the page
	}{
		"typed note": {"", freeText("12 March 2025", 300, 400), "12 March 2025"},
		"stamp": {"", annot{"/Subtype /Stamp", "BT /F1 18 Tf 2 5 Td (PAID IN FULL) Tj ET", 300, 400, 200, 24},
			"PAID IN FULL"},
		"filled field": {"/AcroForm << /Fields [%s] >>",
			annot{"/Subtype /Widget /FT /Tx /T (name) /V (Jane Example)", "BT /F1 18 Tf 2 5 Td (Jane Example) Tj ET", 300, 400, 200, 24},
			"Jane Example"},
		"filled field without appearance": {"/AcroForm << /Fields [%s] /NeedAppearances true /DR << /Font << /Helv 3 0 R >> >> /DA (/Helv 18 Tf 0 g) >>",
			annot{"/Subtype /Widget /FT /Tx /T (name) /V (Jane Example) /DA (/Helv 18 Tf 0 g)", "", 300, 400, 200, 24},
			"Jane Example"},
		"highlight over text": {"", annot{"/Subtype /Highlight", "1 1 0 rg 0 0 100 24 re f", 300, 400, 100, 24}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := open(t, e, notedPDF(noted{content: line, catalog: n.catalog}, n.a))
			if !inked(picture(t, d), n.a.x, n.a.y, n.a.w, n.a.h) {
				t.Error("not drawn")
			}
			text := pageText(t, d)
			if !strings.Contains(text, "Water bill") || !strings.Contains(text, n.text) {
				t.Errorf("text = %q", text)
			}
			if n.text != "" {
				x, _, _, _, ok, err := d.Find(context.Background(), 1, n.text)
				if err != nil || !ok || x < 0.45 {
					t.Errorf("find = %v at %v, %v", ok, x, err)
				}
			}
			if !reportsNotes(t, d) {
				t.Error("no notes reported")
			}
		})
	}
}

func TestWhatAReaderDoesNotShowStaysUnshown(t *testing.T) {
	const box = "q 2 w 1 1 198 22 re S Q BT /F1 18 Tf 2 5 Td (unseen) Tj ET"
	e := newEngine(t, time.Minute)
	for name, a := range map[string]annot{
		"link":              {"/Subtype /Link /Border [0 0 2] /C [1 0 0]", box, 300, 400, 200, 24},
		"popup":             {"/Subtype /Popup /Open true", box, 300, 400, 200, 24},
		"hidden note":       {"/Subtype /FreeText /F 2", box, 300, 400, 200, 24},
		"note not for view": {"/Subtype /FreeText /F 36", box, 300, 400, 200, 24},
		"empty appearance":  {"/Subtype /Widget /FT /Sig /T (s)", "% DSBlank", 300, 400, 200, 24},
	} {
		t.Run(name, func(t *testing.T) {
			d := open(t, e, notedPDF(noted{content: line}, a))
			if inked(picture(t, d), a.x, a.y, a.w, a.h) {
				t.Error("drawn")
			}
			if text := pageText(t, d); text != "Water bill" {
				t.Errorf("text = %q", text)
			}
			if reportsNotes(t, d) {
				t.Error("notes reported")
			}
		})
	}
}

func TestAPageWithoutNotesIsAsItWas(t *testing.T) {
	d := open(t, newEngine(t, time.Minute), textPDF("Water bill"))
	if got := pageText(t, d); got != "Water bill" || reportsNotes(t, d) {
		t.Errorf("text = %q, notes = %v", got, reportsNotes(t, d))
	}
}

// The renderer paints a page that has transparency on a clear ground.
func TestASeeThroughHighlightLeavesThePaperWhite(t *testing.T) {
	e := newEngine(t, time.Minute)
	const gs = "/Resources << /ExtGState << /G << /ca 0.5 /BM /Multiply >> >> >>"
	for name, form := range map[string]string{
		"see-through":      gs,
		"in its own group": gs + " /Group << /S /Transparency >>",
	} {
		t.Run(name, func(t *testing.T) {
			img := picture(t, open(t, e, notedPDF(noted{content: line, form: form},
				annot{"/Subtype /Highlight", "/G gs 1 1 0 rg 0 0 100 24 re f", 50, 700, 100, 24})))
			if inked(img, 300, 100, 100, 100) {
				t.Error("the empty paper is not white")
			}
			r, g, b, _ := img.At(img.Bounds().Dx()*140/612, img.Bounds().Dy()*80/792).RGBA()
			if min(r, g) < 0xc000 || b > 0xc000 {
				t.Errorf("the highlight is %x %x %x, not a light yellow", r, g, b)
			}
		})
	}
}

// PDFium's flatten is apt to lose what a page takes from its page tree, or to
// move a page's boxes.
func TestANoteLeavesTheRestOfThePageInPlace(t *testing.T) {
	e := newEngine(t, time.Minute)
	for name, n := range map[string]noted{
		"inherited resources": {content: line, inherit: true},
		"turned and cropped":  {content: line, page: "/Rotate 90 /CropBox [20 20 600 780]"},
	} {
		t.Run(name, func(t *testing.T) {
			with := open(t, e, notedPDF(n, freeText("note", 300, 400)))
			without := open(t, e, notedPDF(n))
			if got := pageText(t, with); !strings.Contains(got, "Water bill") || !strings.Contains(got, "note") {
				t.Errorf("text = %q", got)
			}
			at := func(d *Doc) [4]float64 {
				x, y, w, h, _, err := d.Find(context.Background(), 1, "Water bill")
				if err != nil {
					t.Fatal(err)
				}
				return [4]float64{x, y, w, h}
			}
			if a, b := at(with), at(without); a != b {
				t.Errorf("the printed line moved: %v, %v", a, b)
			}
			if a, b := picture(t, with).Bounds(), picture(t, without).Bounds(); a != b {
				t.Errorf("size %v, %v", a, b)
			}
		})
	}
}

func TestAStampedScanCountsAsAPicture(t *testing.T) {
	a := annot{"/Subtype /Stamp", "q 612 0 0 792 0 0 cm BI /W 1 /H 1 /CS /G /BPC 8 ID \x80 EI Q", 0, 0, 612, 792}
	d := open(t, newEngine(t, time.Minute), notedPDF(noted{}, a))
	got, err := d.HasImage(context.Background(), 1)
	if err != nil || !got {
		t.Errorf("has image = %v, %v", got, err)
	}
}

func TestNotesAreLookedForOnEveryPage(t *testing.T) {
	data := build([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Annots [5 0 R] >>",
		"<< /Type /Annot /Subtype /Square /Rect [10 10 90 90] /AP << /N 6 0 R >> >>",
		stream("/Type /XObject /Subtype /Form /BBox [0 0 80 80]", "0 0 80 80 re f"),
	}, "")
	if !reportsNotes(t, open(t, newEngine(t, time.Minute), data)) {
		t.Error("the note on page 2 was missed")
	}
}

func TestAHyphenAtTheEndOfALineIsKeptAndFound(t *testing.T) {
	d := open(t, newEngine(t, time.Minute), notedPDF(noted{content: "BT /F1 18 Tf 50 700 Td (Write to jane.doe-) Tj 0 -22 Td (smith@example.org today) Tj ET"}))
	if got := pageText(t, d); !strings.Contains(got, "jane.doe-") || strings.ContainsRune(got, 2) {
		t.Errorf("text = %q", got)
	}
	for _, value := range []string{"jane.doe-smith@example.org", "doe-smith"} {
		_, y, _, _, ok, err := d.Find(context.Background(), 1, value)
		if err != nil || !ok || y > 0.12 {
			t.Errorf("find %q = %v at %v, %v", value, ok, y, err)
		}
	}
}
