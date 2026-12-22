package pdf

import (
	"context"
	"fmt"
	"strings"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
)

// deviceSide is the size of the square a found text is placed on, which gives
// its place in fractions of the page as rendered, rotation included.
const deviceSide = 10000

// Find returns where the first occurrence of text stands on page n (1-based),
// in fractions of the page from its top left, ignoring case. ok is false when
// the text layer does not hold it, as on a scan.
func (d *Doc) Find(ctx context.Context, n int, text string) (x, y, w, h float64, ok bool, err error) {
	err = d.use(ctx, n, func(p pdfium.Pdfium, pg requests.Page) error {
		tp, err := p.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: pg})
		if err != nil {
			return fmt.Errorf("pdf: text page: %w", err)
		}
		defer func() { _, _ = p.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage}) }()
		// PDFium matches a space against a line break, but not a line break itself.
		search, err := p.FPDFText_FindStart(&requests.FPDFText_FindStart{TextPage: tp.TextPage, Find: strings.Join(strings.Fields(text), " ")})
		if err != nil {
			return fmt.Errorf("pdf: find: %w", err)
		}
		defer func() { _, _ = p.FPDFText_FindClose(&requests.FPDFText_FindClose{Search: search.Search}) }()
		next, err := p.FPDFText_FindNext(&requests.FPDFText_FindNext{Search: search.Search})
		if err != nil || !next.GotMatch {
			return err
		}
		at, err := p.FPDFText_GetSchResultIndex(&requests.FPDFText_GetSchResultIndex{Search: search.Search})
		if err != nil {
			return err
		}
		length, err := p.FPDFText_GetSchCount(&requests.FPDFText_GetSchCount{Search: search.Search})
		if err != nil {
			return err
		}
		rects, err := p.FPDFText_CountRects(&requests.FPDFText_CountRects{TextPage: tp.TextPage, StartIndex: at.Index, Count: length.Count})
		if err != nil || rects.Count < 1 {
			return err
		}
		// The first line of it: a value broken over two is marked where it starts.
		r, err := p.FPDFText_GetRect(&requests.FPDFText_GetRect{TextPage: tp.TextPage, Index: 0})
		if err != nil {
			return err
		}
		var at0, at1 [2]int
		for _, c := range []struct {
			x, y float64
			to   *[2]int
		}{{r.Left, r.Top, &at0}, {r.Right, r.Bottom, &at1}} {
			to, err := p.FPDF_PageToDevice(&requests.FPDF_PageToDevice{Page: pg, SizeX: deviceSide, SizeY: deviceSide, PageX: c.x, PageY: c.y})
			if err != nil {
				return err
			}
			*c.to = [2]int{to.DeviceX, to.DeviceY}
		}
		x = float64(min(at0[0], at1[0])) / deviceSide
		y = float64(min(at0[1], at1[1])) / deviceSide
		w = float64(max(at0[0], at1[0]))/deviceSide - x
		h = float64(max(at0[1], at1[1]))/deviceSide - y
		ok = true
		return nil
	})
	return x, y, w, h, ok, err
}
