// Package pdf reads PDFs through pdfium, run as WebAssembly in a child process
// of the same program. A child serves one file: it starts on first use and is
// ended when another file is asked for or after an idle period, so an idle
// server holds none of its memory, and it is killed when a file breaks it or
// takes too long: wazero can interrupt a running module, but code compiled for
// that draws a scan more than four times slower.
package pdf

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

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
	// ErrUnread means the file could not be read this time, which says nothing of
	// what is in it.
	ErrUnread = errors.New("pdf: the file could not be read")
	// ErrClosed means the document's engine was closed under it.
	ErrClosed = errors.New("pdf: document closed")
	// ErrFailed means the engine broke down during the call. Its process has
	// been ended, so the next call runs on a new one.
	ErrFailed = errors.New("pdf: the page engine failed")
	// ErrTooSlow is the ErrFailed of a page that ran past its time, or that
	// rests because it did so lately.
	ErrTooSlow = fmt.Errorf("%w: the page takes too long", ErrFailed)
)

// Engine runs pdfium in a child process, started lazily and ended when idle.
type Engine struct {
	idle     time.Duration
	cacheDir string
	sem      imaging.Heavy // held for every pdfium call: one heavy decode at a time

	start func(cacheDir string) (*child, error) // startChild, or a test's stand-in

	// Fields below are guarded by holding sem.
	child  *child
	file   string                // the one file child is given
	worked time.Duration         // on requests so far, waiting and starting left out
	rests  map[task]imaging.Rest // of work that ran too long
	closed int                   // times Close has run; a document from before the last is closed
	timer  *time.Timer
}

// task names what was asked of a page: one drawing of it may be slow and the
// others not.
type task struct {
	path string
	page int // 0 for the opening of the file, wholeFile for any
	op   op
}

const wholeFile = -1

// ofFile is the work whose rest rests w too. Zoomed pages, the slowest there
// are, count apart from all else.
func (w task) ofFile() task {
	if w.op != opLarge {
		w.op = opCount
	}
	return task{w.path, wholeFile, w.op}
}

// Option configures an Engine.
type Option func(*Engine)

// WithIdle sets how long the engine stays loaded with no work.
func WithIdle(d time.Duration) Option { return func(e *Engine) { e.idle = d } }

// WithCacheDir keeps the compiled pdfium module in dir rather than in the
// user's cache folder. Compiling takes seconds and a few hundred MB; loading it
// back takes tens of milliseconds, so the engine can be ended whenever it is
// not needed.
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
	e := &Engine{idle: limits.PdfiumIdleClose, sem: imaging.NewHeavy(), start: startChild, rests: map[task]imaging.Rest{}}
	if dir, err := os.UserCacheDir(); err == nil {
		e.cacheDir = filepath.Join(dir, "archive-pdfium")
	}
	for _, o := range opts {
		o(e)
	}
	// Created once and stopped, so onIdle can Reset it without holding sem.
	e.timer = time.AfterFunc(e.idle, e.onIdle)
	e.timer.Stop()
	e.sem.BeforePhoto(e.stop)
	return e
}

func (e *Engine) acquire(ctx context.Context) error { return e.sem.Acquire(ctx) }

// release lets the next caller in and arms the idle timer.
func (e *Engine) release() {
	if e.child != nil {
		e.timer.Reset(e.idle)
	}
	e.sem.Release()
}

