package imaging

import (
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
	if err := heavy.Acquire(ctx); err != nil {
		return nil, err
	}
	defer heavy.Release()
	src, err := decode(ctx, heavy, path, kind)
	if err != nil {
		return nil, err
	}
	if b := src.Bounds(); Tall(b.Dx(), b.Dy()) {
		return Slices(src, limits.PageRenderLongSide)
	}
	data, err := encode(scale(src, limits.PageRenderLongSide))
	if err != nil {
		return nil, err
	}
	return [][]byte{data}, nil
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

// baselineJPEG reports whether the stream is a sequential JPEG of one or three
// components, which the decoder holds as pixels alone.
func baselineJPEG(r io.Reader) bool {
	var soi [2]byte
	if _, err := io.ReadFull(r, soi[:]); err != nil {
		return false
	}
	for {
		var m [4]byte
		if _, err := io.ReadFull(r, m[:]); err != nil || m[0] != 0xFF {
			return false
		}
		size := int64(binary.BigEndian.Uint16(m[2:])) - 2
		switch {
		case size < 0:
			return false
		case m[1] == 0xC0 || m[1] == 0xC1:
			var sof [6]byte // precision, height, width, components
			_, err := io.ReadFull(r, sof[:])
			return err == nil && (sof[5] == 1 || sof[5] == 3)
		case m[1] >= 0xC2 && m[1] <= 0xCF && m[1] != 0xC4 && m[1] != 0xCC, m[1] == 0xDA:
			return false
		}
		if _, err := io.CopyN(io.Discard, r, size); err != nil {
			return false
		}
	}
}
