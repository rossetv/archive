package pdf

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"

	"github.com/rossetv/archive/internal/limits"
)

// annot is an annotation on notedPDF's page. Its appearance, if it has one,
// draws in a box of its own rectangle's size with the font F1.
type annot struct {
	dict, appearance string
	x, y, w, h       int
	// states are the named appearances of a box, in place of appearance.
	states map[string]string
}

// freeText is a note typed onto the page.
func freeText(text string, x, y int) annot {
	return annot{"/Subtype /FreeText /Contents (" + text + ")", "BT /F1 18 Tf 2 5 Td (" + text + ") Tj ET", x, y, 200, 24, nil}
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
	// tree is more entries of the page tree; bare leaves the page's size to it.
	tree string
	bare bool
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
		var forms []string
		if a.appearance != "" {
			ap = fmt.Sprintf("/AP << /N %d 0 R >>", id+1)
			forms = []string{a.appearance}
		}
		if a.states != nil {
			ap = "/AP << /N <<"
			for _, name := range slices.Sorted(maps.Keys(a.states)) {
				forms = append(forms, a.states[name])
				ap += fmt.Sprintf(" /%s %d 0 R", name, id+len(forms))
			}
			ap += " >> >>"
		}
		objs = append(objs, fmt.Sprintf("<< /Type /Annot /Rect [%d %d %d %d] %s %s >>", a.x, a.y, a.x+a.w, a.y+a.h, a.dict, ap))
		for _, f := range forms {
			objs = append(objs, stream(fmt.Sprintf("/Type /XObject /Subtype /Form /BBox [0 0 %d %d] %s", a.w, a.h, cmp.Or(n.form, res)), f))
		}
	}
	catalog, page, tree := n.catalog, res, ""
	if strings.Contains(catalog, "%s") {
		catalog = fmt.Sprintf(catalog, refs)
	}
	if n.inherit {
		page, tree = "", res
	}
	media := "/MediaBox [0 0 612 792]"
	if n.bare {
		media = ""
	}
	return build(append([]string{
		"<< /Type /Catalog /Pages 2 0 R " + catalog + " >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 " + tree + " " + n.tree + " >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R %s /Contents 5 0 R /Annots [%s] %s %s >>", media, refs, page, n.page),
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

func added(t *testing.T, d *Doc) bool {
	t.Helper()
	text, err := d.PageText(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return text.Added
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

func TestWhatIsAddedToAPageIsDrawnReadAndFound(t *testing.T) {
	e := newEngine(t, time.Minute)
	for name, n := range map[string]struct {
		catalog string
		a       annot
		text    string // that it adds to the page
	}{
		"typed note": {"", freeText("12 March 2025", 300, 400), "12 March 2025"},
		"stamp": {"", annot{"/Subtype /Stamp", "BT /F1 18 Tf 2 5 Td (PAID IN FULL) Tj ET", 300, 400, 200, 24, nil},
			"PAID IN FULL"},
		"filled field": {"/AcroForm << /Fields [%s] >>",
			annot{"/Subtype /Widget /FT /Tx /T (name) /V (Jane Example)", "BT /F1 18 Tf 2 5 Td (Jane Example) Tj ET", 300, 400, 200, 24, nil},
			"Jane Example"},
		"filled field without appearance": {"/AcroForm << /Fields [%s] /NeedAppearances true /DR << /Font << /Helv 3 0 R >> >> /DA (/Helv 18 Tf 0 g) >>",
			annot{"/Subtype /Widget /FT /Tx /T (name) /V (Jane Example) /DA (/Helv 18 Tf 0 g)", "", 300, 400, 200, 24, nil},
			"Jane Example"},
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
			if !added(t, d) {
				t.Error("not told as added")
			}
			if own, err := d.OwnText(context.Background(), 1); err != nil || own.Kept != "Water bill" || own.Added {
				t.Errorf("own text = %+v, %v", own, err)
			}
			if n.text != "" {
				x, _, _, _, ok, err := d.Find(context.Background(), 1, n.text)
				if err != nil || !ok || x < 0.45 {
					t.Errorf("find = %v at %v, %v", ok, x, err)
				}
			}
		})
	}
}

// A highlight or a comment's icon puts no words on the page, so the text of the
// file stays the better reading. A line struck out changes what is meant.
func TestOnlyAMarkThatChangesWhatIsSaidCountsAsAdded(t *testing.T) {
	e := newEngine(t, time.Minute)
	for kind, want := range map[string]bool{"Highlight": false, "Underline": false, "Squiggly": false, "Text": false, "StrikeOut": true} {
		t.Run(kind, func(t *testing.T) {
			d := open(t, e, notedPDF(noted{content: line}, annot{"/Subtype /" + kind, "0 0 100 2 re f", 300, 400, 100, 24, nil}))
			if !inked(picture(t, d), 300, 400, 100, 24) {
				t.Error("not drawn")
			}
			if got := added(t, d); got != want {
				t.Errorf("added = %v", got)
			}
		})
	}
}

func TestWhatAReaderDoesNotShowStaysUnshown(t *testing.T) {
	const box = "q 2 w 1 1 198 22 re S Q BT /F1 18 Tf 2 5 Td (unseen) Tj ET"
	e := newEngine(t, time.Minute)
	for name, a := range map[string]annot{
		"link":              {"/Subtype /Link /Border [0 0 2] /C [1 0 0]", box, 300, 400, 200, 24, nil},
		"popup":             {"/Subtype /Popup /Open true", box, 300, 400, 200, 24, nil},
		"hidden note":       {"/Subtype /FreeText /F 2", box, 300, 400, 200, 24, nil},
		"note not for view": {"/Subtype /FreeText /F 36", box, 300, 400, 200, 24, nil},
		"empty appearance":  {"/Subtype /Widget /FT /Sig /T (s)", "% DSBlank", 300, 400, 200, 24, nil},
	} {
		t.Run(name, func(t *testing.T) {
			d := open(t, e, notedPDF(noted{content: line}, a))
			if inked(picture(t, d), a.x, a.y, a.w, a.h) {
				t.Error("drawn")
			}
			if text := pageText(t, d); text != "Water bill" {
				t.Errorf("text = %q", text)
			}
			if added(t, d) {
				t.Error("told as added")
			}
		})
	}
}

func TestAPageWithoutNotesIsAsItWas(t *testing.T) {
	d := open(t, newEngine(t, time.Minute), textPDF("Water bill"))
	if got := pageText(t, d); got != "Water bill" {
		t.Errorf("text = %q", got)
	}
}

func TestAFormCountsAsAddedOnlyWhereItIsFilledIn(t *testing.T) {
	const shows = "BT /F1 18 Tf 2 5 Td (x) Tj ET"
	const acro, xfa = "/AcroForm << /Fields [%s] >>", "/AcroForm << /Fields [%s] /XFA [] >>"
	e := newEngine(t, time.Minute)
	for name, c := range map[string]struct {
		catalog, dict, appearance string
		want                      bool
	}{
		"empty text field":            {acro, "/Subtype /Widget /FT /Tx /T (a) /V ()", shows, false},
		"unfilled choice":             {acro, "/Subtype /Widget /FT /Ch /T (a)", shows, false},
		"chosen":                      {acro, "/Subtype /Widget /FT /Ch /T (a) /V (Yearly) /Opt [(Yearly)]", shows, true},
		"push button":                 {acro, "/Subtype /Widget /FT /Btn /Ff 65536 /T (a)", shows, false},
		"filled XFA form":             {xfa, "/Subtype /Widget /FT /Tx /T (a) /V (Jane Example)", shows, true},
		"empty XFA form":              {xfa, "/Subtype /Widget /FT /Tx /T (a)", shows, false},
		"note that has no appearance": {"", "/Subtype /FreeText /Contents (unseen)", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			d := open(t, e, notedPDF(noted{content: line, catalog: c.catalog}, annot{dict: c.dict, appearance: c.appearance, x: 300, y: 400, w: 200, h: 24}))
			if got := added(t, d); got != c.want {
				t.Errorf("added = %v", got)
			}
		})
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
				annot{"/Subtype /Highlight", "/G gs 1 1 0 rg 0 0 100 24 re f", 50, 700, 100, 24, nil})))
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
	a := annot{"/Subtype /Stamp", "q 612 0 0 792 0 0 cm BI /W 1 /H 1 /CS /G /BPC 8 ID \x80 EI Q", 0, 0, 612, 792, nil}
	d := open(t, newEngine(t, time.Minute), notedPDF(noted{}, a))
	got, err := d.HasImage(context.Background(), 1)
	if err != nil || !got {
		t.Errorf("has image = %v, %v", got, err)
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

// PDFium's flatten reads only the page's own boxes.
func TestANoteLeavesThePageItsSize(t *testing.T) {
	e := newEngine(t, time.Minute)
	const a4 = "/MediaBox [0 0 595 842]"
	for name, n := range map[string]noted{
		"inherited A4":          {tree: a4, bare: true},
		"inherited landscape":   {tree: "/MediaBox [0 0 842 595]", bare: true},
		"inherited and rotated": {tree: a4, bare: true, page: "/Rotate 270"},
		"inherited crop box":    {tree: "/CropBox [0 300 400 792]"},
		"crop box beyond":       {page: "/CropBox [-50 -50 700 850]"},
	} {
		t.Run(name, func(t *testing.T) {
			n.content = "BT /F1 18 Tf 50 400 Td (Water bill) Tj ET"
			shown := annot{dict: "/Subtype /Square", appearance: "q Q", x: 100, y: 450, w: 50, h: 50}
			with, without := picture(t, open(t, e, notedPDF(n, shown))), picture(t, open(t, e, notedPDF(n)))
			if with.Bounds() != without.Bounds() {
				t.Fatalf("size %v, without the note %v", with.Bounds(), without.Bounds())
			}
			if !reflect.DeepEqual(with, without) {
				t.Error("the picture changed")
			}
		})
	}
}

func TestABoxIsDrawnInTheStateItStandsIn(t *testing.T) {
	const tick, blank = "0 0 24 24 re f", "% nothing"
	e := newEngine(t, time.Minute)
	for name, c := range map[string]struct {
		dict   string
		states map[string]string
		ticked bool
	}{
		"off":                     {"/V /Off", map[string]string{"Yes": tick}, false},
		"no value":                {"", map[string]string{"Yes": tick}, false},
		"off, ticked state first": {"/V /Off", map[string]string{"1": tick, "Off": "0 0 1 1 re f"}, false},
		"ticked":                  {"/V /Yes /AS /Yes", map[string]string{"Yes": tick, "Off": blank}, true},
		"ticked, state unsaid":    {"/V /Yes", map[string]string{"Yes": tick, "Off": blank}, true},
	} {
		t.Run(name, func(t *testing.T) {
			box := annot{dict: "/Subtype /Widget /FT /Btn /T (agree) " + c.dict, states: c.states, x: 300, y: 400, w: 24, h: 24}
			// A merge or a split can leave the boxes and lose the form that lists them.
			for _, catalog := range []string{"/AcroForm << /Fields [%s] >>", ""} {
				d := open(t, e, notedPDF(noted{content: line, catalog: catalog}, box))
				if got := inked(picture(t, d), 306, 406, 12, 12); got != c.ticked {
					t.Errorf("form %q: ticked = %v", catalog, got)
				}
				if got := added(t, d); got != c.ticked {
					t.Errorf("form %q: added = %v", catalog, got)
				}
			}
		})
	}
}

// Flattening parses the page a second time, which a very dense page does not
// survive.
func TestAPageWithNothingToShowIsNotFlattened(t *testing.T) {
	w := worker{open: os.Open}
	if err := w.start(New().cacheDir); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(write(t, notedPDF(noted{content: line},
		annot{dict: "/Subtype /Link", x: 300, y: 400, w: 200, h: 24},
		annot{dict: "/Subtype /FreeText /F 2", x: 300, y: 500, w: 200, h: 24})))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	doc, err := w.load(&source{File: f}, "")
	if err != nil {
		t.Fatal(err)
	}
	pg := requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: 0}}
	if _, err := addNotes(w.inst, pg); err != nil {
		t.Fatal(err)
	}
	left, err := w.inst.FPDFPage_GetAnnotCount(&requests.FPDFPage_GetAnnotCount{Page: pg})
	if err != nil || left.Count != 2 {
		t.Errorf("annotations left = %v, %v; flattening takes them off the page", left, err)
	}
}

