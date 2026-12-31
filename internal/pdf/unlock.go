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
// picture of it. Text covers what may not be drawn too: what its notes and form
// fields hold, and the sizes of its images. Drawn is false where any of it
// cannot be got, or the page was drawn without its notes: the engine has not the
// memory or the time, or cannot.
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
		return ctx.Err() == nil && !errors.Is(err, errLost) && !errors.Is(err, errResting) &&
			(errors.Is(err, ErrFailed) || errors.Is(err, ErrInvalid))
	}
	q := request{Op: opLook, Page: n}
	a, err := d.use(ctx, q)
	if beyond(err) {
		if a, err = d.use(ctx, q); beyond(err) {
			a, err = answer{}, nil
		}
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return a.Look, err
}

// SameLooks reports whether the copy shows all that the locked file shows. A
// page that was not drawn in both is not known to.
func SameLooks(locked, copied []Look) bool {
	if len(locked) == 0 || len(locked) != len(copied) {
		return false
	}
	for i, l := range locked {
		if !l.Drawn || l != copied[i] {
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

// errPart is why a page is not Drawn where pdfium itself reports nothing.
var errPart = errors.New("pdf: a part of the page was not drawn")

// look is what a page shows, without its size. A page of which pdfium will not
// give or draw a part is not Drawn. plain leaves its notes out, as for any
// request.
func (w *worker) look(pg requests.Page, plain bool) (Look, error) {
	l, err := w.lookWhole(pg, plain)
	if err != nil && (errors.Is(err, ErrFailed) || broke(err)) {
		return Look{}, err
	}
	l.Drawn = err == nil
	return l, nil
}

// lookWhole fails where the look would lack a part of the page.
func (w *worker) lookWhole(pg requests.Page, plain bool) (l Look, err error) {
	said := sha256.New()
	// Read first, as adding them to the page takes them off its list.
	shown, err := w.readNotes(pg, said)
	if err != nil {
		return l, err
	}
	if !plain {
		if _, err = addNotes(w.inst, pg); err != nil {
			return l, err
		}
	}
	if shown {
		left, err := w.inst.FPDFPage_GetAnnotCount(&requests.FPDFPage_GetAnnotCount{Page: pg})
		if err != nil {
			return l, err
		}
		if left.Count > 0 {
			return l, errPart
		}
	}
	text, err := w.inst.GetPageText(&requests.GetPageText{Page: pg})
	if err != nil {
		return l, err
	}
	fmt.Fprintf(said, "%q\n", text.Text)
	// An image pdfium cannot decode is left out of the picture without an error.
	if err = eachImage(w.inst, pg, func(w, h int) { fmt.Fprintf(said, "%dx%d\n", w, h) }); err != nil {
		return l, err
	}
	said.Sum(l.Text[:0])
	size, err := w.inst.GetPageSize(&requests.GetPageSize{Page: pg})
	if err != nil {
		return l, err
	}
	width, height := fitLongSide(size.Width, size.Height, lookLongSide)
	r, err := w.inst.RenderPageInPixels(&requests.RenderPageInPixels{Page: pg, Width: width, Height: height,
		RenderFlags: enums.FPDF_RENDER_FLAG_RENDER_LIMITEDIMAGECACHE})
	if err != nil {
		return l, err
	}
	defer r.Cleanup()
	l.Picture = hashPixels(r.Result.RenderedImage)
	return l, nil
}

// readNotes writes what the page's notes and form fields hold to said, as one
// without an appearance is not drawn. shown reports that a reader shows any.
func (w *worker) readNotes(pg requests.Page, said io.Writer) (shown bool, err error) {
	count, err := w.inst.FPDFPage_GetAnnotCount(&requests.FPDFPage_GetAnnotCount{Page: pg})
	if err != nil || count.Count == 0 {
		return false, err
	}
	form, err := w.inst.FPDF_GetFormType(&requests.FPDF_GetFormType{Document: pg.ByIndex.Document})
	if err != nil {
		return false, err
	}
	for i := range count.Count {
		s, err := w.readNote(pg, i, form.FormType == enums.FPDF_FORMTYPE_ACRO_FORM, said)
		if err != nil {
			return false, err
		}
		shown = shown || s
	}
	return shown, nil
}

// readNote is readNotes for one of them. filled says that fillFields makes the
// appearances the file's fields lack.
func (w *worker) readNote(pg requests.Page, index int, filled bool, said io.Writer) (shown bool, err error) {
	got, err := w.inst.FPDFPage_GetAnnot(&requests.FPDFPage_GetAnnot{Page: pg, Index: index})
	if err != nil {
		return false, err
	}
	a := got.Annotation
	defer func() { _, _ = w.inst.FPDFPage_CloseAnnot(&requests.FPDFPage_CloseAnnot{Annotation: a}) }()
	kind, err := w.inst.FPDFAnnot_GetSubtype(&requests.FPDFAnnot_GetSubtype{Annotation: a})
	if err != nil {
		return false, err
	}
	flags, err := w.inst.FPDFAnnot_GetFlags(&requests.FPDFAnnot_GetFlags{Annotation: a})
	if err != nil {
		return false, err
	}
	var held [3]string
	for i, key := range []string{"Contents", "V", "AS"} {
		v, err := w.inst.FPDFAnnot_GetStringValue(&requests.FPDFAnnot_GetStringValue{Annotation: a, Key: key})
		if err != nil {
			return false, err
		}
		held[i] = v.Value
	}
	fmt.Fprintf(said, "%d %q\n", kind.Subtype, held)
	if kind.Subtype == enums.FPDF_ANNOT_SUBTYPE_LINK || kind.Subtype == enums.FPDF_ANNOT_SUBTYPE_POPUP ||
		flags.Flags&(enums.FPDF_ANNOT_FLAG_HIDDEN|enums.FPDF_ANNOT_FLAG_NOVIEW) != 0 {
		return false, nil
	}
	if kind.Subtype == enums.FPDF_ANNOT_SUBTYPE_WIDGET && !filled && held[1] == "" && held[2] == "" {
		ap, err := w.inst.FPDFAnnot_HasKey(&requests.FPDFAnnot_HasKey{Annotation: a, Key: "AP"})
		if err != nil {
			return false, err
		}
		// Its value may stand in the field it is a part of, which is not at hand.
		if !ap.HasKey {
			return false, errPart
		}
	}
	return true, nil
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
