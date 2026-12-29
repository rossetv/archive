package pdf

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
)

var errTrap = errors.New("wasm error: unreachable\nwasm stack trace:\n\tsomewhere()")

// failing is an instance whose opening or drawing ends in a given error.
type failing struct {
	pdfium.Pdfium
	open, draw error
}

func (f failing) OpenDocument(r *requests.OpenDocument) (*responses.OpenDocument, error) {
	if f.open != nil {
		return nil, f.open
	}
	return f.Pdfium.OpenDocument(r)
}

func (f failing) RenderPageInPixels(r *requests.RenderPageInPixels) (*responses.RenderPageInPixels, error) {
	if f.draw != nil {
		return nil, f.draw
	}
	return f.Pdfium.RenderPageInPixels(r)
}

// fakeChild answers by reply; where that returns false it never does.
func fakeChild(reply func(request) (answer, bool)) *child {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		dec := gob.NewDecoder(inR)
		for {
			var q request
			if dec.Decode(&q) != nil {
				return
			}
			if a, ok := reply(q); ok && imaging.SendAnswer(outW, a, a.images) != nil {
				return
			}
		}
	}()
	return &child{in: gob.NewEncoder(inW), out: outR, end: func() {
		_ = errors.Join(inR.Close(), inW.Close(), outR.Close(), outW.Close())
	}}
}

// brokenChild fails at whatever it is asked.
func brokenChild() *child {
	return fakeChild(func(request) (a answer, ok bool) {
		a.setErr(ErrFailed)
		return a, true
	})
}

func TestAnEngineFailureStartsAfreshAndKeepsOpenDocumentsWorking(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEngine(t, time.Minute)
	path := write(t, textPDF("hello"))
	hit, err := e.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	beside, err := e.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	e.child.end()
	e.child = brokenChild()

	if _, _, _, err = hit.RenderPage(ctx, 1); !errors.Is(err, ErrFailed) {
		t.Fatalf("err = %v, want ErrFailed", err)
	}
	if e.child != nil {
		t.Fatal("the failed process is still held")
	}
	for _, d := range []*Doc{beside, hit} {
		if data, _, _, err := d.RenderPage(ctx, 1); err != nil || len(data) == 0 {
			t.Fatalf("after the failure: %d bytes, %v", len(data), err)
		}
		if err := d.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := hit.PageText(ctx, 1); !errors.Is(err, ErrClosed) {
		t.Errorf("a closed document: %v, want ErrClosed", err)
	}
}

func TestAPageIsDrawnThoughTheIdleProcessWasEndedFromOutside(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEngine(t, time.Minute)
	d, err := e.Open(ctx, write(t, textPDF("hello")))
	if err != nil {
		t.Fatal(err)
	}
	e.child.end()
	if data, _, _, err := d.RenderPage(ctx, 1); err != nil || len(data) == 0 {
		t.Errorf("%d bytes, %v", len(data), err)
	}
}

func TestTheProcessEndsWithItsParent(t *testing.T) {
	t.Parallel()
	cmd := exec.Command(os.Args[0])
	cmd.Env = []string{childEnv + "=" + New().cacheDir}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	ours, theirs, err := filePipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ours.Close()
	defer theirs.Close()
	cmd.ExtraFiles = []*os.File{theirs}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	var ready answer
	if _, err := imaging.ReadAnswer(out, &ready); err != nil || ready.err() != nil {
		t.Fatal(err, ready.err())
	}
	// The answer is too long for the pipe and nobody reads it, so the request is
	// never done.
	path := write(t, textPDF(longText(200_000)))
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := giveFile(ours, f); err != nil {
		t.Fatal(err)
	}
	if err := gob.NewEncoder(in).Encode(request{Op: opText, Path: path, Page: 1}); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _, _ = cmd.Process.Wait(); close(ended) }()
	select {
	case <-ended:
		t.Fatal("it ended with its parent there")
	case <-time.After(500 * time.Millisecond):
	}
	_ = in.Close()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("still running with its parent gone")
	}
}

// slowly runs f, under a fake clock, on an engine that never finishes the work
// slow picks.
func slowly(t *testing.T, slow func(request) bool, f func(t *testing.T, e *Engine, d *Doc)) {
	t.Helper()
	path := write(t, textPDF("hello"))
	synctest.Test(t, func(t *testing.T) {
		e := New()
		defer func() { _ = e.Close() }()
		e.start = func(string) (*child, error) {
			return fakeChild(func(q request) (answer, bool) {
				return answer{Pages: 9, Text: Text{Kept: "hello"}, images: [][]byte{{1}}}, !slow(q)
			}), nil
		}
		d, err := e.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		f(t, e, d)
	})
}

