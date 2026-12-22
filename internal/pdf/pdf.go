// Package pdf reads PDFs through pdfium running as WebAssembly inside the
// process. The engine starts on first use and stops after an idle period, so
// an idle server holds none of its memory, not even its compiled code when a
// cache folder is given.
package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	pdferrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
)

var (
	// ErrEncrypted means the PDF needs a password we do not have.
	ErrEncrypted = errors.New("pdf: password protected")
	// ErrTooManyPages means the PDF has more than limits.MaxPages pages.
	ErrTooManyPages = errors.New("pdf: too many pages")
	// ErrInvalid means the file is not a readable PDF.
	ErrInvalid = errors.New("pdf: invalid or corrupt")
	// ErrClosed means the document's engine was closed under it.
	ErrClosed = errors.New("pdf: document closed")
	// ErrFailed means pdfium broke down during the call. Its instance has been
	// dropped, so the next call runs on a new one.
	ErrFailed = errors.New("pdf: the page engine failed")
)

const (
	jpegQuality = 80
	// tallPageWidth is the width an upright A4 page renders at, the width its
	// text is read at, kept for a page too tall to hold its long side.
	tallPageWidth = 1130
	startWait     = 30 * time.Second
	// memoryLimitPages caps pdfium's WebAssembly memory at 256 MiB (64 KiB
	// pages): a 2000 px render needs tens of MiB, and a hostile PDF must not
	// grow it towards 4 GiB inside the 768 MB container.
	memoryLimitPages = 4096
)

// compiled keeps the compiled pdfium module in memory across engine restarts
// of an engine with no cache folder, so tests compile it once.
var compiled = wazero.NewCompilationCache()

// Engine owns one pdfium instance, started lazily and stopped when idle.
type Engine struct {
	idle     time.Duration
	cacheDir string
	sem      imaging.Heavy // held for every pdfium call: one heavy decode at a time

	// Fields below are guarded by holding sem.
	pool   pdfium.Pool
	inst   pdfium.Pdfium
	cache  wazero.CompilationCache // the started instance's, when it is its own
	closed int                     // times Close has run; a document from before the last is closed
	timer  *time.Timer
}

// Option configures an Engine.
type Option func(*Engine)

// WithIdle sets how long the engine stays loaded with no work.
func WithIdle(d time.Duration) Option { return func(e *Engine) { e.idle = d } }

// WithCacheDir keeps the compiled pdfium module in dir rather than in memory.
// Compiling takes seconds and a few hundred MB; loading it back from dir takes
// tens of milliseconds, so the engine can drop its code whenever it stops.
func WithCacheDir(dir string) Option { return func(e *Engine) { e.cacheDir = dir } }

// WithHeavy shares the heavy-decode semaphore with image decoding, so only one
// of the two runs at a time.
func WithHeavy(h imaging.Heavy) Option {
	return func(e *Engine) {
		if h != nil { // the semaphore also guards the engine's state
			e.sem = h
		}
	}
}

// New returns an engine that has not started pdfium yet.
func New(opts ...Option) *Engine {
	e := &Engine{idle: limits.PdfiumIdleClose, sem: imaging.NewHeavy()}
	for _, o := range opts {
		o(e)
	}
	// Created once and stopped, so onIdle can Reset it without holding sem.
	e.timer = time.AfterFunc(e.idle, e.onIdle)
	e.timer.Stop()
	return e
}

func (e *Engine) acquire(ctx context.Context) error { return e.sem.Acquire(ctx) }

// release lets the next caller in and arms the idle timer.
func (e *Engine) release() {
	if e.inst != nil {
		e.timer.Reset(e.idle)
	}
	e.sem.Release()
}

func (e *Engine) onIdle() {
	select {
	case e.sem <- struct{}{}:
	default:
		// Busy: the holder may be a call that does not re-arm (an image decode).
		e.timer.Reset(e.idle)
		return
	}
	e.stop()
	e.sem.Release()
	imaging.FreeMemory()
}

// Running reports whether pdfium is currently loaded.
func (e *Engine) Running() bool {
	_ = e.sem.Acquire(context.Background())
	defer e.sem.Release()
	return e.inst != nil
}

