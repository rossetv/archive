//go:build dev

package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"

	"github.com/rossetv/archive/internal/pdf"
)

// A scan carries its paper number and page as black and white squares along the
// bottom edge, so the fake OCR can answer with the right text.
const markBits = 32

func markValue(n, total, page int) uint32 {
	v := uint32(n)<<8 | uint32(total)<<4 | uint32(page)
	sum := (v ^ v>>4 ^ v>>8 ^ v>>12 ^ v>>16 ^ v>>20) & 15
	return 0b1010<<28 | v<<4 | sum
}

func drawMark(img *image.RGBA, n, total, page int) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	v := markValue(n, total, page)
	for i := range markBits {
		c := color.White
		if v&(1<<(markBits-1-i)) != 0 {
			c = color.Black
		}
		draw.Draw(img, image.Rect((i+2)*w/36, h-h/50, (i+3)*w/36, h), image.NewUniform(c), image.Point{}, draw.Src)
	}
}

func readMark(jpg []byte) (n, total, page int, ok bool) {
	img, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		return 0, 0, 0, false
	}
	b := img.Bounds()
	var v uint32
	for i := range markBits {
		g := color.GrayModel.Convert(img.At(b.Min.X+(2*i+5)*b.Dx()/72, b.Max.Y-b.Dy()/100)).(color.Gray)
		v <<= 1
		if g.Y < 128 {
			v |= 1
		}
	}
	n, total, page = int(v>>12)&0xffff, int(v>>8)&15, int(v>>4)&15
	return n, total, page, v == markValue(n, total, page)
}

type renderer struct {
	eng *pdf.Engine
	dir string
}

// scanImage renders one page of a paper as a picture, as a scanner or (photo) a phone would.
func (r renderer) scanImage(ctx context.Context, p paper, page int, photo bool) *image.RGBA {
	f := filepath.Join(r.dir, fmt.Sprintf("render-%d.pdf", p.N))
	must(os.WriteFile(f, pagesPDF(p.Pages, nil, ""), 0o600))
	defer func() { _ = os.Remove(f) }()
	doc, err := r.eng.Open(ctx, f)
	must(err)
	defer func() { _ = doc.Close(ctx) }()
	data, _, _, err := doc.RenderPage(ctx, page)
	must(err)
	src, err := jpeg.Decode(bytes.NewReader(data))
	must(err)
	b := src.Bounds()
	pad := 0
	if photo {
		pad = b.Dx() / 12
	}
	img := image.NewRGBA(image.Rect(0, 0, b.Dx()+2*pad, b.Dy()+2*pad))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{110, 78, 52, 255}), image.Point{}, draw.Src)
	draw.Draw(img, b.Add(image.Pt(pad, pad)), src, b.Min, draw.Src)
	if p.Kind == "Certificate" && p.Sender == "Example Passport Office" {
		draw.Draw(img, image.Rect(img.Bounds().Dx()-pad-380, pad+320, img.Bounds().Dx()-pad-80, pad+700), image.NewUniform(color.RGBA{150, 160, 180, 255}), image.Point{}, draw.Src)
	}
	drawMark(img, p.N, len(p.Pages), page)
	return img
}

func toJPEG(img image.Image) []byte {
	var b bytes.Buffer
	must(jpeg.Encode(&b, img, &jpeg.Options{Quality: 85}))
	return b.Bytes()
}

// scanPDF is a PDF whose pages are only pictures.
func (r renderer) scanPDF(ctx context.Context, p paper) []byte {
	kids, objs := []string{}, []string{"<< /Type /Catalog /Pages 2 0 R >>", ""}
	for i := range p.Pages {
		img := r.scanImage(ctx, p, i+1, false)
		base := len(objs) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", base))
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents %d 0 R /Resources << /XObject << /Im %d 0 R >> >> >>", base+1, base+2),
			stream("", []byte("q 595 0 0 842 0 0 cm /Im Do Q")),
			stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode",
				img.Bounds().Dx(), img.Bounds().Dy()), toJPEG(img)))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(p.Pages))
	return buildPDF(objs, "")
}
