package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf/pdftest"
)

func unlock(t *testing.T, e *Engine, locked []byte, password string) ([]byte, int, error) {
	t.Helper()
	var copied bytes.Buffer
	pages, err := e.Unlock(t.Context(), write(t, locked), password, &copied)
	return copied.Bytes(), pages, err
}

func TestUnlockGivesACopyThatOpensWithoutThePassword(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	for _, password := range []string{"heron", "héron"} {
		data, pages, err := unlock(t, e, pdftest.Locked(password, "First", "Second"), password)
		if err != nil || pages != 2 {
			t.Fatalf("%s: %d pages, %v", password, pages, err)
		}
		d := open(t, e, data)
		for i, want := range []string{"First", "Second"} {
			got, err := d.PageText(t.Context(), i+1)
			if err != nil || got.Kept != want || d.Pages != 2 {
				t.Errorf("%s: page %d of %d = %q, %v", password, i+1, d.Pages, got.Kept, err)
			}
		}
	}
}

func TestUnlockWithAWrongPasswordWritesNothing(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	for _, password := range []string{"tide", ""} {
		data, _, err := unlock(t, e, pdftest.Locked("heron", "First"), password)
		if !errors.Is(err, ErrEncrypted) || len(data) != 0 {
			t.Errorf("%q: %d bytes, %v", password, len(data), err)
		}
	}
}

func TestUnlockSaysTheLockStaysWhereNoCopyComesOfTheFile(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	if _, _, err := unlock(t, e, pdftest.Unopenable("heron"), "heron"); !errors.Is(err, ErrLockStays) || errors.Is(err, ErrFailed) {
		t.Errorf("err = %v", err)
	}
}

func TestALockedFileNoPasswordOpensIsInvalid(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	data := build([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] >>",
		"<< /Filter /Adobe.PubSec /V 1 >>",
	}, "/Encrypt 4 0 R /ID [<00> <00>] ")
	if _, err := e.Open(t.Context(), write(t, data)); !errors.Is(err, ErrInvalid) {
		t.Errorf("open: %v", err)
	}
	if _, _, err := unlock(t, e, data, "heron"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unlock: %v", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// bigLocked is a locked PDF of about 8 MB, far more than a pipe holds. Its
// picture does not compress, so the copy is as large.
func bigLocked() []byte {
	noise := make([]byte, 8<<20)
	_, _ = rand.NewChaCha8([32]byte{}).Read(noise)
	objs := paper("Water bill", "x")
	objs[9] = pdftest.Stream("/Type /XObject /Subtype /Image /Width 4096 /Height 2048 /ColorSpace /DeviceGray /BitsPerComponent 8", string(noise))
	return pdftest.Lock(pdftest.RC4, "heron", objs)
}

func TestUnlockBringsALargeCopyThroughWhole(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	data, _, err := unlock(t, e, bigLocked(), "heron")
	if err != nil || len(data) < 8<<20 || !bytes.HasSuffix(bytes.TrimSpace(data), []byte("%%EOF")) {
		t.Fatalf("%d bytes, %v", len(data), err)
	}
	if d := open(t, e, data); d.Pages != 1 {
		t.Errorf("pages = %d", d.Pages)
	}
}

func TestUnlockReportsItsWritersOwnErrorAndWorksOn(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	full := errors.New("the disk is full")
	_, err := e.Unlock(t.Context(), write(t, bigLocked()), "heron", writerFunc(func([]byte) (int, error) { return 0, full }))
	if !errors.Is(err, full) || errors.Is(err, ErrLockStays) {
		t.Fatalf("err = %v", err)
	}
	if _, pages, err := unlock(t, e, pdftest.Locked("heron", "First"), "heron"); err != nil || pages != 1 {
		t.Errorf("after it: %d pages, %v", pages, err)
	}
}

func TestUnlockLeftByItsCallerEndsWithThatError(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := e.Unlock(ctx, write(t, bigLocked()), "heron", writerFunc(func(p []byte) (int, error) {
		cancel()
		return len(p), nil
	}))
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrLockStays) {
		t.Errorf("err = %v", err)
	}
}