// trapping counts the calls of the two steps it makes trap.
type trapping struct {
	pdfium.Pdfium
	flatten, draw   error
	flattens, draws int
}

//nolint:revive // the interface it stands in for fixes the name
func (p *trapping) FPDFPage_Flatten(r *requests.FPDFPage_Flatten) (*responses.FPDFPage_Flatten, error) {
	p.flattens++
	if p.flatten != nil {
		return nil, p.flatten
	}
	return p.Pdfium.FPDFPage_Flatten(r)
}

func (p *trapping) RenderPageInPixels(r *requests.RenderPageInPixels) (*responses.RenderPageInPixels, error) {
	p.draws++
	if p.draw != nil {
		return nil, p.draw
	}
	return p.Pdfium.RenderPageInPixels(r)
}

// trappingEngine does pdfium's work in this process, through inst.
func trappingEngine(t *testing.T, inst *trapping) *Engine {
	t.Helper()
	w := &worker{open: os.Open}
	if err := w.start(New().cacheDir); err != nil {
		t.Fatal(err)
	}
	inst.Pdfium, w.inst = w.inst, inst
	e := newEngine(t, time.Minute)
	e.start = func(string) (*child, error) {
		return fakeChild(func(q request) (answer, bool) {
			a, err := w.do(q)
			if err != nil {
				a = answer{}
				a.setErr(err)
			}
			return a, true
		}), nil
	}
	e.slow.Store(true) // no spares: they would share the one instance
	return e
}

