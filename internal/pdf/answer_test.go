package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
)

func TestAnAnswerThatCannotBeRightFailsTheFileAndEndsItsProcess(t *testing.T) {
	draw := func(ctx context.Context, d *Doc) error { _, err := d.PageJPEGs(ctx, 1); return err }
	open := func(context.Context, *Doc) error { return nil }
	for name, c := range map[string]struct {
		op   op
		a    answer
		then func(context.Context, *Doc) error
	}{
		"no pages":               {opCount, answer{}, open},
		"pages below none":       {opCount, answer{Pages: -1}, open},
		"too many pages":         {opCount, answer{Pages: limits.MaxPages + 1}, open},
		"no picture":             {opRead, answer{}, draw},
		"a huge picture":         {opRead, answer{images: [][]byte{make([]byte, imaging.MaxPictureBytes+1)}}, draw},
		"huge pictures together": {opRead, answer{images: slices.Repeat([][]byte{make([]byte, imaging.MaxPictureBytes)}, 5)}, draw},
		"a page's text too long": {opText, answer{Text: Text{Kept: strings.Repeat("a", limits.MaxPageTextBytes+1)}},
			func(ctx context.Context, d *Doc) error { _, err := d.PageText(ctx, 1); return err }},
		"a size missing": {opSizes, answer{Sizes: make([]Size, 8)},
			func(ctx context.Context, d *Doc) error { _, err := d.PageSizes(ctx); return err }},
		"a place that is no number": {opFind, answer{Found: true, Box: [4]float64{0, math.NaN()}},
			func(ctx context.Context, d *Doc) error { _, _, _, _, _, err := d.Find(ctx, 1, "a"); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			counted(t, nil, 0, func(t *testing.T, e *Engine, all func() []started, files []string) {
				start := e.start
				e.start = func(dir string) (*child, error) {
					s, err := start(dir)
					if err != nil {
						return nil, err
					}
					// One that answers wrongly for the first file, whatever process it is.
					odd := fakeChild(func(q request) (answer, bool) {
						if q.Path == files[0] && q.Op == c.op {
							return c.a, true
						}
						return answer{Pages: 9, images: [][]byte{{1}}}, true
					})
					end := odd.end
					odd.end = func() { s.end(); end() }
					return odd, nil
				}
				d, err := e.Open(t.Context(), files[0])
				if err == nil {
					err = c.then(t.Context(), d)
				}
				if !errors.Is(err, ErrFailed) {
					t.Fatalf("%v, want ErrFailed", err)
				}
				now := all()
				if len(now) != 2 || alive(now) != 1 {
					t.Errorf("%d of %d processes left, want the one waiting of two", alive(now), len(now))
				}
				if err := read(t.Context(), e, files[1], 1); err != nil {
					t.Errorf("the next file: %v", err)
				}
			})
		})
	}
}

func TestEachAnswerMayBeAsLongAsTheLimit(t *testing.T) {
	big := [][]byte{bytes.Repeat([]byte{1}, imaging.MaxPictureBytes), bytes.Repeat([]byte{2}, imaging.MaxPictureBytes), {3}}
	path := write(t, textPDF("hello"))
	e := New(WithIdle(time.Minute))
	t.Cleanup(func() { _ = e.Close() })
	e.start = func(string) (*child, error) {
		return fakeChild(func(request) (answer, bool) { return answer{Pages: 9, images: big}, true }), nil
	}
	d, err := e.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 3; n++ {
		if got, err := d.PageJPEGs(t.Context(), n); err != nil || !slices.EqualFunc(got, big, bytes.Equal) {
			t.Fatalf("page %d: %d pictures, %v", n, len(got), err)
		}
	}
}

// derived is the thumbnail kept of sha, and whether one is, an empty one too.
func derived(t *testing.T, store *files.Store, sha, variant string) ([]byte, bool) {
	t.Helper()
	f, err := store.OpenDerived(sha, variant)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return data, true
}