func (e *Engine) onIdle() {
	if !e.sem.TryAcquire() {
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
	return e.child != nil
}

// stop ends the child process, if there is one. The caller holds sem.
func (e *Engine) stop() {
	e.timer.Stop()
	if e.child != nil {
		e.child.end()
		e.child = nil
	}
}

// ask has pdfium do q, starting it if needed. The caller holds sem.
func (e *Engine) ask(ctx context.Context, q request) (answer, error) {
	w := task{q.Path, q.Page, q.Op}
	if e.refused(w) {
		return answer{}, ErrTooSlow
	}
	if e.file != q.Path {
		e.stop()
	}
	for {
		fresh := e.child == nil
		if fresh {
			c, err := e.start(e.cacheDir)
			if err != nil {
				return answer{}, fmt.Errorf("pdf: start pdfium: %w", err)
			}
			e.child, e.file = c, q.Path
		}
		c, began := e.child, time.Now()
		a, err := c.ask(ctx, q)
		took := time.Since(began)
		e.worked += took
		if c.broken {
			e.stop()
		}
		long := took > limits.PdfiumCallTime/2
		if c.broken && long {
			e.rests[w] = e.rests[w].After(1)
			e.rests[w.ofFile()] = e.rests[w.ofFile()].After(limits.PdfiumSlowPages)
		}
		// Something else may have ended the process, while it was idle even.
		if c.lost && !fresh && !long && ctx.Err() == nil {
			continue
		}
		return a, err
	}
}

// refused reports whether w rests, by itself or with its file. The caller holds
// sem.
func (e *Engine) refused(w task) bool {
	for k, r := range e.rests {
		if r.Stale() {
			delete(e.rests, k)
		}
	}
	return e.rests[w].Resting() || e.rests[w.ofFile()].Resting()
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
// The engine holds the file only for the length of one call, however many
// documents are open.
type Doc struct {
	e      *Engine
	path   string
	closed int // the engine's count when the document was opened
	shut   atomic.Bool
	worked atomic.Int64 // nanoseconds
	Pages  int
}

// Worked is how long the engine has worked on the document since it was opened,
// without the time its calls waited for others.
func (d *Doc) Worked() time.Duration { return time.Duration(d.worked.Load()) }

// Open opens the PDF at path. It returns ErrEncrypted, ErrTooManyPages or
// ErrInvalid for the files that are no use, ErrUnread for one that cannot be
// read now, fs.ErrNotExist for one that is gone, and ErrFailed for one that
// breaks the engine or takes too long.
func (e *Engine) Open(ctx context.Context, path string) (*Doc, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	if err := e.acquire(ctx); err != nil {
		return nil, err
	}
	defer e.release()
	before := e.worked
	a, err := e.ask(ctx, request{Op: opCount, Path: path})
	if err != nil {
		return nil, err
	}
	d := &Doc{e: e, path: path, closed: e.closed, Pages: a.Pages}
	d.worked.Store(int64(e.worked - before))
	return d, nil
}

// use has the engine do q, on a page of the document.
func (d *Doc) use(ctx context.Context, q request) (answer, error) {
	if q.Page < 1 || q.Page > d.Pages {
		return answer{}, fmt.Errorf("pdf: page %d out of range 1..%d", q.Page, d.Pages)
	}
	if err := d.e.acquire(ctx); err != nil {
		return answer{}, err
	}
	defer d.e.release()
	if d.shut.Load() || d.closed != d.e.closed {
		return answer{}, ErrClosed
	}
	q.Path = d.path
	before := d.e.worked
	defer func() { d.worked.Add(int64(d.e.worked - before)) }()
	return d.e.ask(ctx, q)
}

// Size is a page's width and height as displayed, in points.
type Size struct{ W, H float64 }

// PageSizes returns the size of every page, in order, without reading the pages
// themselves. A page whose size cannot be told is zero.
func (d *Doc) PageSizes(ctx context.Context) ([]Size, error) {
	// Every document has a page 1; the answer covers them all.
	a, err := d.use(ctx, request{Op: opSizes, Page: 1})
	return a.Sizes, err
}

// Text is the text layer of a page, cut at limits.MaxPageTextBytes, and the
// bytes the page holds.
type Text struct {
	Kept string
	Size int
}

// PageText returns the text layer of page n (1-based); empty for a scan.
func (d *Doc) PageText(ctx context.Context, n int) (Text, error) {
	a, err := d.use(ctx, request{Op: opText, Page: n})
	return a.Text, err
}

// HasImage reports whether the images of page n, including those inside form
// objects, cover at least half the page, as a scanned page does whatever its
// text layer says.
func (d *Doc) HasImage(ctx context.Context, n int) (bool, error) {
	a, err := d.use(ctx, request{Op: opHasImage, Page: n})
	return a.HasImage, err
}

// RenderPage renders page n (1-based) as a JPEG whose long side is
// limits.PageRenderLongSide pixels, whatever the page's physical size.
func (d *Doc) RenderPage(ctx context.Context, n int) (data []byte, w, h int, err error) {
	a, err := d.use(ctx, request{Op: opRender, Page: n})
	return a.image(), a.Width, a.Height, err
}

// PageJPEGs is RenderPage for reading: a tall page comes as slices, top to
// bottom.
func (d *Doc) PageJPEGs(ctx context.Context, n int) ([][]byte, error) {
	a, err := d.use(ctx, request{Op: opRead, Page: n})
	return a.Images, err
}

// ViewPage renders page n for the screen, sized by imaging.ViewSize.
func (d *Doc) ViewPage(ctx context.Context, n int, large bool) ([]byte, error) {
	op := opView
	if large {
		op = opLarge
	}
	a, err := d.use(ctx, request{Op: op, Page: n})
	return a.image(), err
}

// ViewPageAt renders page n for the screen, sized by imaging.WidthSize.
func (d *Doc) ViewPageAt(ctx context.Context, n, width int) ([]byte, error) {
	op := opView
	// A wide page is as slow as a zoomed one, and rests as one.
	if width > limits.PageRenderLongSide {
		op = opLarge
	}
	a, err := d.use(ctx, request{Op: op, Page: n, Width: width})
	return a.image(), err
}

// Close closes the document. It is safe to call after the engine closed.
func (d *Doc) Close(context.Context) error {
	d.shut.Store(true)
	return nil
}
