package pdf

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"io"
	"os"

	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"

	"github.com/rossetv/archive/internal/limits"
)

// ErrLockStays means the password fits and no copy without it comes of the
// file, however often it is tried.
var ErrLockStays = errors.New("pdf: the password could not be taken off")

// errShort is the ErrLockStays of a save that ran out of memory, which ends the
// process as any ErrFailed does.
var errShort = fmt.Errorf("%w: %w", ErrFailed, ErrLockStays)

// lookLongSide is the long side in pixels of the picture a page is compared by.
const lookLongSide = 400

// Unlock writes the PDF at path to w without its password. ErrEncrypted: the
// password does not fit. ErrLockStays: it fits, but no copy comes of it, however
// often it is tried. ErrInvalid: no password opens this file. Any other error
// may pass. On an error, what w got is worthless.
func (e *Engine) Unlock(ctx context.Context, path, password string, w io.Writer) (pages int, err error) {
	if _, err := os.Stat(path); err != nil {
		return 0, err
	}
	if err := e.acquire(ctx, path); err != nil {
		return 0, err
	}
	defer e.release(false)
	// Asked first, so that a wrong password costs no pipe and writes nothing.
	q := request{Op: opFits, Path: path, Password: password}
	if _, err := e.ask(ctx, q); err != nil {
		if errors.Is(err, ErrTooManyPages) {
			err = fmt.Errorf("%w: it has too many pages", ErrLockStays)
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return 0, err
	}
	// The process is given no file it can write to: the copy comes through a pipe.
	from, to, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("pdf: pipe: %w", err)
	}
	copied := make(chan error, 1)
	go func() {
		err := copyUnlocked(w, from)
		_ = from.Close() // a process still writing is told that no one reads
		copied <- err
	}()
	q.Op, q.out = opUnlock, to
	a, err := e.ask(ctx, q)
	_ = to.Close()
	werr := <-copied
	switch {
	case ctx.Err() != nil:
		return 0, ctx.Err()
	case werr != nil:
		return 0, werr
	case errors.Is(err, errResting):
		return 0, err
	case errors.Is(err, ErrTooSlow), errors.Is(err, ErrTooManyPages), errors.Is(err, ErrLockStays):
		// Said afresh: the caller is not to take it for a failure that may pass.
		return 0, fmt.Errorf("%w: %v", ErrLockStays, err)
	case err != nil:
		return 0, err
	}
	return a.Pages, nil
}

// copyUnlocked takes the copy from r to w, which gets no more than
// limits.MaxUnlockedBytes of it.
func copyUnlocked(w io.Writer, r io.Reader) error {
	if _, err := io.Copy(w, io.LimitReader(r, limits.MaxUnlockedBytes)); err != nil {
		return fmt.Errorf("pdf: write the unlocked copy: %w", err)
	}
	if n, _ := r.Read(make([]byte, 1)); n > 0 {
		return fmt.Errorf("%w: the copy is too large", ErrLockStays)
	}
	return nil
}

// Look is what one page shows: its size, and hashes of its text and of a small
// picture of it. Drawn is false where the engine has not the memory or the time
// to draw it, or cannot. Text is zero where it cannot be got.
type Look struct {
	W, H    float64
	Text    [32]byte
	Picture [32]byte
	Drawn   bool
}

// Looks is what each page of the PDF at path shows. The password is "" for a
// file without one.
func (e *Engine) Looks(ctx context.Context, path, password string) ([]Look, error) {
	d, err := e.open(ctx, path, password)
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close(ctx) }()
	sizes, err := d.PageSizes(ctx)
	if err != nil {
		return nil, err
	}
	looks := make([]Look, d.Pages)
	for i := range looks {
		if looks[i], err = d.look(ctx, i+1); err != nil {
			return nil, err
		}
		looks[i].W, looks[i].H = sizes[i].W, sizes[i].H
	}
	return looks, nil
}