func TestOnlyAPictureNoLongerThanAThumbnailIsKeptAsOne(t *testing.T) {
	for name, c := range map[string]struct{ size, kept int }{
		"the longest": {imaging.MaxThumbBytes, imaging.MaxThumbBytes},
		"a byte more": {imaging.MaxThumbBytes + 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			store := files.New(t.TempDir())
			sha, _, err := store.Put(t.Context(), bytes.NewReader(textPDF("hello")), 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			e := New(WithIdle(time.Minute))
			t.Cleanup(func() { _ = e.Close() })
			e.start = func(string) (*child, error) {
				return fakeChild(func(request) (answer, bool) {
					return answer{Pages: 1, images: [][]byte{make([]byte, c.size)}}, true
				}), nil
			}
			SaveThumbnail(t.Context(), e, imaging.NewHeavy(), store, sha, "application/pdf")
			if data, ok := derived(t, store, sha, ThumbVariant); !ok || len(data) != c.kept {
				t.Errorf("%d bytes kept (%v), want %d", len(data), ok, c.kept)
			}
		})
	}
}

func TestAStoredPictureTooLargeForAThumbnailGivesAnEmptySmallOne(t *testing.T) {
	store, sha := files.New(t.TempDir()), strings.Repeat("ab", 32)
	big, err := imaging.EncodeThumb(image.NewGray(image.Rect(0, 0, 2*limits.ThumbWidth, 10)))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutDerived(sha, ThumbVariant, big); err != nil {
		t.Fatal(err)
	}
	SaveSmallThumbnail(t.Context(), store, sha)
	if data, ok := derived(t, store, sha, SmallThumbVariant); !ok || len(data) != 0 {
		t.Errorf("%d bytes kept (%v), want an empty picture", len(data), ok)
	}
}

func TestTheWordsOfAnErrorAreCutOnAWholeCharacter(t *testing.T) {
	path := write(t, textPDF("hello"))
	e := New(WithIdle(time.Minute))
	t.Cleanup(func() { _ = e.Close() })
	e.start = func(string) (*child, error) {
		return fakeChild(func(request) (a answer, ok bool) {
			a.setErr(fmt.Errorf("%w: a%s", ErrInvalid, strings.Repeat("\u00e9", 100_000)))
			return a, true
		}), nil
	}
	_, err := e.Open(t.Context(), path)
	if !errors.Is(err, ErrInvalid) || len(err.Error()) > 1100 || !utf8.ValidString(err.Error()) {
		t.Errorf("%d bytes, valid %v, an ErrInvalid %v", len(err.Error()), utf8.ValidString(err.Error()), errors.Is(err, ErrInvalid))
	}
}

func TestAProcessThatTakesNoFilesIsReplacedAndHoldsNobodyUp(t *testing.T) {
	path, other := write(t, textPDF("hello")), write(t, textPDF("there"))
	e := New(WithIdle(time.Minute))
	var started atomic.Int32
	var pipes sync.Map
	e.start = func(string) (*child, error) {
		started.Add(1)
		ours, theirs, err := filePipe()
		if err != nil {
			return nil, err
		}
		pipes.Store(theirs, nil)
		c := fakeChild(func(request) (answer, bool) { return answer{Pages: 9}, true })
		end := c.end
		c.files, c.end = ours, func() { end(); _ = ours.Close(); _ = theirs.Close() }
		return c, nil
	}
	done := make(chan error, 1)
	go func() {
		// More calls than files fit on their way to one process.
		err := read(context.Background(), e, path, 9)
		for range 300 {
			err = errors.Join(err, read(context.Background(), e, path, 9))
		}
		done <- errors.Join(err, read(context.Background(), e, other, 1), e.Close())
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
		// One for each file and one kept ready would do without a replacement.
		if n := started.Load(); n < 4 {
			t.Errorf("%d processes started, so none was replaced", n)
		}
	case <-time.After(20 * time.Second):
		pipes.Range(func(theirs, _ any) bool { _ = theirs.(*os.File).Close(); return true })
		t.Fatal("a call still waits")
	}
}
