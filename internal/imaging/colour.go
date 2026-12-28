package imaging

import (
	"encoding/binary"
	"image"
	"math"
)

// The HEIC decoder gives the colours as the file has them, and our JPEGs do not
// say which colours theirs are, so they are read as sRGB: a phone's Display P3
// left as it is looks pale.

// isDisplayP3 reports whether a HEIC file's colours are Display P3, by its ICC
// profiles, or by its nclx boxes when it has none.
func isDisplayP3(file []byte) bool {
	var icc, iccP3, nclxP3 bool
	eachBox(file, func(typ, _, body []byte) {
		if string(typ) != "meta" || len(body) < 4 {
			return
		}
		eachBox(body[4:], func(typ, _, body []byte) {
			if string(typ) != "iprp" {
				return
			}
			eachBox(body, func(typ, _, body []byte) {
				if string(typ) != "ipco" {
					return
				}
				eachBox(body, func(typ, _, body []byte) {
					if string(typ) != "colr" || len(body) < 6 {
						return
					}
					switch string(body[:4]) {
					case "prof", "rICC":
						icc, iccP3 = true, iccP3 || p3Profile(body[4:])
					case "nclx":
						nclxP3 = nclxP3 || binary.BigEndian.Uint16(body[4:]) == 12
					}
				})
			})
		})
	})
	return iccP3 || !icc && nclxP3
}

// p3Profile reports whether an ICC profile has Display P3's red and green.
func p3Profile(p []byte) bool {
	const header, entry = 132, 12
	if len(p) < header {
		return false
	}
	var found int
	for i := range min(int(binary.BigEndian.Uint32(p[128:])), (len(p)-header)/entry) {
		tag := p[header+i*entry:]
		var x float64
		switch string(tag[:4]) {
		case "rXYZ":
			x = 0.5151
		case "gXYZ":
			x = 0.2920
		default:
			continue
		}
		at := int(binary.BigEndian.Uint32(tag[4:]))
		if at < 0 || at > len(p)-12 || math.Abs(float64(binary.BigEndian.Uint32(p[at+8:]))/65536-x) > 0.005 {
			return false
		}
		found++
	}
	return found == 2
}

// p3ToSRGB changes Display P3 pixels to sRGB in place; what sRGB cannot show is
// cut off at its edge.
func p3ToSRGB(img *image.NRGBA) {
	// The two share the sRGB transfer curve.
	var linear [256]float32
	for i := range linear {
		v := float64(i) / 255
		if v <= 0.04045 {
			linear[i] = float32(v / 12.92)
		} else {
			linear[i] = float32(math.Pow((v+0.055)/1.055, 2.4))
		}
	}
	var coded [4097]uint8
	for i := range coded {
		v := float64(i) / 4096
		if v <= 0.0031308 {
			v *= 12.92
		} else {
			v = 1.055*math.Pow(v, 1/2.4) - 0.055
		}
		coded[i] = uint8(v*255 + 0.5)
	}
	code := func(v float32) uint8 { return coded[int(min(max(v, 0), 1)*4096+0.5)] }
	for y := range img.Rect.Dy() {
		row := img.Pix[y*img.Stride:][:4*img.Rect.Dx()]
		for x := 0; x < len(row); x += 4 {
			r, g, b := linear[row[x]], linear[row[x+1]], linear[row[x+2]]
			row[x] = code(1.2249402*r - 0.2249402*g)
			row[x+1] = code(-0.0420570*r + 1.0420570*g)
			row[x+2] = code(-0.0196376*r - 0.0786361*g + 1.0982736*b)
		}
	}
}