// look is one page's, without its size. A rest that refuses a page before it
// was tried is an error: nothing was learnt of the page.
func (d *Doc) look(ctx context.Context, n int) (Look, error) {
	// The page's own doing, not the machine's: what a lost process was asked may
	// well be answered another time.
	beyond := func(err error) bool {
		return ctx.Err() == nil && !errors.Is(err, errLost) && (errors.Is(err, ErrFailed) || errors.Is(err, ErrInvalid))
	}
	a, err := d.use(ctx, request{Op: opLook, Page: n})
	if beyond(err) && !errors.Is(err, errResting) {
		if a, err = d.use(ctx, request{Op: opLook, Page: n}); beyond(err) {
			if a, err = d.use(ctx, request{Op: opLookText, Page: n}); beyond(err) && !errors.Is(err, errResting) {
				a, err = answer{}, nil
			}
		}
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return a.Look, err
}

// SameLooks reports whether the copy shows all that the locked file shows. A
// page of which neither picture nor text was got is not known to.
func SameLooks(locked, copied []Look) bool {
	if len(locked) == 0 || len(locked) != len(copied) {
		return false
	}
	for i, l := range locked {
		c := copied[i]
		switch {
		case l.W != c.W || l.H != c.H || l.Text != c.Text:
			return false
		case l.Drawn && (!c.Drawn || l.Picture != c.Picture):
			return false
		case !l.Drawn && l.Text == [32]byte{}:
			return false
		}
	}
	return true
}

// save writes doc to out without its password.
func (w *worker) save(doc references.FPDF_DOCUMENT, out io.Writer) error {
	b := bufio.NewWriterSize(out, 64<<10)
	_, err := w.inst.FPDF_SaveAsCopy(&requests.FPDF_SaveAsCopy{Document: doc, Flags: requests.SaveFlagRemoveSecurity, FileWriter: b})
	// A write that failed says nothing of the file.
	if werr := b.Flush(); werr != nil {
		return fmt.Errorf("pdf: write the copy: %w", werr)
	}
	if err = check(err); err != nil && !errors.Is(err, ErrFailed) {
		return fmt.Errorf("%w: %v", ErrLockStays, err)
	}
	return err
}

// look is what a page shows, without its size. A page pdfium will not draw, or
// whose text it will not give, goes without.
func (w *worker) look(q request, pg requests.Page) (l Look, err error) {
	text, err := w.inst.GetPageText(&requests.GetPageText{Page: pg})
	switch {
	case err == nil:
		l.Text = sha256.Sum256([]byte(text.Text))
	case broke(err):
		return l, err
	}
	if q.Op == opLookText {
		return l, nil
	}
	size, err := w.inst.GetPageSize(&requests.GetPageSize{Page: pg})
	if err != nil {
		if broke(err) {
			return l, err
		}
		return l, nil
	}
	width, height := fitLongSide(size.Width, size.Height, lookLongSide)
	r, err := w.inst.RenderPageInPixels(&requests.RenderPageInPixels{Page: pg, Width: width, Height: height,
		RenderFlags: enums.FPDF_RENDER_FLAG_RENDER_LIMITEDIMAGECACHE})
	if err != nil {
		if broke(err) {
			return l, err
		}
		return l, nil
	}
	defer r.Cleanup()
	l.Picture, l.Drawn = hashPixels(r.Result.RenderedImage), true
	return l, nil
}

// hashPixels is the hash of an image's size and pixels, without what may lie
// between its rows.
func hashPixels(img image.Image) (sum [32]byte) {
	rgba := img.(*image.RGBA)
	b := rgba.Bounds()
	h := sha256.New()
	fmt.Fprintf(h, "%dx%d\n", b.Dx(), b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := rgba.PixOffset(b.Min.X, y)
		h.Write(rgba.Pix[row : row+4*b.Dx()])
	}
	h.Sum(sum[:0])
	return sum
}
