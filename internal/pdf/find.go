package pdf

import (
	"context"
	"fmt"
	"image"
	"strings"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"

	"github.com/rossetv/archive/internal/wholeword"
)

// deviceSide is the size of the square a found text is placed on, which gives
// its place in fractions of the page as rendered, rotation included.
const deviceSide = 10000

// Find returns where the first occurrence of text stands on page n (1-based),
// in fractions of the page from its top left, as wholeword finds it. A text that
// runs over two lines is placed on the first. ok is false when the text layer
// does not hold it whole, as on a scan.
func (d *Doc) Find(ctx context.Context, n int, text string) (x, y, w, h float64, ok bool, err error) {
	a, err := d.use(ctx, request{Op: opFind, Page: n, Find: text})
	return a.Box[0], a.Box[1], a.Box[2], a.Box[3], a.Found, err
}

func find(p pdfium.Pdfium, pg requests.Page, text string) (found [4]float64, ok bool, err error) {
	tp, err := p.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: pg})
	if err != nil {
		return found, false, fmt.Errorf("pdf: text page: %w", err)
	}
	defer func() { _, _ = p.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage}) }()
	at, length, ok, err := search(p, tp.TextPage, text)
	if err != nil || !ok {
		return found, false, err
	}
	rects, err := p.FPDFText_CountRects(&requests.FPDFText_CountRects{TextPage: tp.TextPage, StartIndex: at, Count: length})
	if err != nil || rects.Count < 1 {
		return found, false, err
	}
	// Each change of font starts a new rectangle, so those on the first line
	// are joined. They are compared as shown: a turned page turns its lines.
	var line image.Rectangle
	for i := range rects.Count {
		r, err := p.FPDFText_GetRect(&requests.FPDFText_GetRect{TextPage: tp.TextPage, Index: i})
		if err != nil {
			return found, false, err
		}
		var at [2]image.Point
		for k, c := range [2]struct{ x, y float64 }{{r.Left, r.Top}, {r.Right, r.Bottom}} {
			to, err := p.FPDF_PageToDevice(&requests.FPDF_PageToDevice{Page: pg, SizeX: deviceSide, SizeY: deviceSide, PageX: c.x, PageY: c.y})
			if err != nil {
				return found, false, err
			}
			at[k] = image.Pt(to.DeviceX, to.DeviceY)
		}
		part := image.Rectangle{Min: at[0], Max: at[1]}.Canon()
		if i == 0 {
			line = part
			continue
		}
		if 2*(min(line.Max.Y, part.Max.Y)-max(line.Min.Y, part.Min.Y)) <= min(line.Dy(), part.Dy()) {
			break
		}
		line = line.Union(part)
	}
	for i, v := range [4]int{line.Min.X, line.Min.Y, line.Dx(), line.Dy()} {
		found[i] = float64(v) / deviceSide
	}
	return found, true, nil
}

// search is the first place where text stands whole on a text page, as the index
// and number of its characters.
func search(p pdfium.Pdfium, tp references.FPDF_TEXTPAGE, text string) (at, length int, ok bool, err error) {
	count, err := p.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: tp})
	if err != nil {
		return 0, 0, false, fmt.Errorf("pdf: find: %w", err)
	}
	var page strings.Builder
	var chars []int // the index of the character each byte of page is of
	for i := range count.Count {
		c, err := p.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: tp, Index: i})
		if err != nil {
			return 0, 0, false, fmt.Errorf("pdf: find: %w", err)
		}
		n, _ := page.WriteRune(rune(c.Unicode)) //nolint:gosec // a code point, and a bad one reads as U+FFFD
		for range n {
			chars = append(chars, i)
		}
	}
	from, to, ok := wholeword.New(page.String()).Find(text)
	if !ok {
		return 0, 0, false, nil
	}
	return chars[from], chars[to-1] - chars[from] + 1, true, nil
}
