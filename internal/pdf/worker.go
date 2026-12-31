package pdf

import (
	"bytes"
	"cmp"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	pdferrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/sandbox"
	"github.com/rossetv/archive/internal/textcheck"
)

const (
	jpegQuality = 80
	lineHyphen  = "\x02"
	// tallPageWidth is the width an upright A4 page renders at, the width its
	// text is read at, kept for a page too tall to hold its long side.
	tallPageWidth = 1130
	instanceWait  = 30 * time.Second
	// memoryLimit caps pdfium's WebAssembly memory: a 2000 px render needs tens
	// of MiB, and a hostile PDF must not grow it towards 4 GiB inside the 768 MB
	// container.
	memoryLimit = 256 << 20
	// goMemoryLimit makes Go collect its garbage once it holds 64 MiB beside
	// that memory.
	goMemoryLimit = memoryLimit + 64<<20
)

// An init, so that every program with this package can be its own child, the
// test binaries among them.
func init() {
	if dir, ok := os.LookupEnv(childEnv); ok {
		work(dir, os.Stdin, os.Stdout)
		os.Exit(0)
	}
}

// worker is the child's side: one pdfium instance.
type worker struct {
	inst pdfium.Pdfium
	mem  memory
	open func(path string) (*os.File, error) // takeFile, or a test's os.Open
	sink func() (*os.File, error)            // takes where an unlocked copy goes
}

// memory is pdfium's. An image pdfium has no memory for is left out of the
// picture without an error, so memory remembers that it was refused.
type memory struct {
	buf   []byte
	short bool
}

// Allocate reserves the memory whole: it takes room only as it is used, and
// never has to be copied to grow.
func (m *memory) Allocate(_, _ uint64) experimental.LinearMemory {
	m.buf = make([]byte, memoryLimit)
	return m
}

func (m *memory) Reallocate(size uint64) []byte {
	if size > memoryLimit {
		m.short = true
		return nil
	}
	return m.buf[:size]
}

func (m *memory) Free() { m.buf = nil }

// work answers requests until in ends, which ends the process even in the
// middle of a page: the parent is gone. It also ends once pdfium breaks.
func work(cacheDir string, in io.Reader, out io.Writer) {
	// pdfium holds its thread until it is done with a page.
	runtime.GOMAXPROCS(max(2, runtime.GOMAXPROCS(0)))
	debug.SetMemoryLimit(goMemoryLimit)
	requests := make(chan request)
	go func() {
		for dec := gob.NewDecoder(in); ; {
			var q request
			if dec.Decode(&q) != nil {
				os.Exit(0)
			}
			requests <- q
		}
	}()
	w := worker{open: takeFile, sink: func() (*os.File, error) { return takeFile("copy") }}
	var ready answer
	err := w.start(cacheDir)
	if err != nil {
		ready.setErr(err)
	}
	// Only now: loading pdfium needs the cache folder.
	sandbox.Enter()
	if imaging.SendAnswer(out, ready, nil) != nil || err != nil {
		return
	}
	for q := range requests {
		a, err := w.do(q)
		if err != nil {
			a = answer{}
			a.setErr(err)
		}
		if imaging.SendAnswer(out, a, a.images) != nil || errors.Is(err, ErrFailed) || w.mem.short {
			return
		}
		// A collection that began by itself would stop the watch on in too, until
		// pdfium is done with the next page.
		runtime.GC()
	}
}

// start loads pdfium.
func (w *worker) start(cacheDir string) error {
	var pool pdfium.Pool
	var err error
	if cacheDir != "" {
		if pool, err = w.startWithFolderCache(cacheDir); err != nil {
			slog.Warn("pdf: compiled-code cache unusable, compiling at every start", "err", err)
			pool = nil
		}
	}
	if pool == nil {
		if pool, err = w.initPool(wazero.NewCompilationCache()); err != nil {
			return err
		}
	}
	w.inst, err = pool.GetInstance(instanceWait)
	return err
}

// initPool loads pdfium with the compiler, not the interpreter: it runs pdfium
// about a hundred times faster, and with a cache folder its start costs little.
func (w *worker) initPool(cache wazero.CompilationCache) (pdfium.Pool, error) {
	return webassembly.Init(webassembly.Config{
		Context: experimental.WithMemoryAllocator(context.Background(), &w.mem),
		Stdout:  io.Discard, // the child's own carries its answers
		// pdfium is handed its document, so it needs no folder; the default is all.
		FSConfig: wazero.NewFSConfig(),
		MinIdle:  1, MaxIdle: 1, MaxTotal: 1,
		RuntimeConfig: wazero.NewRuntimeConfig().
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
			WithCompilationCache(cache),
	})
}

