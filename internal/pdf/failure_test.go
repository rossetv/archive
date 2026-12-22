package pdf

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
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
	_ = e.child.cmd.Process.Kill()

	if _, _, _, err = hit.RenderPage(ctx, 1); !errors.Is(err, ErrFailed) {
		t.Fatalf("err = %v, want ErrFailed", err)
	}
	if e.Running() {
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

func TestAnOrdinaryErrorKeepsTheEngine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEngine(t, time.Minute)
	if _, err := e.Open(ctx, write(t, textPDF("hello"))); err != nil {
		t.Fatal(err)
	}
	first := e.child
	if _, err := e.Open(ctx, write(t, []byte("not a PDF"))); !errors.Is(err, ErrInvalid) || e.child != first {
		t.Fatalf("broken header: %v, engine kept: %t", err, e.child == first)
	}
}

func TestATrapIsAFailureAndNotAnInvalidFile(t *testing.T) {
	t.Parallel()
	var w worker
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
			_ = s.e.child.cmd.Process.Kill()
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