// start loads pdfium if needed. The caller holds sem.
func (e *Engine) start() error {
	if e.inst != nil {
		return nil
	}
	var own wazero.CompilationCache
	var pool pdfium.Pool
	var err error
	if e.cacheDir != "" {
		own, pool, err = e.startWithFolderCache()
		if err != nil {
			slog.Warn("pdf: compiled-code cache unusable, keeping it in memory", "err", err)
			own, pool = nil, nil
		}
	}
	if pool == nil {
		if pool, err = initPool(compiled); err != nil {
			return fmt.Errorf("pdf: start pdfium: %w", err)
		}
	}
	inst, err := pool.GetInstance(startWait)
	if err != nil {
		_ = pool.Close()
		closeCache(own)
		return fmt.Errorf("pdf: start pdfium: %w", err)
	}
	e.pool, e.inst, e.cache = pool, inst, own
	return nil
}

// initPool loads pdfium with the compiler, not the interpreter: it runs pdfium
// about a hundred times faster, and with a cache folder its start costs little.
func initPool(cache wazero.CompilationCache) (pdfium.Pool, error) {
	return webassembly.Init(webassembly.Config{
		MinIdle: 1, MaxIdle: 1, MaxTotal: 1,
		RuntimeConfig: wazero.NewRuntimeConfig().
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
			WithMemoryLimitPages(memoryLimitPages).
			WithCompilationCache(cache),
	})
}

// startWithFolderCache loads pdfium through the cache folder. A damaged entry
// makes every start fail and wazero never deletes it, so the folder is removed
// and the start tried once more. Older wazero folders beside it are removed.
func (e *Engine) startWithFolderCache() (wazero.CompilationCache, pdfium.Pool, error) {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		var c wazero.CompilationCache
		if c, err = wazero.NewCompilationCacheWithDir(e.cacheDir); err != nil {
			return nil, nil, err
		}
		var pool pdfium.Pool
		if pool, err = initPool(c); err == nil {
			e.pruneOldCaches()
			return c, pool, nil
		}
		closeCache(c)
		slog.Warn("pdf: compiled-code cache damaged, rebuilding it", "err", err)
		if name, nerr := e.currentCacheFolder(); nerr == nil {
			_ = os.RemoveAll(filepath.Join(e.cacheDir, name))
		}
	}
	return nil, nil, err
}

// currentCacheFolder is the name of the folder wazero uses for this build; it
// is read from a throwaway cache inside the cache folder (the one place known
// to be writable) because wazero does not export it.
func (e *Engine) currentCacheFolder() (string, error) {
	tmp, err := os.MkdirTemp(e.cacheDir, ".name-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	c, err := wazero.NewCompilationCacheWithDir(tmp)
	if err != nil {
		return "", err
	}
	closeCache(c)
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) != 1 {
		return "", fmt.Errorf("pdf: cache folder name not found: %v", err)
	}
	return entries[0].Name(), nil
}

// pruneOldCaches removes the folders of other wazero versions, which are never
// used again and weigh about 20 MiB each.
func (e *Engine) pruneOldCaches() {
	cur, err := e.currentCacheFolder()
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(e.cacheDir)
	for _, ent := range entries {
		if ent.IsDir() && ent.Name() != cur && strings.HasPrefix(ent.Name(), "wazero-") {
			_ = os.RemoveAll(filepath.Join(e.cacheDir, ent.Name()))
		}
	}
}

func closeCache(c wazero.CompilationCache) {
	if c != nil {
		_ = c.Close(context.Background())
	}
}

// stop unloads pdfium. The caller holds sem.
func (e *Engine) stop() {
	if e.inst != nil {
		_ = e.inst.Close()
		e.unload()
	}
}

// unload frees the instance's runtime. The caller holds sem.
func (e *Engine) unload() {
	e.timer.Stop()
	_ = e.pool.Close()
	closeCache(e.cache)
	e.inst, e.pool, e.cache = nil, nil, nil
}