// startWithFolderCache loads pdfium through the cache folder. A damaged entry
// makes every start fail and wazero never deletes it, so the folder is removed
// and the start tried once more. Older wazero folders beside it are removed.
func (w *worker) startWithFolderCache(cacheDir string) (pdfium.Pool, error) {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		var c wazero.CompilationCache
		if c, err = wazero.NewCompilationCacheWithDir(cacheDir); err != nil {
			return nil, err
		}
		var pool pdfium.Pool
		if pool, err = w.initPool(c); err == nil {
			pruneOldCaches(cacheDir)
			return pool, nil
		}
		_ = c.Close(context.Background())
		slog.Warn("pdf: compiled-code cache damaged, rebuilding it", "err", err)
		if name, nerr := currentCacheFolder(cacheDir); nerr == nil {
			_ = os.RemoveAll(filepath.Join(cacheDir, name))
		}
	}
	return nil, err
}

// currentCacheFolder is the name of the folder wazero uses for this build; it
// is read from a throwaway cache inside the cache folder (the one place known
// to be writable) because wazero does not export it.
func currentCacheFolder(cacheDir string) (string, error) {
	tmp, err := os.MkdirTemp(cacheDir, ".name-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	c, err := wazero.NewCompilationCacheWithDir(tmp)
	if err != nil {
		return "", err
	}
	_ = c.Close(context.Background())
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) != 1 {
		return "", fmt.Errorf("pdf: cache folder name not found: %v", err)
	}
	return entries[0].Name(), nil
}

// pruneOldCaches removes the folders of other wazero versions, which are never
// used again and weigh about 20 MiB each.
func pruneOldCaches(cacheDir string) {
	cur, err := currentCacheFolder(cacheDir)
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(cacheDir)
	for _, ent := range entries {
		if ent.IsDir() && ent.Name() != cur && strings.HasPrefix(ent.Name(), "wazero-") {
			_ = os.RemoveAll(filepath.Join(cacheDir, ent.Name()))
		}
	}
}

// check passes an ordinary error through. After a trap, a panic or a failed
// allocation the instance's memory cannot be trusted and every later call on it
// fails or draws nothing, so the child ends itself on an ErrFailed.
func check(err error) error {
	if err == nil || errors.Is(err, ErrFailed) || !broke(err) {
		return err
	}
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

// do loads the file for one request only: a document keeps what it has drawn
// in pdfium's memory until it is unloaded.
func (w *worker) do(q request) (a answer, err error) {
	f, err := w.open(q.Path)
	if err == nil {
		defer func() { _ = f.Close() }()
	}
	// Taken whatever became of the PDF, so that none waits for the next request,
	// and closed before the answer goes: the parent reads it to its end.
	var copyTo *os.File
	if q.Op == opUnlock {
		out, serr := w.sink()
		if serr == nil {
			copyTo = out
			defer func() { _ = out.Close() }()
		}
		err = cmp.Or(err, serr)
	}
	if err != nil {
		return a, fmt.Errorf("%w: %v", ErrUnread, err)
	}
	src := &source{File: f}
	defer func() {
		if src.err != nil && (!errors.Is(err, ErrFailed) || errors.Is(err, errShort)) {
			err = fmt.Errorf("%w: %v", ErrUnread, src.err)
		}
	}()
	doc, err := w.load(src, q.Password)
	if err != nil {
		return a, err
	}
	defer func() {
		if errors.Is(err, ErrFailed) {
			return
		}
		_, cerr := w.inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc})
		if err == nil {
			err = check(cerr)
		}
	}()
	pg := requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: q.Page - 1}}
	// A page that cannot be flattened is taken as it stands, but not for a look,
	// which adds the notes itself.
	added := false
	if !q.Plain && !q.Op.ofDocument() && q.Op != opLook {
		added, err = addNotes(w.inst, pg)
		if err = check(err); errors.Is(err, ErrFailed) {
			return a, err
		}
	}
	switch q.Op {
	case opCount, opFits:
		a.Pages, err = w.pageCount(doc)
	case opUnlock:
		if a.Pages, err = w.pageCount(doc); err == nil {
			err = w.save(doc, copyTo)
		}
	case opLook:
		a.Look, err = w.look(pg, q.Plain)
	case opText:
		var r *responses.GetPageText
		if r, err = w.inst.GetPageText(&requests.GetPageText{Page: pg}); err != nil {
			err = fmt.Errorf("pdf: page text: %w", err)
		} else {
			// pdfium gives the hyphen that ends a line as U+0002.
			text := strings.ReplaceAll(r.Text, lineHyphen, "-")
			a.Text = Text{textcheck.Cut(text, limits.MaxPageTextBytes), len(text), added}
		}
	case opHasImage:
		a.HasImage, err = hasImage(w.inst, pg)
	case opSizes:
		a.Sizes, err = w.pageSizes(doc)
	case opFind:
		a.Box, a.Found, err = find(w.inst, pg, q.Find)
	case opImageSize:
		a.Width, a.Height, err = imageSize(w.inst, pg)
	default:
		// pdfium is sound, so a page it will not draw never will be.
		if a, err = w.draw(q, pg); err != nil && !broke(err) {
			err = fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	switch err = check(err); {
	// pdfium leaves out of the copy what it had no memory for, and says nothing.
	case w.mem.short && q.Op == opUnlock:
		err = fmt.Errorf("%w: it needs more memory than there is", errShort)
	case w.mem.short && !errors.Is(err, ErrFailed):
		err = fmt.Errorf("%w: the page needs more memory than there is", ErrFailed)
	}
	return a, err
}

// source is a PDF's file. pdfium takes a part it cannot read for a broken file,
// or leaves it out, so source remembers a read that failed.
type source struct {
	*os.File
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.File.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}

func (w *worker) load(src *source, password string) (references.FPDF_DOCUMENT, error) {
	info, err := src.Stat()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnread, err)
	}
	if info.Size() == 0 {
		return "", ErrInvalid
	}
	d, err := w.inst.OpenDocument(&requests.OpenDocument{FileReader: src, FileReaderSize: info.Size(), Password: &password})
	if err != nil {
		// Not ErrSecurity, a lock of a kind no password opens.
		if errors.Is(err, pdferrors.ErrPassword) {
			return "", ErrEncrypted
		}
		if err = check(err); errors.Is(err, ErrFailed) {
			return "", err
		}
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return d.Document, nil
}