func TestUnlockTakesNoMoreThanTheCopyMayBe(t *testing.T) {
	t.Parallel()
	var n int64
	count := writerFunc(func(p []byte) (int, error) { n += int64(len(p)); return len(p), nil })
	err := copyUnlocked(count, io.LimitReader(zeros{}, limits.MaxUnlockedBytes+1))
	if !errors.Is(err, ErrLockStays) || n != limits.MaxUnlockedBytes {
		t.Errorf("%d bytes, %v", n, err)
	}
	if err := copyUnlocked(io.Discard, io.LimitReader(zeros{}, limits.MaxUnlockedBytes)); err != nil {
		t.Errorf("the largest copy: %v", err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

// saving is an instance whose save goes as save says. file is the one it has
// open.
type saving struct {
	pdfium.Pdfium
	file *source
	save func(*requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error)
}

func (s *saving) OpenDocument(r *requests.OpenDocument) (*responses.OpenDocument, error) {
	s.file = r.FileReader.(*source)
	return s.Pdfium.OpenDocument(r)
}

//nolint:revive // the interface it stands in for fixes the name
func (s *saving) FPDF_SaveAsCopy(r *requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error) {
	return s.save(r)
}

func TestUnlockKeepsApartASaveThatNeverWorksFromOneThatMayNextTime(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		save     func(w *worker, file *source, real pdfium.Pdfium, r *requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error)
		readOnly bool // the copy cannot be written
		want     error
	}{
		"refused": {save: func(*worker, *source, pdfium.Pdfium, *requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error) {
			return nil, errors.New("save of document failed")
		}, want: ErrLockStays},
		// pdfium reports success though it left out what it had no memory for.
		"out of memory": {save: func(w *worker, _ *source, real pdfium.Pdfium, r *requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error) {
			res, err := real.FPDF_SaveAsCopy(r)
			w.mem.short = true
			return res, err
		}, want: ErrLockStays},
		"the file stopped being read": {save: func(_ *worker, file *source, real pdfium.Pdfium, r *requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error) {
			file.err = syscall.EIO
			return real.FPDF_SaveAsCopy(r)
		}, want: ErrUnread},
		"a trap": {save: func(*worker, *source, pdfium.Pdfium, *requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error) {
			return nil, errTrap
		}, want: ErrFailed},
		"the copy not written": {save: func(_ *worker, _ *source, real pdfium.Pdfium, r *requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error) {
			return real.FPDF_SaveAsCopy(r)
		}, readOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := &worker{open: os.Open}
			w.sink = func() (*os.File, error) {
				if c.readOnly {
					return os.Open(os.DevNull)
				}
				return os.Create(write(t, nil))
			}
			if err := w.start(New().cacheDir); err != nil {
				t.Fatal(err)
			}
			real := w.inst
			inst := &saving{Pdfium: real}
			inst.save = func(r *requests.FPDF_SaveAsCopy) (*responses.FPDF_SaveAsCopy, error) {
				return c.save(w, inst.file, real, r)
			}
			w.inst = inst
			_, _, err := unlock(t, inProcess(t, w), pdftest.Locked("heron", "First"), "heron")
			if err == nil || c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}
			if c.want != ErrLockStays && errors.Is(err, ErrLockStays) {
				t.Errorf("err = %v says the lock stays", err)
			}
		})
	}
}

// inProcess is an engine that has w do pdfium's work in this process.
func inProcess(t *testing.T, w *worker) *Engine {
	t.Helper()
	e := newEngine(t, time.Minute)
	e.start = func(string) (*child, error) {
		return fakeChild(func(q request) (answer, bool) {
			a, err := w.do(q)
			if err != nil {
				a = answer{}
				a.setErr(err)
			}
			return a, true
		}), nil
	}
	e.slow.Store(true) // no spares: they would share the one instance
	return e
}

// dying is a child that ends without an answer when asked for op.
func dying(at op, asked *int) *child {
	var c *child
	c = fakeChild(func(q request) (answer, bool) {
		if q.Op == at {
			*asked++
			c.end()
			return answer{}, false
		}
		return answer{Pages: 1, Sizes: []Size{{1, 1}}}, true
	})
	return c
}

// A second copy into the same writer would follow the first one's beginning.
func TestUnlockDoesNotAskForTheCopyTwice(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	asked := 0
	e.start = func(string) (*child, error) { return dying(opUnlock, &asked), nil }
	e.slow.Store(true)
	path := write(t, textPDF("hello"))
	// A process that has answered before is one that is asked again when lost.
	if _, err := e.Open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	_, err := e.Unlock(t.Context(), path, "heron", io.Discard)
	if !errors.Is(err, ErrFailed) || errors.Is(err, ErrLockStays) || asked != 1 {
		t.Errorf("asked %d times, %v", asked, err)
	}
}

func TestUnlockHasLongerThanAPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := fakeChild(func(request) (answer, bool) { return answer{}, false })
		began := time.Now()
		_, err := c.ask(t.Context(), request{Op: opUnlock})
		if took := time.Since(began); !errors.Is(err, ErrTooSlow) || took != limits.PdfiumUnlockTime {
			t.Errorf("%v after %v", err, took)
		}
	})
}

// paper is a page with what a paper can show: a line of words, a picture, a
// typed note and a filled field. An empty words or picture leaves it out.
func paper(words, picture string) []string {
	const res = "/Resources << /Font << /F1 3 0 R >> >>"
	content := "BT /F1 18 Tf 50 700 Td (" + words + ") Tj ET"
	if picture != "" {
		content += " q 200 0 0 200 100 200 cm /Im Do Q"
	}
	if picture == "" {
		picture = "\xff\xff\xff\xff"
	}
	return []string{
		"<< /Type /Catalog /Pages 2 0 R /AcroForm << /Fields [8 0 R] >> >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 5 0 R /Annots [6 0 R 8 0 R] " +
			"/Resources << /Font << /F1 3 0 R >> /XObject << /Im 10 0 R >> >> >>",
		pdftest.Stream("", content),
		"<< /Type /Annot /Subtype /FreeText /Contents (seen) /Rect [300 400 500 424] /AP << /N 7 0 R >> >>",
		pdftest.Stream("/Type /XObject /Subtype /Form /BBox [0 0 200 24] "+res, "BT /F1 18 Tf 2 5 Td (seen) Tj ET"),
		"<< /Type /Annot /Subtype /Widget /FT /Tx /T (name) /V (Jane) /Rect [300 500 500 524] /AP << /N 9 0 R >> >>",
		pdftest.Stream("/Type /XObject /Subtype /Form /BBox [0 0 200 24] "+res, "BT /F1 18 Tf 2 5 Td (Jane) Tj ET"),
		pdftest.Stream("/Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceGray /BitsPerComponent 8", picture),
	}
}

