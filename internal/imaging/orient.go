package imaging

import (
	"bufio"
	"encoding/binary"
	"image"
	"image/color"
	"io"
)

// jpegOrientation reads the EXIF orientation (1-8) of a JPEG stream, or 1
// when there is none. It reads only the marker segments before the image data.
func jpegOrientation(r io.Reader) int {
	br := bufio.NewReader(r)
	var soi [2]byte
	if _, err := io.ReadFull(br, soi[:]); err != nil || soi != [2]byte{0xFF, 0xD8} {
		return 1
	}
	for {
		var m [4]byte
		if _, err := io.ReadFull(br, m[:]); err != nil || m[0] != 0xFF {
			return 1
		}
		size := int(binary.BigEndian.Uint16(m[2:])) - 2
		if size < 0 || m[1] == 0xDA { // start of scan: no more headers
			return 1
		}
		if m[1] != 0xE1 {
			if _, err := br.Discard(size); err != nil {
				return 1
			}
			continue
		}
		seg := make([]byte, size)
		if _, err := io.ReadFull(br, seg); err != nil {
			return 1
		}
		return tiffOrientation(seg)
	}
}

// tiffOrientation finds the orientation tag in an APP1 segment's EXIF data.
func tiffOrientation(seg []byte) int {
	const hdr = "Exif\x00\x00"
	if len(seg) < len(hdr)+8 || string(seg[:len(hdr)]) != hdr {
		return 1
	}
	t := seg[len(hdr):]
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	ifd := int(bo.Uint32(t[4:]))
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[ifd:]))
	for i := range n {
		e := ifd + 2 + 12*i
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			if o := int(bo.Uint16(t[e+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 1
		}
	}
	return 1
}

// oriented views src as it should be displayed, given its EXIF orientation,
// without copying the pixels.
type oriented struct {
	src  image.Image
	o    int
	w, h int
}

func orient(src image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if o >= 5 {
		w, h = h, w
	}
	return &oriented{src: src, o: o, w: w, h: h}
}

func (v *oriented) ColorModel() color.Model { return v.src.ColorModel() }
func (v *oriented) Bounds() image.Rectangle { return image.Rect(0, 0, v.w, v.h) }

func (v *oriented) At(x, y int) color.Color { return v.src.At(v.from(x, y)) }

// RGBA64At lets the scaler read pixels without allocating.
func (v *oriented) RGBA64At(x, y int) color.RGBA64 {
	if fast, ok := v.src.(image.RGBA64Image); ok {
		return fast.RGBA64At(v.from(x, y))
	}
	r, g, b, a := v.At(x, y).RGBA()
	return color.RGBA64{R: uint16(r), G: uint16(g), B: uint16(b), A: uint16(a)} //nolint:gosec // RGBA is 16 bit
}

// from is the stored pixel shown at x, y.
func (v *oriented) from(x, y int) (int, int) {
	b := v.src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	var sx, sy int
	switch v.o {
	case 2:
		sx, sy = sw-1-x, y
	case 3:
		sx, sy = sw-1-x, sh-1-y
	case 4:
		sx, sy = x, sh-1-y
	case 5:
		sx, sy = y, x
	case 6:
		sx, sy = y, sh-1-x
	case 7:
		sx, sy = sw-1-y, sh-1-x
	default: // 8
		sx, sy = sw-1-y, x
	}
	return b.Min.X + sx, b.Min.Y + sy
}