// pageCount is the number of pages of a loaded document, an error if it is one
// that cannot be read.
func (w *worker) pageCount(doc references.FPDF_DOCUMENT) (int, error) {
	count, err := w.inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc})
	if err = check(err); errors.Is(err, ErrFailed) {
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

// pageSizes is what Doc.PageSizes reports.
func (w *worker) pageSizes(doc references.FPDF_DOCUMENT) ([]Size, error) {
	count, err := w.pageCount(doc)
	if err != nil {
		return nil, err
	}
	sizes := make([]Size, count)
	for i := range sizes {
		r, err := w.inst.FPDF_GetPageSizeByIndex(&requests.FPDF_GetPageSizeByIndex{Document: doc, Index: i})
		if err != nil {
			if broke(err) {
				return nil, err
			}
			continue // one page without a size does not cost the others theirs
		}
		sizes[i] = Size{r.Width, r.Height}
	}
	return sizes, nil
}

// minScanShare is the share of the page that images must cover for the page
// to count as a scan; a logo, stamp or signature covers far less.
const minScanShare = 0.5

// maxFormDepth bounds how deep HasImage follows forms inside forms.
const maxFormDepth = 4

// hasImage is what Doc.HasImage reports.
func hasImage(p pdfium.Pdfium, pg requests.Page) (bool, error) {
	size, err := p.GetPageSize(&requests.GetPageSize{Page: pg})
	if err != nil {
		return false, fmt.Errorf("pdf: page size: %w", err)
	}
	count, err := p.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: pg})
	if err != nil {
		return false, fmt.Errorf("pdf: count objects: %w", err)
	}
	var area float64
	for i := 0; i < count.Count; i++ {
		obj, err := p.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: pg, Index: i})
		if err != nil {
			return false, fmt.Errorf("pdf: page object: %w", err)
		}
		a, err := imageArea(p, obj.PageObject, [6]float64{1, 0, 0, 1, 0, 0}, 0)
		if err != nil {
			return false, err
		}
		area += a
	}
	return size.Width > 0 && size.Height > 0 && area >= minScanShare*size.Width*size.Height, nil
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

// imageSize is what Doc.ImageSize reports.
func imageSize(p pdfium.Pdfium, pg requests.Page) (w, h int, err error) {
	err = eachImage(p, pg, func(iw, ih int) {
		if iw*ih > w*h {
			w, h = iw, ih
		}
	})
	return w, h, err
}

// eachImage gives see the size in pixels of every image on the page, those
// inside forms too.
func eachImage(p pdfium.Pdfium, pg requests.Page, see func(w, h int)) error {
	count, err := p.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: pg})
	if err != nil {
		return fmt.Errorf("pdf: count objects: %w", err)
	}
	for i := 0; i < count.Count; i++ {
		obj, err := p.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: pg, Index: i})
		if err != nil {
			return fmt.Errorf("pdf: page object: %w", err)
		}
		if err = imagesUnder(p, obj.PageObject, see, 0); err != nil {
			return err
		}
	}
	return nil
}

