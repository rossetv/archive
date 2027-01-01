package copylook

import (
	"bytes"
	"cmp"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/samepaper"
)

const (
	longSide = 1200 // of a picture sent
	inkWidth = 200  // of a picture only measured
	maxShown = 4    // pages of one scan that are sent, where not every page is
	maxWhole = 20   // pages of each scan up to which two that could be one are sent whole
	maxInked = 40   // pages whose ink is compared

	a4LongInches = 297 / 25.4

	// A pixel is coloured when its channels lie this far apart, and a page when
	// this share of it is: a blue signature is far more, the tint of paper less.
	colourSpread = 48
	colourShare  = 0.0005

	inkBelowPaper = 30 // how much darker than the paper a pixel of ink is, at least
)

// opened is a scan that can be drawn.
type opened struct {
	l     Looker
	scan  Scan
	doc   *pdf.Doc // nil for a photo
	pages int
	sizes []pdf.Size
}

func (l Looker) open(ctx context.Context, s Scan) (*opened, error) {
	if s.Kind != "" {
		return &opened{l: l, scan: s, pages: 1}, nil
	}
	doc, err := l.PDF.Open(ctx, s.Path)
	if err != nil {
		return nil, err
	}
	sizes, err := doc.PageSizes(ctx)
	if err != nil {
		_ = doc.Close(ctx)
		return nil, err
	}
	return &opened{l: l, scan: s, doc: doc, pages: doc.Pages, sizes: sizes}, nil
}

func (o *opened) close(ctx context.Context) {
	if o.doc != nil {
		_ = o.doc.Close(ctx)
	}
}

// measure is what can be told of a scan from its file: its pages, how large the
// picture on each is where it is short enough to be shown whole, and how finely
// the first was scanned. assumed means that the DPI only supposes the picture to
// show an A4 sheet. What cannot be told is left 0.
func (o *opened) measure(ctx context.Context) (seen api.CopySeen, assumed bool) {
	seen.Pages = o.pages
	first := o.sheet(ctx, 1)
	seen.Pixels, seen.Typed = first.Pixels, first.Typed
	if o.pages <= maxWhole {
		for n := 2; n <= o.pages; n++ {
			seen.Later = append(seen.Later, o.sheet(ctx, n))
		}
	}
	if seen.Pixels == 0 {
		return seen, false
	}
	assumed = o.doc == nil
	if !assumed {
		if points := max(o.sizes[0].W, o.sizes[0].H); points > 0 {
			seen.DPI = int(math.Round(float64(seen.Pixels) * 72 / points))
			// A photo put in a PDF often gets a page of one point to the pixel.
			assumed = seen.DPI >= 71 && seen.DPI <= 73
		}
	}
	if assumed {
		seen.DPI = int(math.Round(float64(seen.Pixels) / a4LongInches))
	}
	return seen, assumed
}

// sheet is the long side of the picture on page n, or that it is no picture.
func (o *opened) sheet(ctx context.Context, n int) (s api.CopySheet) {
	var w, h int
	var err error
	if o.doc == nil {
		w, h, err = imaging.Dimensions(ctx, o.l.Heavy, o.scan.Path, o.scan.Kind)
	} else {
		var picture bool
		if picture, err = o.doc.HasImage(ctx, n); err == nil && !picture {
			s.Typed = true
			return s
		}
		if err == nil {
			w, h, err = o.doc.ImageSize(ctx, n)
		}
	}
	if err == nil {
		s.Pixels = max(w, h)
	}
	return s
}

// Measure is what Look measures of the two scans without asking the AI: Pages,
// DPI, Pixels, Typed and Later.
func (l Looker) Measure(ctx context.Context, newer, older Scan) (api.CopySeen, api.CopySeen, error) {
	var none api.CopySeen
	a, err := l.open(ctx, newer)
	if err != nil {
		return none, none, err
	}
	defer a.close(ctx)
	b, err := l.open(ctx, older)
	if err != nil {
		return none, none, err
	}
	defer b.close(ctx)
	x, _ := a.measure(ctx)
	y, _ := b.measure(ctx)
	return x, y, ctx.Err()
}

// draw is page n as a JPEG width wide, or for width 0 with a long side of
// longSide.
func (o *opened) draw(ctx context.Context, n, width int) ([]byte, error) {
	if o.doc == nil {
		return imaging.FitJPEG(ctx, o.l.Heavy, o.scan.Path, o.scan.Kind, longSide, 0)
	}
	if width == 0 {
		width = longSide
		if s := o.sizes[n-1]; s.H > s.W {
			width = max(1, int(math.Round(longSide*s.W/s.H)))
		}
	}
	return o.doc.ViewPageAt(ctx, n, width)
}

type sheet struct {
	page int
	jpeg []byte
}

// shown is the pages of one scan that are sent.
type shown struct {
	pages  int // of the scan
	sheets []sheet
}

func (s shown) page(n int) (sheet, bool) {
	for _, p := range s.sheets {
		if p.page == n {
			return p, true
		}
	}
	return sheet{}, false
}

