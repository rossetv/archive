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
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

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

// ErrTooHeavy is the ErrTooLarge of a JPEG within the pixel limit whose kind
// takes more memory to decode than there is for it.
var ErrTooHeavy = fmt.Errorf("%w: it takes too much memory, save it as an ordinary JPEG", ErrTooLarge)

// decodeMemory is what a photo's process may take to decode a JPEG: the
// container has 768 MB, the archive itself included.
const decodeMemory = 500 << 20

// ErrUnsupported is returned for content that is not JPEG, PNG or HEIC.
var ErrUnsupported = errors.New("imaging: unsupported image format")

// ErrBroken is returned for a photo that cannot be decoded.
var ErrBroken = errors.New("imaging: broken image")

// ErrTooSlow is returned for a photo that ran past limits.PhotoDecodeTime, or
// that rests because it did so lately.
var ErrTooSlow = errors.New("imaging: the photo takes too long")

// ErrGivenUp is the ErrTooSlow of a photo whose reading has now run past its
// time twice, so is not worth another try unless a person asks.
var ErrGivenUp = fmt.Errorf("%w, twice over", ErrTooSlow)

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

// FreeMemory returns freed memory to the OS.
func FreeMemory() { debug.FreeOSMemory() }

// Heavy limits memory-hungry decodes (images and PDF pages) to one at a time.
// Share one value between everything that decodes; a nil Heavy does not limit.
type Heavy = *Slot

// Slot is what a Heavy points to.
type Slot struct {
	taken       chan struct{}
	beforePhoto func()
	mu          sync.Mutex // guards slow, which is forgotten without the slot
	slow        map[string]Rest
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

// Thumbnails' tries, those of looking at a photo and those of copying it are
// counted apart, so that none uses up those of the reading or rests another.
const (
	thumbKey = "\x00thumb"
	lookKey  = "\x00look"
	fitKey   = "\x00fit"
)

// resting reports whether the work under key is refused now.
func (h *Slot) resting(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.slow[key].Resting()
}

// rest has the work under key refused for a while and returns how many times it
// has now run too long.
func (h *Slot) rest(key string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, r := range h.slow {
		if r.Stale() {
			delete(h.slow, k)
		}
	}
	if h.slow == nil {
		h.slow = map[string]Rest{}
	}
	h.slow[key] = h.slow[key].After(1)
	return h.slow[key].slow
}

// Forget lets the photo at path be tried afresh.
func (h *Slot) Forget(path string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.slow, path)
	delete(h.slow, path+thumbKey)
	delete(h.slow, path+lookKey)
	delete(h.slow, path+fitKey)
}

// Rest is how work that ran out of time is refused for a while.
type Rest struct {
	slow  int // times it ran too long
	until time.Time
}

// After is r once the work was slow again, resting at every nth time: briefly at
// first, as the machine may only have been busy.
func (r Rest) After(n int) Rest {
	r.slow++
	r.until = time.Now()
	switch {
	case r.slow == n:
		r.until = r.until.Add(limits.SlowRest)
	case r.slow%n == 0:
		r.until = r.until.Add(limits.SlowAgainRest)
	}
	return r
}

// Resting reports whether the work is refused now.
func (r Rest) Resting() bool { return time.Now().Before(r.until) }

// Stale reports whether r is old enough to be forgotten.
func (r Rest) Stale() bool { return time.Since(r.until) > limits.SlowAgainRest }

// Dimensions reads the pixel size of the photo, upright, from the file header
// without decoding. A HEIC's is read by a child, as ToJPEG decodes it: its
// parser must not run in this process.
func Dimensions(ctx context.Context, heavy Heavy, path string, kind Kind) (w, h int, err error) {
	if kind == HEIC {
		a, err := run(ctx, heavy, path, kind, jobSize)
		return a.Width, a.Height, err
	}
	f, err := os.Open(path) //nolint:gosec // caller-owned store path
	if err != nil {
		return 0, 0, err
	}
	defer f.Close() //nolint:errcheck // read-only
	w, h, err = dimensions(f, kind)
	if err != nil || kind != JPEG {
		return w, h, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0, err
	}
	// From 5 on the photo is turned a quarter.
	if jpegOrientation(f) >= 5 {
		w, h = h, w
	}
	return w, h, nil
}