// imagesUnder is eachImage for the images in or under obj.
func imagesUnder(p pdfium.Pdfium, obj references.FPDF_PAGEOBJECT, see func(w, h int), depth int) error {
	typ, err := p.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: obj})
	if err != nil {
		return fmt.Errorf("pdf: object type: %w", err)
	}
	switch typ.Type {
	case enums.FPDF_PAGEOBJ_IMAGE:
		s, err := p.FPDFImageObj_GetImagePixelSize(&requests.FPDFImageObj_GetImagePixelSize{ImageObject: obj})
		if err != nil {
			return fmt.Errorf("pdf: image size: %w", err)
		}
		see(int(s.Width), int(s.Height))
	case enums.FPDF_PAGEOBJ_FORM:
		if depth >= maxFormDepth {
			return nil
		}
		n, err := p.FPDFFormObj_CountObjects(&requests.FPDFFormObj_CountObjects{PageObject: obj})
		if err != nil {
			return fmt.Errorf("pdf: count form objects: %w", err)
		}
		for i := 0; i < n.Count; i++ {
			c, err := p.FPDFFormObj_GetObject(&requests.FPDFFormObj_GetObject{PageObject: obj, Index: uint64(i)})
			if err != nil {
				return fmt.Errorf("pdf: form object: %w", err)
			}
			if err = imagesUnder(p, c.PageObject, see, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// multiply returns the matrix that applies a, then b.
func multiply(a, b [6]float64) [6]float64 {
	return [6]float64{
		a[0]*b[0] + a[1]*b[2], a[0]*b[1] + a[1]*b[3],
		a[2]*b[0] + a[3]*b[2], a[2]*b[1] + a[3]*b[3],
		a[4]*b[0] + a[5]*b[2] + b[4], a[4]*b[1] + a[5]*b[3] + b[5],
	}
}

// draw draws a page as the pictures q asks for.
func (w *worker) draw(q request, pg requests.Page) (a answer, err error) {
	points, err := w.inst.GetPageSize(&requests.GetPageSize{Page: pg})
	if err != nil {
		return a, fmt.Errorf("pdf: page size: %w", err)
	}
	if points.Width <= 0 || points.Height <= 0 {
		return a, errors.New("the page has no size")
	}
	width, height, tall := drawSize(q, points.Width, points.Height)
	r, err := w.inst.RenderPageInPixels(&requests.RenderPageInPixels{Page: pg, Width: width, Height: height,
		// Without it every image of the page is kept decoded until all are drawn.
		RenderFlags: enums.FPDF_RENDER_FLAG_RENDER_LIMITEDIMAGECACHE})
	if err != nil {
		return a, fmt.Errorf("pdf: render: %w", err)
	}
	defer r.Cleanup()
	img := r.Result.RenderedImage
	b := img.Bounds()
	a.Width, a.Height = b.Dx(), b.Dy()
	switch {
	case tall:
		a.images, err = imaging.Slices(img, b.Dx())
	case q.Op == opThumb:
		if sub, ok := img.(interface {
			SubImage(image.Rectangle) image.Image
		}); ok {
			img = sub.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+min(b.Dy(), imaging.ThumbHeight(b.Dx()))))
		}
		var data []byte
		data, err = imaging.EncodeThumb(img)
		a.images = [][]byte{data}
	default:
		var buf bytes.Buffer
		if err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			err = fmt.Errorf("pdf: encode: %w", err)
		}
		a.images = [][]byte{buf.Bytes()}
	}
	return a, err
}

// drawSize is the size in pixels to draw a page of pw x ph points at, and
// whether it is to be cut into slices.
func drawSize(q request, pw, ph float64) (w, h int, tall bool) {
	if q.Width > 0 {
		w, h = imaging.WidthSize(pw, ph, q.Width)
		return w, h, false
	}
	switch q.Op {
	case opThumb:
		// The area bound keeps a page a few points wide and metres long small.
		w, h = imaging.WidthSize(pw, ph, limits.ThumbWidth)
		return w, h, false
	case opRead:
		// Hundredths of a point keep the shape when rounded to whole numbers.
		if w, h := int(pw*100), int(ph*100); w > 0 && imaging.Tall(w, h) {
			w, h = imaging.SliceSize(w, h, tallPageWidth)
			return w, h, true
		}
	case opLarge:
		w, h = imaging.ViewSize(pw, ph, true)
		return w, h, false
	case opView:
		if 5*pw < 2*ph {
			w, h = imaging.ViewSize(pw, ph, false)
			return w, h, false
		}
	}
	w, h = fitLongSide(pw, ph, limits.PageRenderLongSide)
	return w, h, false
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