func (s shown) jpegs() [][]byte {
	var out [][]byte
	for _, p := range s.sheets {
		out = append(out, p.jpeg)
	}
	return out
}

func (o *opened) pictures(ctx context.Context, pages []int) (shown, error) {
	s := shown{pages: o.pages}
	for _, n := range pages {
		data, err := o.draw(ctx, n, 0)
		if err != nil {
			return s, err
		}
		s.sheets = append(s.sheets, sheet{n, data})
	}
	return s, nil
}

// ShowsEveryPage says whether the AI is shown every page of two scans of so many
// pages, with digits numbers that differ. Only scans of one length with no such
// number can be kept without asking, so only they are worth a long look.
func ShowsEveryPage(newPages, oldPages, digits int) bool {
	return max(newPages, oldPages) <= maxShown || newPages == oldPages && digits == 0 && newPages <= maxWhole
}

func choosePages(ctx context.Context, a, b *opened, digits []samepaper.Digit) (pagesA, pagesB []int, err error) {
	if ShowsEveryPage(a.pages, b.pages, len(digits)) {
		return every(a.pages), every(b.pages), nil
	}
	ranked, err := byInk(ctx, a, b)
	if err != nil {
		return nil, nil, err
	}
	var ownA, ownB []int
	for _, d := range digits {
		ownA, ownB = append(ownA, d.PageA), append(ownB, d.PageB)
	}
	return choose(a.pages, ownA, ranked), choose(b.pages, ownB, ranked), nil
}

func every(n int) []int {
	pages := make([]int, n)
	for i := range pages {
		pages[i] = i + 1
	}
	return pages
}

// choose is maxShown pages of a scan of n to send, or all of a shorter one, in
// order: the first, the last, those with a differing number and then those
// ranked.
func choose(n int, numbered, ranked []int) []int {
	var out []int
	add := func(pages ...int) {
		for _, p := range pages {
			if len(out) < maxShown && p >= 1 && p <= n && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	add(1, n)
	add(numbered...)
	add(ranked...)
	slices.Sort(out)
	return out
}

// byInk is the first maxInked page numbers, those whose ink differs most between
// the two scans first. A page one scan lacks counts as blank.
func byInk(ctx context.Context, a, b *opened) ([]int, error) {
	last := min(maxInked, max(a.pages, b.pages))
	// One scan whole, then the other: the engine takes a process for each change
	// of file.
	x, err := a.ink(ctx, last)
	if err != nil {
		return nil, err
	}
	y, err := b.ink(ctx, last)
	if err != nil {
		return nil, err
	}
	var pages []int
	for n := 1; n <= last; n++ {
		pages = append(pages, n)
	}
	differs := func(n int) float64 { return math.Abs(x[n-1] - y[n-1]) }
	slices.SortStableFunc(pages, func(m, n int) int { return cmp.Compare(differs(n), differs(m)) })
	return pages, nil
}

// ink is the share of ink on each of the first last pages, 0 past the scan's end.
func (o *opened) ink(ctx context.Context, last int) ([]float64, error) {
	shares := make([]float64, last)
	for n := 1; n <= min(last, o.pages); n++ {
		data, err := o.draw(ctx, n, inkWidth)
		if err != nil {
			return nil, err
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		shares[n-1] = inkShare(img, api.Box{X: 0.03, Y: 0.03, W: 0.94, H: 0.94})
	}
	return shares, nil
}

// colour says whether any page shown has colour, nil where that cannot be told.
func colour(s shown) *bool {
	found := false
	for _, p := range s.sheets {
		img, err := jpeg.Decode(bytes.NewReader(p.jpeg))
		if err != nil {
			return nil
		}
		b, n := img.Bounds(), 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				if (max(r, g, bl)-min(r, g, bl))>>8 > colourSpread {
					n++
				}
			}
		}
		found = found || float64(n) > colourShare*float64(b.Dx()*b.Dy())
	}
	return &found
}

// inkShare is the share of box, in fractions of the page, that is clearly darker
// than the page's paper. Measured against the paper, a faint scan keeps its ink.
func inkShare(img image.Image, box api.Box) float64 {
	b := img.Bounds()
	grey := func(x, y int) int { return int(color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y) }
	var levels [256]int
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			levels[grey(x, y)]++
		}
	}
	// The paper is what nine pixels in ten are no lighter than.
	paper, above := 255, 0
	for ; paper > 0 && above+levels[paper] <= b.Dx()*b.Dy()/10; paper-- {
		above += levels[paper]
	}
	part := image.Rect(
		b.Min.X+int(box.X*float64(b.Dx())), b.Min.Y+int(box.Y*float64(b.Dy())),
		b.Min.X+int((box.X+box.W)*float64(b.Dx())), b.Min.Y+int((box.Y+box.H)*float64(b.Dy())),
	).Intersect(b)
	if part.Empty() {
		return 0
	}
	n := 0
	for y := part.Min.Y; y < part.Max.Y; y++ {
		for x := part.Min.X; x < part.Max.X; x++ {
			if grey(x, y) < paper-inkBelowPaper {
				n++
			}
		}
	}
	return float64(n) / float64(part.Dx()*part.Dy())
}
