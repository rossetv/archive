// Package imaging reads photo dimensions and converts JPEG, PNG and HEIC
// photos to a bounded JPEG, refusing oversized images before decoding them.
package imaging

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/gen2brain/heic"

	"github.com/rossetv/archive/internal/limits"
)

// Kind is a photo format, recognised by content.
type Kind string

const (
	JPEG Kind = "jpeg"
	PNG  Kind = "png"
	HEIC Kind = "heic"
)

const jpegQuality = 80

// ErrTooLarge is returned for an image over limits.MaxImagePixels.
var ErrTooLarge = errors.New("imaging: image has too many pixels")

// ErrUnsupported is returned for content that is not JPEG, PNG or HEIC.
var ErrUnsupported = errors.New("imaging: unsupported image format")

// Detect recognises a photo format from the first bytes of a file (32 suffice,
// and the callers read that many; brands past them are not seen).
func Detect(head []byte) (Kind, bool) {
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return JPEG, true
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return PNG, true
	case len(head) >= 12 && string(head[4:8]) == "ftyp":
		// mif1 and msf1 name the container, which AVIF shares; a HEIC brand
		// must be the major brand or among the compatible ones.
		if isHEICBrand(head[8:12]) {
			return HEIC, true
		}
		for i := 16; i+4 <= len(head); i += 4 {
			if isHEICBrand(head[i : i+4]) {
				return HEIC, true
			}
		}
	}
	return "", false
}

func isHEICBrand(b []byte) bool {
	switch string(b) {
	case "heic", "heix", "hevc", "hevx", "heim", "heis":
		return true
	}
	return false
}

// reclaimIdle is how long heavy work must have stopped before the memory it
// freed is handed back to the OS: long enough to span the gaps in a batch.
const reclaimIdle = 30 * time.Second

// reclaim fires once heavy work has been quiet for reclaimIdle; every Release
// pushes it back, so it costs nothing while the archive is idle.
var reclaim = time.AfterFunc(time.Hour, FreeMemory)

func init() { reclaim.Stop() }

// FreeMemory returns freed memory to the OS. It collects twice, because the
// HEIC decoder pools its instance and a pool lets go only on a second
// collection.
func FreeMemory() {
	runtime.GC()
	debug.FreeOSMemory()
}

// Heavy limits memory-hungry decodes (images and PDF pages) to one at a time.
// Share one value between everything that decodes; a nil Heavy does not limit.
type Heavy chan struct{}

// NewHeavy returns a one-slot semaphore.
func NewHeavy() Heavy { return make(Heavy, 1) }

// Acquire waits for the slot or for ctx to end.
func (h Heavy) Acquire(ctx context.Context) error {
	if h == nil {
		return ctx.Err()
	}
	select {
	case h <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release frees the slot taken by Acquire and, once no heavy work follows
// for a while, returns the memory it used to the OS.
func (h Heavy) Release() {
	if h != nil {
		<-h
		reclaim.Reset(reclaimIdle)
	}
}

// Dimensions reads the pixel size from the file header without decoding.
func Dimensions(path string, kind Kind) (w, h int, err error) {
	f, err := os.Open(path) //nolint:gosec // caller-owned store path
	if err != nil {
		return 0, 0, err
	}
	defer f.Close() //nolint:errcheck // read-only
	return dimensions(f, kind)
}

func dimensions(r io.Reader, kind Kind) (int, int, error) {
	var cfg image.Config
	var err error
	switch kind {
	case JPEG:
		cfg, err = jpeg.DecodeConfig(r)
	case PNG:
		cfg, err = png.DecodeConfig(r)
	case HEIC:
		cfg, err = heic.DecodeConfig(r)
	default:
		return 0, 0, ErrUnsupported
	}
	if err != nil {
		return 0, 0, fmt.Errorf("imaging: read header: %w", err)
	}
	return cfg.Width, cfg.Height, nil
}

// ToJPEG decodes the photo, holding a slot of heavy while it does, scales it so its long side is at most
// limits.PageRenderLongSide and encodes it as JPEG. It returns the size of the
// encoded image. EXIF orientation of JPEG files is applied; the HEIC decoder
// applies its own.
func ToJPEG(ctx context.Context, heavy Heavy, path string, kind Kind) (data []byte, w, h int, err error) {
	if err := heavy.Acquire(ctx); err != nil {
		return nil, 0, 0, err
	}
	defer heavy.Release()

	f, err := os.Open(path) //nolint:gosec // caller-owned store path
	if err != nil {
		return nil, 0, 0, err
	}
	defer f.Close() //nolint:errcheck // read-only
	// The header is read inside the slot too: a HEIC header read outside it
	// would start a second decoder instance, which the pool then keeps.
	sw, sh, err := dimensions(f, kind)
	if err != nil {
		return nil, 0, 0, err
	}
	if sw <= 0 || sh <= 0 || int64(sw)*int64(sh) > limits.MaxImagePixels {
		return nil, 0, 0, ErrTooLarge
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, 0, 0, err
	}

	var src image.Image
	switch kind {
	case JPEG:
		o := jpegOrientation(f)
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, 0, 0, err
		}
		src, err = jpeg.Decode(f)
		if err == nil {
			src = orient(src, o)
		}
	case PNG:
		src, err = png.Decode(f)
	case HEIC:
		src, err = heic.Decode(f)
	default:
		return nil, 0, 0, ErrUnsupported
	}
	if err != nil {
		return nil, 0, 0, fmt.Errorf("imaging: decode: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}

	out := scale(src, limits.PageRenderLongSide)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, 0, 0, fmt.Errorf("imaging: encode: %w", err)
	}
	b := out.Bounds()
	return buf.Bytes(), b.Dx(), b.Dy(), nil
}

// scale box-averages src down so its long side is at most maxSide, flattening
// transparency onto white.
func scale(src image.Image, maxSide int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := sw, sh
	if long := max(sw, sh); long > maxSide {
		dw = max(1, sw*maxSide/long)
		dh = max(1, sh*maxSide/long)
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		y0, y1 := y*sh/dh, max(y*sh/dh+1, (y+1)*sh/dh)
		for x := range dw {
			x0, x1 := x*sw/dw, max(x*sw/dw+1, (x+1)*sw/dw)
			var r, g, b, n uint64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					pr, pg, pb, pa := src.At(sb.Min.X+xx, sb.Min.Y+yy).RGBA()
					// premultiplied colour over white
					r += uint64(pr + 0xffff - pa)
					g += uint64(pg + 0xffff - pa)
					b += uint64(pb + 0xffff - pa)
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(b / n >> 8), 255}) //nolint:gosec // value < 256
		}
	}
	return dst
}