func TestAPageSlowOnceIsTriedAgainSoonAndOneSlowAgainRestsLong(t *testing.T) {
	var busy atomic.Bool
	slowly(t, func(q request) bool { return q.Op == opRead && busy.Load() }, func(t *testing.T, _ *Engine, d *Doc) {
		read := func() error { _, err := d.PageJPEGs(t.Context(), 1); return err }
		busy.Store(true)
		if err := read(); !errors.Is(err, ErrTooSlow) {
			t.Fatalf("a busy moment: %v, want ErrTooSlow", err)
		}
		busy.Store(false)
		time.Sleep(25 * time.Second)
		if err := read(); err != nil {
			t.Fatalf("25 s after the busy moment: %v", err)
		}
		busy.Store(true)
		if err := read(); !errors.Is(err, ErrTooSlow) {
			t.Fatalf("slow again: %v, want ErrTooSlow", err)
		}
		busy.Store(false)
		time.Sleep(50 * time.Minute)
		if err := read(); !errors.Is(err, ErrTooSlow) {
			t.Errorf("50 minutes after it was slow again: %v, want ErrTooSlow", err)
		}
		time.Sleep(15 * time.Minute)
		if err := read(); err != nil {
			t.Errorf("over an hour after: %v", err)
		}
	})
}

func TestSlowZoomedPagesLeaveTheNormalOnesAndTheirText(t *testing.T) {
	slowly(t, func(q request) bool { return q.Op == opLarge }, func(t *testing.T, _ *Engine, d *Doc) {
		for n := 1; n <= 3; n++ {
			if _, err := d.ViewPage(t.Context(), n, true); !errors.Is(err, ErrTooSlow) {
				t.Fatalf("zoomed page %d: %v, want ErrTooSlow", n, err)
			}
		}
		for n := 1; n <= 4; n++ {
			if _, err := d.ViewPage(t.Context(), n, false); err != nil {
				t.Errorf("page %d: %v", n, err)
			}
			if _, err := d.PageText(t.Context(), n); err != nil {
				t.Errorf("text of page %d: %v", n, err)
			}
		}
	})
}

func TestAPhotoIsDecodedWithThePDFEngineUnloaded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	heavy := imaging.NewHeavy()
	e := New(WithHeavy(heavy))
	t.Cleanup(func() { _ = e.Close() })
	d, err := e.Open(ctx, write(t, textPDF("hello")))
	if err != nil {
		t.Fatal(err)
	}
	photo, _, _, err := d.RenderPage(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := imaging.Thumbnail(ctx, heavy, write(t, photo), imaging.JPEG); err != nil {
		t.Fatal(err)
	}
	if e.Running() {
		t.Error("the PDF engine kept its memory")
	}
}

func TestEachFileHasItsOwnProcessAndEachCallerItsOwnPage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := New()
	t.Cleanup(func() { _ = e.Close() })
	var mixed, ended atomic.Int32
	e.start = func(string) (*child, error) {
		var served atomic.Value
		c := fakeChild(func(q request) (answer, bool) {
			if first := served.Swap(q.Path); first != nil && first != q.Path {
				mixed.Add(1)
			}
			return answer{Pages: 9, Text: Text{Kept: fmt.Sprint(q.Path, q.Page)}}, true
		})
		end := c.end
		c.end = func() { ended.Add(1); end() }
		return c, nil
	}
	var callers sync.WaitGroup
	for range 3 {
		path := write(t, textPDF("hello"))
		for range 2 {
			callers.Go(func() {
				d, err := e.Open(ctx, path)
				if err != nil {
					t.Error(err)
					return
				}
				for n := 1; n <= 9; n++ {
					if text, err := d.PageText(ctx, n); err != nil || text.Kept != fmt.Sprint(path, n) {
						t.Errorf("page %d of %s: %q, %v", n, path, text.Kept, err)
					}
				}
			})
		}
	}
	callers.Wait()
	if n := mixed.Load(); n > 0 {
		t.Errorf("a process went on to another file %d times", n)
	}
	if ended.Load() < 2 {
		t.Error("the processes of the files before were not ended")
	}
}

