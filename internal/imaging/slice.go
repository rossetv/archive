package imaging

import (
	"bufio"
	"context"
	"encoding/binary"
	"image"
	"io"

	"github.com/rossetv/archive/internal/limits"
)

// Tall reports whether a picture of w by h is read in slices: with its long
// side held to a page's, its lines would be too narrow to read.
func Tall(w, h int) bool { return 2*h > 5*w }

// SliceSize is the size a tall picture of w by h is scaled to before it is cut:
// at most width wide, and short enough for limits.MaxPageSlices slices.
func SliceSize(w, h, width int) (int, int) {
	dw := min(w, width)
	dh := max(1, int(int64(h)*int64(dw)/int64(w)))
	if tallest := limits.MaxPageSlices * limits.PageRenderLongSide; dh > tallest {
		dw, dh = max(1, int(int64(w)*int64(tallest)/int64(h))), tallest
	}
	return dw, dh
}

// PageJPEGs is ToJPEG for reading: a tall photo comes as slices, top to bottom.
func PageJPEGs(ctx context.Context, heavy Heavy, path string, kind Kind) ([][]byte, error) {
	a, err := run(ctx, heavy, path, kind, jobRead)
	return a.images, err
}

// Slices scales src to SliceSize and cuts it into JPEGs of at most
// limits.PageRenderLongSide rows, each cut at the blankest row near the edge.
func Slices(src image.Image, width int) ([][]byte, error) {
	const height = limits.PageRenderLongSide
	b := src.Bounds()
	dw, dh := SliceSize(b.Dx(), b.Dy(), width)
	var out [][]byte
	for top := 0; top < dh; {
		end := min(top+height, dh)
		band := scaleRows(src, dw, dh, top, end)
		cut := end
		if end < dh {
			// No higher than leaves the rest too long for the slices left.
			after := limits.MaxPageSlices - len(out) - 1
			cut = top + blankestRow(band, max(end-height/8, dh-after*height)-top, end-top)
		}
		data, err := encode(band.SubImage(image.Rect(0, 0, dw, cut-top)))
		if err != nil {
			return nil, err
		}
		out = append(out, data)
		top = cut
	}
	return out, nil
}

// blankestRow returns the row in from..to whose pixels differ least, the lowest
// of equals; to itself stands for the row below the last one.
func blankestRow(img *image.RGBA, from, to int) int {
	best, bestSpread := to, 256
	for y := to - 1; y >= from; y-- {
		lo, hi := 255, 0
		for x := range img.Rect.Dx() {
			g := int(img.Pix[img.PixOffset(x, y)+1])
			lo, hi = min(lo, g), max(hi, g)
		}
		if hi-lo < bestSpread {
			best, bestSpread = y, hi-lo
		}
	}
	return best
}

// frame is what a JPEG's header says its decoding takes.
type frame struct {
	progressive   bool
	planes        int
	width, height int
	samples       int64 // in all planes, whole blocks of pixels
}

// memory is about what image/jpeg holds at once: a byte a sample, four more of
// a progressive one's coefficients, and a second picture for colour it converts.
func (f frame) memory() int64 {
	need := f.samples
	if f.progressive {
		need += 4 * f.samples
	}
	if f.planes > 1 {
		need += 4 * int64(f.width) * int64(f.height)
	}
	return need
}

// baseline reports a sequential JPEG of one or three components, which the
// decoder holds as pixels alone.
func (f frame) baseline() bool { return !f.progressive && (f.planes == 1 || f.planes == 3) }

// jpegFrame reads the frame header of a JPEG stream, passing over what
// image/jpeg passes over on the way to it.
func jpegFrame(r io.Reader) (frame, bool) {
	br := bufio.NewReader(r)
	var soi [2]byte
	if _, err := io.ReadFull(br, soi[:]); err != nil {
		return frame{}, false
	}
	for {
		prev, m := byte(0), byte(0)
		for prev != 0xFF || m == 0 || m == 0xFF {
			b, err := br.ReadByte()
			if err != nil {
				return frame{}, false
			}
			prev, m = m, b
		}
		switch {
		case m >= 0xD0 && m <= 0xD7: // restart: no length
			continue
		case m == 0xD9 || m == 0xDA:
			return frame{}, false
		}
		var n [2]byte
		if _, err := io.ReadFull(br, n[:]); err != nil {
			return frame{}, false
		}
		size := int(binary.BigEndian.Uint16(n[:])) - 2
		if size < 0 {
			return frame{}, false
		}
		if m >= 0xC0 && m <= 0xC2 {
			seg := make([]byte, size)
			if _, err := io.ReadFull(br, seg); err != nil {
				return frame{}, false
			}
			return parseFrame(seg, m == 0xC2)
		}
		if _, err := br.Discard(size); err != nil {
			return frame{}, false
		}
	}
}

// parseFrame reads precision, height, width and each plane's sampling.
func parseFrame(seg []byte, progressive bool) (frame, bool) {
	if len(seg) < 6 || len(seg) < 6+3*int(seg[5]) {
		return frame{}, false
	}
	f := frame{
		progressive: progressive, planes: int(seg[5]),
		height: int(binary.BigEndian.Uint16(seg[1:])), width: int(binary.BigEndian.Uint16(seg[3:])),
	}
	hmax, vmax := 1, 1
	for i := range f.planes {
		s := seg[7+3*i]
		hmax, vmax = max(hmax, int(s>>4)), max(vmax, int(s&15))
	}
	for i := range f.planes {
		s := seg[7+3*i]
		across := (f.width + 8*hmax - 1) / (8 * hmax) * int(s>>4)
		down := (f.height + 8*vmax - 1) / (8 * vmax) * int(s&15)
		f.samples += 64 * int64(across) * int64(down)
	}
	return f, f.planes > 0
}
