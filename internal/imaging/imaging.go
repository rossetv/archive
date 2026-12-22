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
	"math"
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

const (
	jpegQuality  = 80
	thumbQuality = 75
)

// ErrTooLarge is returned for an image over limits.MaxImagePixels.
var ErrTooLarge = errors.New("imaging: image has too many pixels")

// ErrUnsupported is returned for content that is not JPEG, PNG or HEIC.
var ErrUnsupported = errors.New("imaging: unsupported image format")

// ErrBroken is returned for a photo that cannot be decoded.
var ErrBroken = errors.New("imaging: broken image")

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

// KindOfMIME is the photo format of a stored file's type.
func KindOfMIME(mime string) (Kind, bool) {
	switch mime {
	case "image/jpeg":
		return JPEG, true
	case "image/png":
		return PNG, true
	case "image/heic":
		return HEIC, true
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
type Heavy = *Slot

// Slot is what a Heavy points to.
type Slot struct {
	taken       chan struct{}
	beforePhoto func()
}

// NewHeavy returns a one-slot semaphore.
func NewHeavy() Heavy { return &Slot{taken: make(chan struct{}, 1)} }

// BeforePhoto has f run, the slot held, before a photo is decoded: the PDF
// engine then lets go of its memory, as there is no room for both. Call it
// before the slot is used.
func (h *Slot) BeforePhoto(f func()) { h.beforePhoto = f }

// TryAcquire takes the slot if it is free.
func (h *Slot) TryAcquire() bool {
	select {
	case h.taken <- struct{}{}:
		return true
	default:
		return false
	}
}

// Acquire waits for the slot or for ctx to end.
func (h *Slot) Acquire(ctx context.Context) error {
	if h == nil {
		return ctx.Err()
	}
	select {
	case h.taken <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release frees the slot taken by Acquire and, once no heavy work follows
// for a while, returns the memory it used to the OS.
func (h *Slot) Release() {
	if h != nil {
		<-h.taken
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
		return 0, 0, fmt.Errorf("%w: read header: %w", ErrBroken, err)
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
	src, err := decode(ctx, heavy, path, kind)
	if err != nil {
		return nil, 0, 0, err
	}
	out := scale(src, limits.PageRenderLongSide)
	data, err = encode(out)
	if err != nil {
		return nil, 0, 0, err
	}
	b := out.Bounds()
	return data, b.Dx(), b.Dy(), nil
}

// ViewSize is the size a page of w by h is shown at: large for a zoomed page,
// and by width, to be scrolled, when it is too tall for its long side.
func ViewSize(w, h float64, large bool) (int, int) {
	var s float64
	area := math.Sqrt(limits.PageLargePixels / (w * h))
	switch {
	case 5*w < 2*h: // Tall
		width := limits.PageTallWidth
		if large {
			width = limits.PageTallLargeWidth
		}
		s = min(float64(width)/w, area)
	case large:
		s = area
	default:
		s = limits.PageRenderLongSide / max(w, h)
	}
	return max(1, int(w*s)), max(1, int(h*s))
}

// ViewJPEG is ToJPEG for showing a photo on screen, sized by ViewSize and
// never enlarged.
func ViewJPEG(ctx context.Context, heavy Heavy, path string, kind Kind, large bool) ([]byte, error) {
	if err := heavy.Acquire(ctx); err != nil {
		return nil, err
	}
	defer heavy.Release()
	src, err := decode(ctx, heavy, path, kind)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := ViewSize(float64(b.Dx()), float64(b.Dy()), large)
	if w > b.Dx() {
		w, h = b.Dx(), b.Dy()
	}
	return encode(scaleRows(src, w, h, 0, h))
}

// Thumbnail is a small JPEG of the top of the photo, limits.ThumbWidth wide
// and no taller than a sheet of that width.
func Thumbnail(ctx context.Context, heavy Heavy, path string, kind Kind) ([]byte, error) {
	if err := heavy.Acquire(ctx); err != nil {
		return nil, err
	}
	defer heavy.Release()
	src, err := decode(ctx, heavy, path, kind)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w := min(b.Dx(), limits.ThumbWidth)
	h := max(1, int(int64(b.Dy())*int64(w)/int64(b.Dx())))
	return EncodeThumb(scaleRows(src, w, h, 0, min(h, ThumbHeight(w))))
}

// ThumbHeight is the height of a sheet of paper w wide.
func ThumbHeight(w int) int { return max(1, w*1414/1000) }

// EncodeThumb encodes a thumbnail.
func EncodeThumb(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: thumbQuality}); err != nil {
		return nil, fmt.Errorf("imaging: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// decode reads the photo upright. The caller holds the heavy slot.
func decode(ctx context.Context, heavy Heavy, path string, kind Kind) (image.Image, error) {
	f, err := os.Open(path) //nolint:gosec // caller-owned store path
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	// The header is read inside the slot too: a HEIC header read outside it
	// would start a second decoder instance, which the pool then keeps.
	sw, sh, err := dimensions(f, kind)
	if err != nil {
		return nil, err
	}
	rewind := func() error {
		_, err := f.Seek(0, io.SeekStart)
		return err
	}
	if err := rewind(); err != nil {
		return nil, err
	}
	limit := int64(limits.MaxImagePixels)
	if kind == JPEG && baselineJPEG(f) {
		limit = limits.MaxBaselineJPEGPixels
	}
	if sw <= 0 || sh <= 0 || int64(sw)*int64(sh) > limit {
		return nil, ErrTooLarge
	}
	if heavy != nil && heavy.beforePhoto != nil {
		heavy.beforePhoto()
	}
	// The last big picture's pixels may not be collected yet, and two would
	// pass the memory docs/running.md promises.
	if int64(sw)*int64(sh) > limits.MaxImagePixels {
		runtime.GC()
	}
	if err := rewind(); err != nil {
		return nil, err
	}

	var src image.Image
	switch kind {
	case JPEG:
		o := jpegOrientation(f)
		if err := rewind(); err != nil {
			return nil, err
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
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, fmt.Errorf("%w: decode: %w", ErrBroken, err)
	}
	return src, ctx.Err()
}

func encode(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, fmt.Errorf("imaging: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// scale box-averages src down so its long side is at most maxSide, flattening
// transparency onto white.
func scale(src image.Image, maxSide int) *image.RGBA {
	sb := src.Bounds()
	dw, dh := sb.Dx(), sb.Dy()
	if long := max(dw, dh); long > maxSide {
		dw = max(1, dw*maxSide/long)
		dh = max(1, dh*maxSide/long)
	}
	return scaleRows(src, dw, dh, 0, dh)
}

// scaleRows gives rows top to bottom of src scaled to dw by dh, so a tall
// picture can be scaled a piece at a time.
func scaleRows(src image.Image, dw, dh, top, bottom int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	// Every decoded image has RGBA64At; At would allocate a colour per pixel.
	at := func(x, y int) (uint32, uint32, uint32, uint32) { return src.At(x, y).RGBA() }
	if fast, ok := src.(image.RGBA64Image); ok {
		at = func(x, y int) (uint32, uint32, uint32, uint32) { return fast.RGBA64At(x, y).RGBA() }
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, bottom-top))
	for y := top; y < bottom; y++ {
		y0, y1 := y*sh/dh, max(y*sh/dh+1, (y+1)*sh/dh)
		for x := range dw {
			x0, x1 := x*sw/dw, max(x*sw/dw+1, (x+1)*sw/dw)
			var r, g, b, n uint64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					pr, pg, pb, pa := at(sb.Min.X+xx, sb.Min.Y+yy)
					// premultiplied colour over white
					r += uint64(pr + 0xffff - pa)
					g += uint64(pg + 0xffff - pa)
					b += uint64(pb + 0xffff - pa)
					n++
				}
			}
			dst.SetRGBA(x, y-top, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(b / n >> 8), 255}) //nolint:gosec // value < 256
		}
	}
	return dst
}