// check passes an ordinary error through. After a trap, a panic or a failed
// allocation the instance's memory cannot be trusted and every later call on it
// fails or draws nothing, so it is dropped here. The caller holds sem.
func (e *Engine) check(err error) error {
	if err == nil || !broke(err) {
		return err
	}
	// Kill, unlike Close, runs no code inside the broken instance.
	_ = e.inst.Kill()
	e.unload()
	imaging.FreeMemory()
	// The first line only: the rest is a stack trace.
	line, _, _ := strings.Cut(err.Error(), "\n")
	return fmt.Errorf("%w: %s", ErrFailed, line)
}

// broke goes by the message: go-pdfium and wazero give these no error values.
func broke(err error) bool {
	msg := err.Error()
	for _, sign := range []string{
		"wasm error:", "wasm stack trace", "exit_code", "panic occurred in",
		"could not allocate memory", "could not create bitmap", "could not write file data", "could not get bitmap buffer",
	} {
		if strings.Contains(msg, sign) {
			return true
		}
	}
	return false
}

// Close unloads pdfium now. The engine can be used again afterwards.
func (e *Engine) Close() error {
	_ = e.sem.Acquire(context.Background())
	e.stop()
	e.closed++
	e.sem.Release()
	return nil
}

// Doc is an open PDF. Close it when done.
//
// The engine holds the file only for the length of one call. A document keeps
// what it has drawn until it is unloaded, and once the engine's memory is full
// pdfium leaves images out of a picture without an error, so one is loaded at a
// time however many are open.
type Doc struct {
	e      *Engine
	path   string
	closed int // the engine's count when the document was opened
	shut   atomic.Bool
	Pages  int
}

// Open opens the PDF at path. It returns ErrEncrypted, ErrTooManyPages or
// ErrInvalid for the files that cannot be read, and ErrFailed for one that
// breaks the engine.
func (e *Engine) Open(ctx context.Context, path string) (*Doc, error) {
	if err := e.acquire(ctx); err != nil {
		return nil, err
	}
	defer e.release()
	doc, err := e.load(path)
	if err != nil {
		return nil, err
	}
	pages, err := e.pageCount(doc)
	if cerr := e.unloadDoc(doc); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	return &Doc{e: e, path: path, closed: e.closed, Pages: pages}, nil
}

// load starts pdfium if needed and loads the file on it. The caller holds sem
// and unloads the document before releasing it.
func (e *Engine) load(path string) (references.FPDF_DOCUMENT, error) {
	if err := e.start(); err != nil {
		return "", err
	}
	d, err := e.inst.OpenDocument(&requests.OpenDocument{FilePath: &path})
	if err != nil {
		if errors.Is(err, pdferrors.ErrPassword) || errors.Is(err, pdferrors.ErrSecurity) {
			return "", ErrEncrypted
		}
		if err = e.check(err); errors.Is(err, ErrFailed) {
			return "", err
		}
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return d.Document, nil
}

// pageCount is the number of pages of a loaded document, an error if it is one
// that cannot be read. The caller holds sem.
func (e *Engine) pageCount(doc references.FPDF_DOCUMENT) (int, error) {
	count, err := e.inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc})
	if err = e.check(err); errors.Is(err, ErrFailed) {
		return 0, err
	} else if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if count.PageCount > limits.MaxPages {
		return 0, ErrTooManyPages
	}
	if count.PageCount < 1 {
		return 0, ErrInvalid
	}
	return count.PageCount, nil
}

// unloadDoc frees the document and its pages. The caller holds sem.
func (e *Engine) unloadDoc(doc references.FPDF_DOCUMENT) error {
	if e.inst == nil { // a failure dropped the instance, the document with it
		return nil
	}
	_, err := e.inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc})
	return e.check(err)
}

// use runs fn on the engine with the document loaded on it for page n.
func (d *Doc) use(ctx context.Context, n int, fn func(pdfium.Pdfium, requests.Page) error) (err error) {
	if n < 1 || n > d.Pages {
		return fmt.Errorf("pdf: page %d out of range 1..%d", n, d.Pages)
	}
	if err := d.e.acquire(ctx); err != nil {
		return err
	}
	defer d.e.release()
	if d.shut.Load() || d.closed != d.e.closed {
		return ErrClosed
	}
	doc, err := d.e.load(d.path)
	if errors.Is(err, ErrFailed) {
		return err
	} else if err != nil {
		return fmt.Errorf("%w: %w", ErrClosed, err)
	}
	defer func() {
		if cerr := d.e.unloadDoc(doc); err == nil {
			err = cerr
		}
	}()
	return d.e.check(fn(d.e.inst, requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: n - 1}}))
}