func TestADocumentCountsTheWorkOnItsOwnPagesAndNoWaiting(t *testing.T) {
	path, other := write(t, textPDF("hello")), write(t, textPDF("there"))
	synctest.Test(t, func(t *testing.T) {
		e := New()
		defer func() { _ = e.Close() }()
		e.start = func(string) (*child, error) {
			time.Sleep(time.Minute)
			return fakeChild(func(q request) (answer, bool) {
				if q.Op == opText {
					time.Sleep(3 * time.Second)
				}
				return answer{Pages: 9}, q.Op != opRead
			}), nil
		}
		d, err := e.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		o, err := e.Open(t.Context(), other)
		if err != nil {
			t.Fatal(err)
		}
		var both sync.WaitGroup
		for _, doc := range []*Doc{o, d, o} {
			both.Go(func() {
				if _, err := doc.PageText(t.Context(), 1); err != nil {
					t.Error(err)
				}
			})
		}
		both.Wait()
		if _, err := d.PageJPEGs(t.Context(), 2); !errors.Is(err, ErrTooSlow) {
			t.Errorf("%v, want ErrTooSlow", err)
		}
		if got, want := d.Worked(), 3*time.Second+limits.PdfiumCallTime; got != want {
			t.Errorf("counted %v, want %v: a page read and one that took too long", got, want)
		}
	})
}

func TestAnOrdinaryErrorKeepsTheEngine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEngine(t, time.Minute)
	path := write(t, textPDF("hello"))
	if _, err := e.Open(ctx, path); err != nil {
		t.Fatal(err)
	}
	first := e.child
	if err := os.WriteFile(path, []byte("not a PDF"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Open(ctx, path); !errors.Is(err, ErrInvalid) || e.child != first {
		t.Fatalf("broken header: %v, engine kept: %t", err, e.child == first)
	}
}

func TestATrapIsAFailureAndNotAnInvalidFile(t *testing.T) {
	t.Parallel()
	w := worker{open: os.Open}
	if err := w.start(New().cacheDir); err != nil {
		t.Fatal(err)
	}
	sound, path := w.inst, write(t, textPDF("hello"))
	for name, inst := range map[string]pdfium.Pdfium{
		"opening": failing{Pdfium: sound, open: errTrap},
		"drawing": failing{Pdfium: sound, draw: errTrap},
	} {
		w.inst = inst
		_, err := w.do(request{Op: opRender, Path: path, Page: 1})
		if !errors.Is(err, ErrFailed) || errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: %v, want ErrFailed only, on one line", name, err)
		}
	}
}

// sabotaged hands out documents on an engine that then fails under them.
type sabotaged struct {
	e      *Engine
	closed bool // Close the engine under the document instead
	times  int  // how many opens to spoil
	opens  int
}

func (s *sabotaged) Open(ctx context.Context, path string) (*Doc, error) {
	s.opens++
	d, err := s.e.Open(ctx, path)
	if err == nil && s.opens <= s.times {
		if s.closed {
			_ = s.e.Close()
		} else {
			s.e.child.end()
			s.e.child = brokenChild()
		}
	}
	return d, err
}