func dimensions(f *os.File, kind Kind) (int, int, error) {
	var cfg image.Config
	var err error
	switch kind {
	case JPEG:
		cfg, err = jpeg.DecodeConfig(f)
	case PNG:
		cfg, err = png.DecodeConfig(f)
	case HEIC:
		cfg, err = heicConfig(f)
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
	a, err := run(ctx, heavy, path, kind, jobPage)
	return a.image(), a.Width, a.Height, err
}

// FitJPEG is the photo upright and without metadata, as a JPEG whose long side
// is at most side and which has at most most bytes; 0 means MaxPictureBytes.
func FitJPEG(ctx context.Context, heavy Heavy, path string, kind Kind, side, most int) ([]byte, error) {
	if most <= 0 || most > MaxPictureBytes {
		most = MaxPictureBytes
	}
	a, err := run(ctx, heavy, path, kind, job(fmt.Sprintf("%s%d,%d", jobFit, side, most)))
	return a.image(), err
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

// WidthSize is the size a page of w by h is drawn at to be width wide, short of
// that where it would take more pixels than limits.PageLargePixels.
func WidthSize(w, h float64, width int) (int, int) {
	s := min(float64(width)/w, math.Sqrt(limits.PageLargePixels/(w*h)))
	return max(1, int(w*s+0.5)), max(1, int(h*s+0.5))
}

// WidthJPEG is ViewJPEG at a width of the caller's choosing, sized by WidthSize.
func WidthJPEG(ctx context.Context, heavy Heavy, path string, kind Kind, width int) ([]byte, error) {
	a, err := run(ctx, heavy, path, kind, job(jobWidth+strconv.Itoa(width)))
	return a.image(), err
}

// ViewJPEG is ToJPEG for showing a photo on screen, sized by ViewSize and
// never enlarged.
func ViewJPEG(ctx context.Context, heavy Heavy, path string, kind Kind, large bool) ([]byte, error) {
	j := jobView
	if large {
		j = jobZoom
	}
	a, err := run(ctx, heavy, path, kind, j)
	return a.image(), err
}

// Thumbnail is a small JPEG of the top of the photo, limits.ThumbWidth wide
// and no taller than a sheet of that width.
func Thumbnail(ctx context.Context, heavy Heavy, path string, kind Kind) ([]byte, error) {
	a, err := run(ctx, heavy, path, kind, jobThumb)
	return a.image(), err
}

// ThumbHeight is the height of a sheet of paper w wide.
func ThumbHeight(w int) int { return max(1, w*1414/1000) }

// shrinking is Shrink's own limit. A thumbnail decodes to under 2 MB, so it
// need not wait behind the heavy slot, which a photo may hold for a minute.
var shrinking = make(chan struct{}, 1)

// Shrink makes a thumbnail width wide from one of our own.
func Shrink(ctx context.Context, data []byte, width int) ([]byte, error) {
	select {
	case shrinking <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-shrinking }()
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("imaging: decode: %w", err)
	}
	if cfg.Width > limits.ThumbWidth || cfg.Height > ThumbHeight(limits.ThumbWidth) || len(data) > MaxThumbBytes {
		return nil, fmt.Errorf("%w for a thumbnail: %d by %d, %d bytes", ErrTooLarge, cfg.Width, cfg.Height, len(data))
	}
	src, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("imaging: decode: %w", err)
	}
	b := src.Bounds()
	w := min(width, b.Dx())
	h := max(1, b.Dy()*w/b.Dx())
	return EncodeThumb(scaleRows(src, w, h, 0, h))
}

// EncodeThumb encodes a thumbnail.
func EncodeThumb(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: thumbQuality}); err != nil {
		return nil, fmt.Errorf("imaging: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// render does j on the photo f, in the child.
func render(f *os.File, kind Kind, j job) (a answer, err error) {
	if j == jobSize {
		a.Width, a.Height, err = dimensions(f, kind)
		return a, err
	}
	src, err := decode(f, kind)
	if err != nil {
		return a, err
	}
	b := src.Bounds()
	var data []byte
	asked, byWidth := strings.CutPrefix(string(j), jobWidth)
	switch {
	case byWidth:
		width, err := strconv.Atoi(asked)
		if err != nil {
			return a, err
		}
		w, h := WidthSize(float64(b.Dx()), float64(b.Dy()), min(width, b.Dx()))
		data, err = encode(scaleRows(src, w, h, 0, h))
		a.images = [][]byte{data}
		return a, err
	case strings.HasPrefix(string(j), jobFit):
		var side, most int
		if _, err := fmt.Sscanf(string(j), jobFit+"%d,%d", &side, &most); err != nil {
			return a, err
		}
		data, err = fit(src, side, most)
	case j == jobThumb:
		w := min(b.Dx(), limits.ThumbWidth)
		h := max(1, int(int64(b.Dy())*int64(w)/int64(b.Dx())))
		data, err = EncodeThumb(scaleRows(src, w, h, 0, min(h, ThumbHeight(w))))
	case j == jobView || j == jobZoom:
		w, h := ViewSize(float64(b.Dx()), float64(b.Dy()), j == jobZoom)
		if w > b.Dx() {
			w, h = b.Dx(), b.Dy()
		}
		data, err = encode(scaleRows(src, w, h, 0, h))
	case j == jobRead && Tall(b.Dx(), b.Dy()):
		a.images, err = Slices(src, limits.PageRenderLongSide)
		return a, err
	default:
		out := scale(src, limits.PageRenderLongSide)
		a.Width, a.Height = out.Bounds().Dx(), out.Bounds().Dy()
		data, err = encode(out)
	}
	a.images = [][]byte{data}
	return a, err
}

// decode reads the photo upright.
func decode(f *os.File, kind Kind) (image.Image, error) {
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
	var head frame
	if kind == JPEG {
		var ok bool
		if head, ok = jpegFrame(f); ok && head.baseline() {
			limit = limits.MaxBaselineJPEGPixels
		}
	}
	if sw <= 0 || sh <= 0 || int64(sw)*int64(sh) > limit {
		return nil, ErrTooLarge
	}
	if head.memory() > decodeMemory {
		return nil, ErrTooHeavy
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
		src, err = heicDecode(f)
	default:
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, fmt.Errorf("%w: decode: %w", ErrBroken, err)
	}
	return src, nil
}

func encode(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, fmt.Errorf("imaging: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// fit encodes src with a long side of at most side, smaller again until it has at
// most most bytes.
func fit(src image.Image, side, most int) ([]byte, error) {
	for side = min(side, max(src.Bounds().Dx(), src.Bounds().Dy())); side > 0; side = side * 3 / 4 {
		data, err := encode(scale(src, side))
		if err != nil || len(data) <= most {
			return data, err
		}
	}
	return nil, fmt.Errorf("%w for %d bytes", ErrTooLarge, most)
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