func TestAPageWhoseNotesTrapTheEngineIsReadWithoutThem(t *testing.T) {
	ctx := context.Background()
	inst := &trapping{flatten: errTrap}
	d := open(t, trappingEngine(t, inst), notedPDF(noted{content: line}, freeText("added", 300, 400)))
	if got := pageText(t, d); got != "Water bill" {
		t.Errorf("text = %q", got)
	}
	picture(t, d)
	if _, _, _, _, ok, err := d.Find(ctx, 1, "Water bill"); err != nil || !ok {
		t.Errorf("find = %v, %v", ok, err)
	}
	if inst.flattens != 1 {
		t.Errorf("flattened %d times", inst.flattens)
	}
}

func TestATrapElsewhereIsNotAskedAgain(t *testing.T) {
	inst := &trapping{draw: errTrap}
	d := open(t, trappingEngine(t, inst), notedPDF(noted{content: line}, freeText("added", 300, 400)))
	if _, _, _, err := d.RenderPage(context.Background(), 1); !errors.Is(err, ErrFailed) {
		t.Errorf("err = %v", err)
	}
	if inst.draws != 1 {
		t.Errorf("drawn %d times", inst.draws)
	}
}

// A trap that was long in coming must not rest the page it is then read from.
func TestASlowTrapInTheNotesStillLetsThePageBeRead(t *testing.T) {
	path := write(t, textPDF("hello"))
	synctest.Test(t, func(t *testing.T) {
		e := New()
		defer func() { _ = e.Close() }()
		e.start = func(string) (*child, error) {
			return fakeChild(func(q request) (a answer, ok bool) {
				a = answer{Pages: 1, Text: Text{Kept: "hello"}}
				if q.Op == opText && !q.Plain {
					time.Sleep(limits.PdfiumCallTime - time.Second)
					a.setErr(errNotes)
				}
				return a, true
			}), nil
		}
		d, err := e.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := d.PageText(t.Context(), 1); err != nil || got.Kept != "hello" {
			t.Errorf("text = %q, %v", got.Kept, err)
		}
	})
}