func looks(t *testing.T, e *Engine, data []byte, password string) []Look {
	t.Helper()
	l, err := e.Looks(t.Context(), write(t, data), password)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

const pixels = "\x00\x80\xc0\x40"

func TestLooksOfALockedFileAndOfItsCopyAreTheSame(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	for name, c := range map[string]pdftest.Cipher{"RC4": pdftest.RC4, "AES-128": pdftest.AES128, "AES-256": pdftest.AES256} {
		t.Run(name, func(t *testing.T) {
			locked := pdftest.Lock(c, "heron", paper("Water bill", pixels))
			data, _, err := unlock(t, e, locked, "heron")
			if err != nil {
				t.Fatal(err)
			}
			was, is := looks(t, e, locked, "heron"), looks(t, e, data, "")
			if len(was) != 1 || !was[0].Drawn || was[0].W != 612 || !SameLooks(was, is) {
				t.Errorf("locked %+v, copy %+v", was, is)
			}
			// What is compared has the note and the field in it.
			d := open(t, e, data)
			if got := pageText(t, d); !strings.Contains(got, "seen") || !strings.Contains(got, "Jane") {
				t.Errorf("text = %q", got)
			}
		})
	}
}

func TestLooksDifferWhereTheCopyLacksSomething(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	of := func(objs []string) []Look { return looks(t, e, build(objs, ""), "") }
	whole := of(paper("Water bill", pixels))
	for name, copied := range map[string][]Look{
		"a word":    of(paper("Water", pixels)),
		"a picture": of(paper("Water bill", "")),
	} {
		if SameLooks(whole, copied) {
			t.Errorf("without %s they are the same", name)
		}
	}
	two, one := looks(t, e, textPDF("a", "a"), ""), looks(t, e, textPDF("a"), "")
	if SameLooks(two, one) {
		t.Error("without a page they are the same")
	}
}

func TestSameLooksTrustsNothingTheCopyCouldNotBeChecked(t *testing.T) {
	text, pic := [32]byte{1}, [32]byte{2}
	drawn := Look{W: 1, H: 2, Text: text, Picture: pic, Drawn: true}
	undrawn := Look{W: 1, H: 2, Text: text}
	for name, c := range map[string]struct {
		locked, copied Look
		want           bool
	}{
		"alike":                        {drawn, drawn, true},
		"another size":                 {drawn, Look{W: 2, H: 1, Text: text, Picture: pic, Drawn: true}, false},
		"other words, same picture":    {drawn, Look{W: 1, H: 2, Text: pic, Picture: pic, Drawn: true}, false},
		"not drawn in the copy":        {drawn, undrawn, false},
		"not drawn in the locked file": {undrawn, drawn, false},
		"not drawn in either":          {undrawn, undrawn, false},
	} {
		if got := SameLooks([]Look{c.locked}, []Look{c.copied}); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if SameLooks(nil, nil) {
		t.Error("no pages at all are the same")
	}
}

// A scan that will not draw could come out blank in the copy, with its text
// layer or without one.
func TestAPageThatWillNotDrawIsNotTheSameAsAnyCopy(t *testing.T) {
	t.Parallel()
	drawing := newEngine(t, time.Minute)
	inst := &trapping{draw: errTrap}
	failing := trappingEngine(t, inst)
	for _, words := range []string{"", "Water bill"} {
		inst.draws = 0
		locked := looks(t, failing, textPDF(words), "")
		if len(locked) != 1 || locked[0].Drawn || locked[0].W != 612 || inst.draws != 2 {
			t.Fatalf("%q: drawn %d times, %+v", words, inst.draws, locked)
		}
		if is := looks(t, drawing, textPDF(words), ""); SameLooks(locked, is) {
			t.Errorf("%q: the same as %+v", words, is)
		}
	}
}

// Two texts that were never got are not known to be alike.
func TestAPageWhoseTextCannotBeGotIsNotTheSameAsItself(t *testing.T) {
	t.Parallel()
	inst := &trapping{}
	e := trappingEngine(t, inst)
	inst.Pdfium = textless{inst.Pdfium}
	got := looks(t, e, textPDF("Water bill"), "")
	if SameLooks(got, got) {
		t.Errorf("%+v", got)
	}
}

// The page is drawn without the notes that break the engine, and what they say
// may differ.
func TestAPageDrawnWithoutItsNotesIsNotTheSameAsItself(t *testing.T) {
	t.Parallel()
	note := notedPDF(noted{content: line}, freeText("sum 100", 300, 400))
	link := notedPDF(noted{content: line}, annot{dict: "/Subtype /Link", x: 300, y: 400, w: 200, h: 24})
	blank := notedPDF(noted{content: line, catalog: "/AcroForm << /Fields [%s] /XFA [] >>"},
		annot{dict: "/Subtype /Widget /FT /Tx /T (a)", x: 300, y: 400, w: 200, h: 24})
	gone := paper("Water bill", pixels)
	gone[3] = strings.Replace(gone[3], "/Annots [6 0 R 8 0 R]", "/Annots [99 0 R]", 1)
	failed := newEngine(t, time.Minute)
	trapped := trappingEngine(t, &trapping{flatten: errTrap})
	inst := &trapping{}
	refused := trappingEngine(t, inst)
	inst.Pdfium = unflattened{inst.Pdfium}
	inst = &trapping{}
	unread := trappingEngine(t, inst)
	inst.Pdfium = noteless{inst.Pdfium}
	for name, c := range map[string]struct {
		e    *Engine
		slow bool // adding the file's notes took too long lately
		data []byte
		want bool
	}{
		"the notes trap the engine":       {trapped, false, note, false},
		"reading a note traps the engine": {unread, false, note, false},
		"pdfium does not add the notes":   {refused, false, note, false},
		"the notes take too long":         {failed, true, note, false},
		"slow lately, but it has no note": {failed, true, textPDF("Water bill"), true},
		"slow lately, but it has a link":  {failed, true, link, true},
		"its one note was removed":        {failed, false, build(gone, ""), true},
		"a blank field of an XFA form":    {failed, false, blank, true},
	} {
		path := write(t, c.data)
		if c.slow {
			c.e.bare[path] = c.e.bare[path].After(1)
		}
		got, err := c.e.Looks(t.Context(), path, "")
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if same := SameLooks(got, got); same != c.want {
			t.Errorf("%s: the same = %v", name, same)
		}
	}
}

// unflattened reports, as pdfium does, that it could not add a page's notes.
type unflattened struct{ pdfium.Pdfium }

//nolint:revive // the interface it stands in for fixes the name
func (unflattened) FPDFPage_Flatten(*requests.FPDFPage_Flatten) (*responses.FPDFPage_Flatten, error) {
	return &responses.FPDFPage_Flatten{Result: responses.FPDFPage_FlattenResultFail}, nil
}

// noteless traps where a note is read.
type noteless struct{ pdfium.Pdfium }

//nolint:revive // the interface it stands in for fixes the name
func (noteless) FPDFPage_GetAnnot(*requests.FPDFPage_GetAnnot) (*responses.FPDFPage_GetAnnot, error) {
	return nil, errTrap
}

// pdfium draws nothing for these and says nothing of it.
func TestLooksDifferInWhatIsNotDrawn(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	const acro, xfa = "/AcroForm << /Fields [%s] >>", "/AcroForm << /Fields [%s] /XFA [] >>"
	of := func(catalog, dict string) []Look {
		return looks(t, e, notedPDF(noted{content: line, catalog: catalog}, annot{dict: dict, x: 300, y: 400, w: 200, h: 24}), "")
	}
	for name, c := range map[string]struct{ catalog, dict string }{
		"note":        {"", "/Subtype /Text /Contents (%s)"},
		"XFA field":   {xfa, "/Subtype /Widget /FT /Tx /T (a) /V (%s)"},
		"box":         {acro, "/Subtype /Widget /FT /Btn /T (a) /AS /%s"},
		"hidden note": {"", "/Subtype /FreeText /F 2 /Contents (%s)"},
	} {
		one, same, other := of(c.catalog, fmt.Sprintf(c.dict, "one")), of(c.catalog, fmt.Sprintf(c.dict, "one")), of(c.catalog, fmt.Sprintf(c.dict, "other"))
		if !SameLooks(one, same) {
			t.Errorf("%s: not the same as itself: %+v", name, one)
		}
		if SameLooks(one, other) {
			t.Errorf("%s: the same as another", name)
		}
	}
}

type textless struct{ pdfium.Pdfium }

func (textless) GetPageText(*requests.GetPageText) (*responses.GetPageText, error) {
	return nil, errors.New("no text")
}

// Taken for a page that cannot be drawn, its picture would not be compared.
func TestLooksFailWhereAPageWasNotTried(t *testing.T) {
	t.Parallel()
	path := write(t, textPDF("Water bill"))
	t.Run("the process was lost", func(t *testing.T) {
		e := newEngine(t, time.Minute)
		asked := 0
		e.start = func(string) (*child, error) { return dying(opLook, &asked), nil }
		e.slow.Store(true)
		if l, err := e.Looks(t.Context(), path, ""); !errors.Is(err, ErrFailed) {
			t.Errorf("%+v, %v", l, err)
		}
	})
	t.Run("the page rests", func(t *testing.T) {
		e := newEngine(t, time.Minute)
		w := task{path, 1, opLook}
		e.rests[w] = e.rests[w].After(1)
		if l, err := e.Looks(t.Context(), path, ""); !errors.Is(err, ErrTooSlow) {
			t.Errorf("%+v, %v", l, err)
		}
	})
}

func TestLooksLeftByItsCallerFail(t *testing.T) {
	t.Parallel()
	inst := &trapping{}
	e := trappingEngine(t, inst)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	real := inst.Pdfium
	inst.Pdfium = cancelling{real, cancel}
	if l, err := e.Looks(ctx, write(t, textPDF("Water bill")), ""); !errors.Is(err, context.Canceled) {
		t.Errorf("%+v, %v", l, err)
	}
}

// cancelling has its caller leave while a page's text is taken.
type cancelling struct {
	pdfium.Pdfium
	leave func()
}

func (c cancelling) GetPageText(r *requests.GetPageText) (*responses.GetPageText, error) {
	c.leave()
	return c.Pdfium.GetPageText(r)
}

func TestLockedPDFsOfEveryCipherOpenOnlyWithTheirPassword(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	for i, c := range []pdftest.Cipher{pdftest.RC4, pdftest.AES128, pdftest.AES256} {
		data := pdftest.Lock(c, "heron", paper(fmt.Sprintf("cipher %d", i), pixels))
		if _, err := e.Open(t.Context(), write(t, data)); !errors.Is(err, ErrEncrypted) {
			t.Errorf("cipher %d without it: %v", i, err)
		}
		if _, _, err := unlock(t, e, data, "tide"); !errors.Is(err, ErrEncrypted) {
			t.Errorf("cipher %d with another: %v", i, err)
		}
	}
}