// PageText returns the text layer of page n (1-based); empty for a scan.
func (d *Doc) PageText(ctx context.Context, n int) (string, error) {
	var text string
	err := d.use(ctx, n, func(p pdfium.Pdfium, pg requests.Page) error {
		r, err := p.GetPageText(&requests.GetPageText{Page: pg})
		if err != nil {
			return fmt.Errorf("pdf: page text: %w", err)
		}
		text = r.Text
		return nil
	})
	return text, err
}

// minScanShare is the share of the page that images must cover for the page
// to count as a scan; a logo, stamp or signature covers far less.
const minScanShare = 0.5

// maxFormDepth bounds how deep HasImage follows forms inside forms.
const maxFormDepth = 4

// HasImage reports whether the images of page n, including those inside form
// objects, cover at least half the page, as a scanned page does whatever its
// text layer says.
func (d *Doc) HasImage(ctx context.Context, n int) (has bool, err error) {
	err = d.use(ctx, n, func(p pdfium.Pdfium, pg requests.Page) error {
		size, err := p.GetPageSize(&requests.GetPageSize{Page: pg})
		if err != nil {
			return fmt.Errorf("pdf: page size: %w", err)
		}
		count, err := p.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: pg})
		if err != nil {
			return fmt.Errorf("pdf: count objects: %w", err)
		}
		var area float64
		for i := 0; i < count.Count; i++ {
			obj, err := p.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: pg, Index: i})
			if err != nil {
				return fmt.Errorf("pdf: page object: %w", err)
			}
			a, err := imageArea(p, obj.PageObject, [6]float64{1, 0, 0, 1, 0, 0}, 0)
			if err != nil {
				return err
			}
			area += a
		}
		has = size.Width > 0 && size.Height > 0 && area >= minScanShare*size.Width*size.Height
		return nil
	})
	return has, err
}

// imageArea is the area an object covers if it is an image, or the sum over
// the images inside it if it is a form. m maps the object's space to the page.
func imageArea(p pdfium.Pdfium, obj references.FPDF_PAGEOBJECT, m [6]float64, depth int) (float64, error) {
	typ, err := p.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: obj})
	if err != nil {
		return 0, fmt.Errorf("pdf: object type: %w", err)
	}
	switch typ.Type {
	case enums.FPDF_PAGEOBJ_IMAGE:
		b, err := p.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: obj})
		if err != nil {
			return 0, fmt.Errorf("pdf: object bounds: %w", err)
		}
		// Width and height after the matrix: the bounds are an axis-aligned box.
		w := float64(b.Right-b.Left) * math.Hypot(m[0], m[1])
		h := float64(b.Top-b.Bottom) * math.Hypot(m[2], m[3])
		return math.Abs(w * h), nil
	case enums.FPDF_PAGEOBJ_FORM:
		if depth >= maxFormDepth {
			return 0, nil
		}
		fm, err := p.FPDFPageObj_GetMatrix(&requests.FPDFPageObj_GetMatrix{PageObject: obj})
		if err != nil {
			return 0, fmt.Errorf("pdf: form matrix: %w", err)
		}
		f := fm.Matrix
		inner := multiply([6]float64{float64(f.A), float64(f.B), float64(f.C), float64(f.D), float64(f.E), float64(f.F)}, m)
		n, err := p.FPDFFormObj_CountObjects(&requests.FPDFFormObj_CountObjects{PageObject: obj})
		if err != nil {
			return 0, fmt.Errorf("pdf: count form objects: %w", err)
		}
		var area float64
		for i := 0; i < n.Count; i++ {
			c, err := p.FPDFFormObj_GetObject(&requests.FPDFFormObj_GetObject{PageObject: obj, Index: uint64(i)})
			if err != nil {
				return 0, fmt.Errorf("pdf: form object: %w", err)
			}
			a, err := imageArea(p, c.PageObject, inner, depth+1)
			if err != nil {
				return 0, err
			}
			area += a
		}
		return area, nil
	}
	return 0, nil
}

