package pdf

import (
	"bytes"
	"context"
	"errors"
	"io"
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
	e.inst = failing{Pdfium: e.inst, draw: errTrap}

	_, _, _, err = hit.RenderPage(ctx, 1)
	if !errors.Is(err, ErrFailed) || strings.Contains(err.Error(), "\n") {
		t.Fatalf("err = %v, want ErrFailed on one line", err)
	}
	if e.Running() {
		t.Fatal("the failed instance is still loaded")
	}
	for _, d := range []*Doc{beside, hit} {
		if data, _, _, err := d.RenderPage(ctx, 1); err != nil || len(data) == 0 {
			t.Fatalf("after the failure: %d bytes, %v", len(data), err)
		}
		if err := d.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e.docs != 0 {
		t.Errorf("%d documents still counted, the engine would never stop", e.docs)
	}
	if _, err := hit.PageText(ctx, 1); !errors.Is(err, ErrClosed) {
		t.Errorf("a closed document: %v, want ErrClosed", err)
	}
}

func TestAnOrdinaryErrorKeepsTheInstanceAndAFailedOpenIsNotAnInvalidFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEngine(t, time.Minute)
	path := write(t, textPDF("hello"))
	d, err := e.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(ctx) }()
	gen := e.gen
	if _, err := e.Open(ctx, write(t, []byte("not a PDF"))); !errors.Is(err, ErrInvalid) || e.gen != gen {
		t.Fatalf("broken header: %v, generation %d then %d", err, gen, e.gen)
	}
	e.inst = failing{Pdfium: e.inst, open: errTrap}
	if _, err := e.Open(ctx, path); !errors.Is(err, ErrFailed) || errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrFailed only", err)
	}
}

// sabotaged hands out documents on an instance that then fails to draw.
type sabotaged struct {
	e      *Engine
	draw   error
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
			s.e.inst = failing{Pdfium: s.e.inst, draw: s.draw}
		}
	}
	return d, err
}

func TestThumbnailOfAPageThatFailsToDraw(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		opener sabotaged
		opens  int
		// stored is what is kept: a picture, the empty marker or nothing.
		stored string
	}{
		"the engine failed once":     {sabotaged{draw: errTrap, times: 1}, 2, "picture"},
		"it fails on a new one too":  {sabotaged{draw: errTrap, times: 9}, 2, "marker"},
		"a page that will not draw":  {sabotaged{draw: errors.New("no"), times: 9}, 1, "marker"},
		"the engine was closed away": {sabotaged{closed: true, times: 9}, 1, "nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := files.New(t.TempDir())
			sha, _, err := store.Put(context.Background(), bytes.NewReader(textPDF("hello")), 1<<20)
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
