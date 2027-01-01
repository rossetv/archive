// Package pdf reads PDFs through pdfium, run as WebAssembly in a child process
// of the same program. A child serves one file: another file gets another, one
// or two of which are kept started, so that it need not wait. All are ended
// after an idle period, so an idle server holds none of their memory, and a
// child is killed when its file breaks it or takes too long: wazero can
// interrupt a running module, but code compiled for that draws a scan more than
// four times slower.
package pdf

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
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
	// errNotes is the ErrFailed of adding a page's notes, without which the page
	// may still be read.
	errNotes = fmt.Errorf("%w: adding notes", ErrFailed)
	// errLost is the ErrFailed of a process that ended without an answer.
	errLost = fmt.Errorf("%w: its process ended", ErrFailed)
	// errResting is the ErrTooSlow of work refused without being tried.
	errResting = fmt.Errorf("%w: resting", ErrTooSlow)
)

// Engine runs pdfium in a child process, started lazily and ended when idle.
type Engine struct {
	idle     time.Duration
	cacheDir string
	sem      imaging.Heavy // held for every pdfium call: one heavy decode at a time

	start func(cacheDir string) (*child, error) // startChild, or a test's stand-in
	slow  atomic.Bool                           // the last start took too long to keep a spare

	waiting atomic.Int32 // callers waiting for sem

	mu    sync.Mutex
	kept  *time.Timer // set while sem is kept for the next call on turn
	turn  string      // the file sem was last taken for
	since time.Time   // when it was

	// Fields below are guarded by holding sem.
	child  *child
	spares []chan *child           // each gives a process started for a file to come, nil if it failed
	file   string                  // the one file child is given
	worked time.Duration           // on requests so far, waiting and starting left out
	rests  map[task]imaging.Rest   // of work that ran too long
	bare   map[string]imaging.Rest // of the notes of files that take too long to add
	closed int                     // times Close has run; a document from before the last is closed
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
	e := &Engine{idle: limits.PdfiumIdleClose, sem: imaging.NewHeavy(), start: startChild, rests: map[task]imaging.Rest{}, bare: map[string]imaging.Rest{}}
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

const (
	// keepTurn is how long a file keeps its turn for its next call, which mostly
	// comes at once: changing file costs a process.
	keepTurn = 5 * time.Millisecond
	// maxTurn is how long a file's turn lasts before others are let in.
	maxTurn = 50 * time.Millisecond
	// maxSpares is how many processes wait for files to come, at some 50 MB each.
	maxSpares = 2
)

// acquire waits for the turn of the file at path, which goes on if it has it.
func (e *Engine) acquire(ctx context.Context, path string) error {
	if e.leave(path, false) {
		return nil
	}
	e.waiting.Add(1)
	err := e.sem.Acquire(ctx)
	e.waiting.Add(-1)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.turn, e.since = path, time.Now()
	return nil
}

// leave ends the keeping of the turn for path, and reports whether it was kept.
// Unless free is set, the caller then has the turn.
func (e *Engine) leave(path string, free bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.kept == nil || e.turn != path {
		return false
	}
	e.kept.Stop()
	e.kept = nil
	if free {
		e.sem.Release()
	}
	return true
}

// release arms the idle timer and lets the next caller in, a little later when
// more is to come for the same file.
func (e *Engine) release(more bool) {
	if e.child != nil || len(e.spares) > 0 {
		e.timer.Reset(e.idle)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !more || time.Since(e.since) >= maxTurn {
		e.sem.Release()
		return
	}
	var t *time.Timer
	t = time.AfterFunc(keepTurn, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.kept == t {
			e.kept = nil
			e.sem.Release()
		}
	})
	e.kept = t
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
	return e.child != nil || len(e.spares) > 0
}

// stop ends the child process and the spares, if there are any. The caller holds
// sem.
func (e *Engine) stop() {
	e.timer.Stop()
	e.drop()
	for _, spare := range e.spares {
		if c := <-spare; c != nil {
			c.end()
		}
	}
	e.spares = nil
}

// drop ends the child process, if there is one. The caller holds sem.
func (e *Engine) drop() {
	if e.child != nil {
		e.child.end()
		e.child = nil
	}
}

// load starts a process, which a machine that has to compile pdfium for it
// takes seconds and much memory for: no spares are started there.
func (e *Engine) load() (*child, error) {
	began := time.Now()
	c, err := e.start(e.cacheDir)
	e.slow.Store(time.Since(began) > time.Second)
	return c, err
}

// next takes a spare, or starts a process when there is none or it failed.
// The caller holds sem.
func (e *Engine) next(ctx context.Context) (c *child, wasSpare bool, err error) {
	if len(e.spares) > 0 {
		select {
		case c = <-e.spares[0]:
			e.spares = e.spares[1:]
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	if c != nil {
		return c, true, nil
	}
	c, err = e.load()
	return c, false, err
}

// prepare starts a process for the next file while this one is worked on, and
// more when callers are waiting. The caller holds sem.
func (e *Engine) prepare() {
	if e.slow.Load() {
		return
	}
	for len(e.spares) < min(1+int(e.waiting.Load()), maxSpares) {
		spare := make(chan *child, 1)
		e.spares = append(e.spares, spare)
		go func() {
			c, err := e.load()
			if err != nil {
				slog.Warn("pdf: start a spare process", "err", err)
			}
			spare <- c
		}()
	}
}

// ask has pdfium do q, starting it if needed. The caller holds sem.
func (e *Engine) ask(ctx context.Context, q request) (answer, error) {
	w := task{q.Path, q.Page, q.Op}
	if e.refused(w) {
		return answer{}, errResting
	}
	if e.file != q.Path {
		e.drop()
	}
	notes := !q.Op.ofDocument()
	q.Plain = q.Plain || notes && e.bare[q.Path].Resting()
	// Whether the file was slow lately: once may be the machine's doing.
	_, before := e.rests[w.ofFile()]
	if _, ok := e.bare[q.Path]; ok {
		before = true
	}
	slowNotes := false
	for again := false; ; again = true {
		fresh := e.child == nil
		if fresh {
			var c *child
			var spare bool
			var err error
			if again {
				c, err = e.load()
			} else {
				c, spare, err = e.next(ctx)
			}
			if err != nil {
				return answer{}, fmt.Errorf("pdf: start pdfium: %w", err)
			}
			e.child, e.file, fresh = c, q.Path, !spare
			// The wait for the process is no part of the file's turn.
			e.mu.Lock()
			e.since = time.Now()
			e.mu.Unlock()
			e.prepare()
		}
		c, began := e.child, time.Now()
		a, err := c.ask(ctx, q)
		took := time.Since(began)
		e.worked += took
		if c.broken {
			e.drop()
		}
		long := took > limits.PdfiumCallTime/2
		noted := notes && !q.Plain
		// Adding the notes of a very large form can take all the time there is. What
		// is asked for is mostly kept, so it goes without them only when the file is
		// slow again, and until then fails as any slow page does.
		if errors.Is(err, ErrTooSlow) && noted && before {
			q.Plain, slowNotes = true, true
			continue
		}
		switch {
		// A page is read again without the notes that broke it, so it does not rest.
		case !c.broken || !long || errors.Is(err, errNotes):
		// Nor does one left by its caller, which may be quick without its notes. That
		// it was slow is remembered.
		case noted && ctx.Err() != nil:
			if !before {
				e.rests[w.ofFile()] = e.rests[w.ofFile()].After(limits.PdfiumSlowPages)
			}
		default:
			e.rests[w] = e.rests[w].After(1)
			e.rests[w.ofFile()] = e.rests[w.ofFile()].After(limits.PdfiumSlowPages)
		}
		// Something else may have ended the process, while it was idle even.
		// Not a copy, which would then hold the first one's beginning twice.
		if c.lost && !fresh && !long && q.Op != opUnlock && ctx.Err() == nil {
			continue
		}
		if slowNotes && err == nil {
			e.bare[q.Path] = e.bare[q.Path].After(1)
			slog.Warn("pdf: a file goes without its notes for now, as adding them takes too long", "file", filepath.Base(q.Path), "page", q.Page)
		}
		return a, err
	}
}

// refused reports whether w rests, by itself or with its file. The caller holds
// sem.
func (e *Engine) refused(w task) bool {
	for path, r := range e.bare {
		if r.Stale() {
			delete(e.bare, path)
		}
	}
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
	plain  map[int]bool // pages read without their notes, guarded by the engine's sem

	password string
}

// Worked is how long the engine has worked on the document since it was opened,
// without the time its calls waited for others.
func (d *Doc) Worked() time.Duration { return time.Duration(d.worked.Load()) }

// Open opens the PDF at path. It returns ErrEncrypted, ErrTooManyPages or
// ErrInvalid for the files that are no use, ErrUnread for one that cannot be
// read now, fs.ErrNotExist for one that is gone, and ErrFailed for one that
// breaks the engine or takes too long.
func (e *Engine) Open(ctx context.Context, path string) (*Doc, error) {
	return e.open(ctx, path, "")
}

// open is Open, of a file that may have a password.
func (e *Engine) open(ctx context.Context, path, password string) (doc *Doc, err error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	if err := e.acquire(ctx, path); err != nil {
		return nil, err
	}
	defer func() { e.release(err == nil) }()
	before := e.worked
	a, err := e.ask(ctx, request{Op: opCount, Path: path, Password: password})
	if err != nil {
		return nil, err
	}
	d := &Doc{e: e, path: path, password: password, closed: e.closed, Pages: a.Pages}
	d.worked.Store(int64(e.worked - before))
	return d, nil
}

// use has the engine do q, on a page of the document.
func (d *Doc) use(ctx context.Context, q request) (a answer, err error) {
	if q.Page < 1 || q.Page > d.Pages {
		return answer{}, fmt.Errorf("pdf: page %d out of range 1..%d", q.Page, d.Pages)
	}
	if err := d.e.acquire(ctx, d.path); err != nil {
		return answer{}, err
	}
	defer func() { d.e.release(err == nil) }()
	if d.shut.Load() || d.closed != d.e.closed {
		return answer{}, ErrClosed
	}
	q.Path, q.Password = d.path, d.password
	before := d.e.worked
	defer func() { d.worked.Add(int64(d.e.worked - before)) }()
	q.Plain = q.Plain || d.plain[q.Page]
	if a, err = d.e.ask(ctx, q); !errors.Is(err, errNotes) {
		return a, err
	}
	if d.plain == nil {
		d.plain = map[int]bool{}
	}
	d.plain[q.Page], q.Plain = true, true
	return d.e.ask(ctx, q)
}

// Size is a page's width and height as displayed, in points.
type Size struct{ W, H float64 }

// PageSizes returns the size of every page, in order, without reading the pages
// themselves. A page whose size cannot be told is zero.
func (d *Doc) PageSizes(ctx context.Context) ([]Size, error) {
	// Asked by the last page, the answer covers them all.
	a, err := d.use(ctx, request{Op: opSizes, Page: d.Pages})
	return a.Sizes, err
}

// Text is the text layer of a page, cut at limits.MaxPageTextBytes, and the
// bytes the page holds. Added says the page shows something put on it: a note,
// a stamp, a filled field.
type Text struct {
	Kept  string
	Size  int
	Added bool
}

// PageText returns the text layer of page n (1-based); empty for a scan.
func (d *Doc) PageText(ctx context.Context, n int) (Text, error) {
	a, err := d.use(ctx, request{Op: opText, Page: n})
	return a.Text, err
}

// OwnText is PageText without what was added to the page.
func (d *Doc) OwnText(ctx context.Context, n int) (Text, error) {
	a, err := d.use(ctx, request{Op: opText, Page: n, Plain: true})
	return a.Text, err
}

// HasImage reports whether the images of page n, including those inside form
// objects, cover at least half the page, as a scanned page does whatever its
// text layer says.
func (d *Doc) HasImage(ctx context.Context, n int) (bool, error) {
	a, err := d.use(ctx, request{Op: opHasImage, Page: n})
	return a.HasImage, err
}

// ImageSize is the width and height in pixels of the picture on page n that has
// the most of them, both 0 for a page without one.
func (d *Doc) ImageSize(ctx context.Context, n int) (w, h int, err error) {
	a, err := d.use(ctx, request{Op: opImageSize, Page: n, Plain: true})
	return a.Width, a.Height, err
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
	return a.images, err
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
	d.e.leave(d.path, true)
	return nil
}