// multiply returns the matrix that applies a, then b.
func multiply(a, b [6]float64) [6]float64 {
	return [6]float64{
		a[0]*b[0] + a[1]*b[2], a[0]*b[1] + a[1]*b[3],
		a[2]*b[0] + a[3]*b[2], a[2]*b[1] + a[3]*b[3],
		a[4]*b[0] + a[5]*b[2] + b[4], a[4]*b[1] + a[5]*b[3] + b[5],
	}
}

// RenderPage renders page n (1-based) as a JPEG whose long side is
// limits.PageRenderLongSide pixels, whatever the page's physical size.
func (d *Doc) RenderPage(ctx context.Context, n int) (data []byte, w, h int, err error) {
	err = d.render(ctx, n, fitPage, func(img image.Image) error {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return fmt.Errorf("pdf: encode: %w", err)
		}
		data, w, h = buf.Bytes(), img.Bounds().Dx(), img.Bounds().Dy()
		return nil
	})
	if err != nil {
		return nil, 0, 0, err
	}
	return data, w, h, nil
}

// PageJPEGs is RenderPage for reading: a tall page comes as slices, top to
// bottom.
func (d *Doc) PageJPEGs(ctx context.Context, n int) (slices [][]byte, err error) {
	var tall bool
	size := func(pw, ph float64) (int, int) {
		// Hundredths of a point keep the shape when rounded to whole numbers.
		w, h := int(pw*100), int(ph*100)
		if tall = w > 0 && imaging.Tall(w, h); tall {
			return imaging.SliceSize(w, h, tallPageWidth)
		}
		return fitPage(pw, ph)
	}
	err = d.render(ctx, n, size, func(img image.Image) error {
		if tall {
			slices, err = imaging.Slices(img, img.Bounds().Dx())
			return err
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return fmt.Errorf("pdf: encode: %w", err)
		}
		slices = [][]byte{buf.Bytes()}
		return nil
	})
	return slices, err
}

func fitPage(pw, ph float64) (int, int) { return fitLongSide(pw, ph, limits.PageRenderLongSide) }

// ViewPage renders page n for the screen, sized by imaging.ViewSize.
func (d *Doc) ViewPage(ctx context.Context, n int, large bool) (data []byte, err error) {
	size := func(pw, ph float64) (int, int) {
		if pw <= 0 || ph <= 0 {
			return 0, 0
		}
		if !large && 5*pw >= 2*ph {
			return fitPage(pw, ph)
		}
		return imaging.ViewSize(pw, ph, large)
	}
	err = d.render(ctx, n, size, func(img image.Image) error {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return fmt.Errorf("pdf: encode: %w", err)
		}
		data = buf.Bytes()
		return nil
	})
	return data, err
}

// render draws page n at the size that size gives for its size in points, and
// hands the picture, valid only during the call, to draw.
func (d *Doc) render(ctx context.Context, n int, size func(pw, ph float64) (int, int), draw func(image.Image) error) error {
	return d.use(ctx, n, func(p pdfium.Pdfium, pg requests.Page) error {
		points, err := p.GetPageSize(&requests.GetPageSize{Page: pg})
		if err != nil {
			return fmt.Errorf("pdf: page size: %w", err)
		}
		w, h := size(points.Width, points.Height)
		if w == 0 {
			return fmt.Errorf("%w: page %d has no size", ErrInvalid, n)
		}
		r, err := p.RenderPageInPixels(&requests.RenderPageInPixels{Page: pg, Width: w, Height: h})
		if err != nil {
			return fmt.Errorf("pdf: render: %w", err)
		}
		defer r.Cleanup()
		return draw(r.Result.RenderedImage)
	})
}

// fitLongSide scales a page of pw x ph points so its long side is side pixels.
func fitLongSide(pw, ph float64, side int) (w, h int) {
	if pw <= 0 || ph <= 0 {
		return 0, 0
	}
	long := max(pw, ph)
	scale := float64(side) / long
	w, h = max(1, int(pw*scale+0.5)), max(1, int(ph*scale+0.5))
	return min(w, side), min(h, side)
}

// Close closes the document. It is safe to call after the engine closed.
func (d *Doc) Close(context.Context) error {
	d.shut.Store(true)
	return nil
}