func TestThumbnailOfAPageThatFailsToDraw(t *testing.T) {
	t.Parallel()
	noPage := build([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [9 0 R] /Count 1 >>"}, "")
	for name, c := range map[string]struct {
		file   []byte
		opener sabotaged
		opens  int
		// stored is what is kept: a picture, the empty marker or nothing.
		stored string
	}{
		"the engine failed once":     {textPDF("hello"), sabotaged{times: 1}, 2, "picture"},
		"it fails on a new one too":  {textPDF("hello"), sabotaged{times: 9}, 2, "marker"},
		"a page that will not draw":  {noPage, sabotaged{}, 1, "marker"},
		"the engine was closed away": {textPDF("hello"), sabotaged{closed: true, times: 9}, 1, "nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := files.New(t.TempDir())
			sha, _, err := store.Put(context.Background(), bytes.NewReader(c.file), 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			s := c.opener
			s.e = newEngine(t, time.Minute)
			SaveThumbnail(context.Background(), &s, imaging.NewHeavy(), store, sha, "application/pdf")
			got := "nothing"
			if f, err := store.OpenDerived(sha, ThumbVariant); err == nil {
				data, _ := io.ReadAll(f)
				_ = f.Close()
				if got = "marker"; len(data) > 0 {
					got = "picture"
				}
			}
			if got != c.stored || s.opens != c.opens {
				t.Errorf("stored %s after %d opens, want %s after %d", got, s.opens, c.stored, c.opens)
			}
		})
	}
}

func TestAThumbnailIsTriedAgainAfterAFailedRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := files.New(t.TempDir())
	sha, _, err := store.Put(ctx, bytes.NewReader(textPDF("hello")), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	path, err := store.Path(sha)
	if err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, time.Minute)
	// A folder opens as a file does, and then every read of it fails.
	if err := errors.Join(os.Rename(path, path+".aside"), os.Mkdir(path, 0o700)); err != nil {
		t.Fatal(err)
	}
	SaveThumbnail(ctx, e, imaging.NewHeavy(), store, sha, "application/pdf")
	if f, err := store.OpenDerived(sha, ThumbVariant); err == nil {
		_ = f.Close()
		t.Error("a failed read left a thumbnail")
	}
	if err := errors.Join(os.Remove(path), os.Rename(path+".aside", path)); err != nil {
		t.Fatal(err)
	}
	SaveThumbnail(ctx, e, imaging.NewHeavy(), store, sha, "application/pdf")
	f, err := store.OpenDerived(sha, ThumbVariant)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if data, err := io.ReadAll(f); err != nil || len(data) == 0 {
		t.Errorf("%d bytes, %v, want a picture once the file reads", len(data), err)
	}
}

// Making a very large form's notes part of a page can take longer than a call may.
func TestAFileAlwaysTooSlowWithItsNotesIsTakenWithoutThem(t *testing.T) {
	var noted atomic.Int32
	slowly(t, func(q request) bool {
		if q.Op == opCount || q.Plain {
			return false
		}
		noted.Add(1)
		return true
	}, func(t *testing.T, _ *Engine, d *Doc) {
		if _, err := d.PageText(t.Context(), 1); !errors.Is(err, ErrTooSlow) {
			t.Fatalf("slow for the first time: %v, want ErrTooSlow", err)
		}
		// As a job's next try does, and then the reading and a look at the pages.
		time.Sleep(30 * time.Second)
		for range 3 {
			for n := 1; n <= 9; n++ {
				if _, err := d.PageText(t.Context(), n); err != nil {
					t.Fatalf("text of page %d: %v", n, err)
				}
				if _, err := d.ViewPage(t.Context(), n, false); err != nil {
					t.Fatalf("page %d: %v", n, err)
				}
			}
			time.Sleep(25 * time.Second)
		}
		if got := noted.Load(); got != 3 {
			t.Errorf("%d requests waited on the notes, want 3 before they rest for long", got)
		}
	})
}

// What is read or drawn is kept, so one slow moment must not cost it its notes.
func TestASlowMomentCostsAFileNoNotes(t *testing.T) {
	var busy atomic.Bool
	var plain atomic.Int32
	slowly(t, func(q request) bool {
		if q.Plain {
			plain.Add(1)
		}
		return !q.Plain && busy.Load()
	}, func(t *testing.T, _ *Engine, d *Doc) {
		busy.Store(true)
		if _, err := d.PageText(t.Context(), 1); !errors.Is(err, ErrTooSlow) {
			t.Errorf("at the slow moment: %v, want ErrTooSlow", err)
		}
		busy.Store(false)
		time.Sleep(30 * time.Second)
		for n := 1; n <= 2; n++ {
			if _, err := d.PageText(t.Context(), n); err != nil {
				t.Errorf("page %d after it: %v", n, err)
			}
		}
		if got := plain.Load(); got != 0 {
			t.Errorf("%d requests went without the notes", got)
		}
	})
}

func TestNotesThatWereTooSlowAreTriedAgainLater(t *testing.T) {
	var busy atomic.Bool
	var plain atomic.Bool
	slowly(t, func(q request) bool {
		plain.Store(q.Plain)
		return !q.Plain && busy.Load()
	}, func(t *testing.T, _ *Engine, d *Doc) {
		busy.Store(true)
		_, _ = d.PageText(t.Context(), 1)
		if _, err := d.PageText(t.Context(), 2); err != nil || !plain.Load() {
			t.Fatalf("slow twice: %v, without notes: %v", err, plain.Load())
		}
		busy.Store(false)
		time.Sleep(25 * time.Second)
		if _, err := d.PageText(t.Context(), 2); err != nil || plain.Load() {
			t.Errorf("later: %v, without notes: %v", err, plain.Load())
		}
	})
}

func TestLeavingASlowFormEarlyDoesNotRestIt(t *testing.T) {
	slowly(t, func(q request) bool { return q.Op != opCount && !q.Plain }, func(t *testing.T, _ *Engine, d *Doc) {
		for n := 1; n <= 4; n++ {
			ctx, leave := context.WithTimeout(t.Context(), 10*time.Second)
			if _, err := d.ViewPage(ctx, n, false); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("leaving page %d: %v", n, err)
			}
			leave()
		}
		if _, err := d.ViewPage(t.Context(), 1, false); err != nil {
			t.Errorf("opened again: %v", err)
		}
	})
}
