package pdf

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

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
		"no pages":         {opCount, answer{}, open},
		"pages below none": {opCount, answer{Pages: -1}, open},
		"too many pages":   {opCount, answer{Pages: limits.MaxPages + 1}, open},
		"no picture":       {opRead, answer{}, draw},
		"a huge picture":   {opRead, answer{images: [][]byte{make([]byte, imaging.MaxAnswerBytes+1)}}, draw},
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
	big := bytes.Repeat([]byte{1}, imaging.MaxAnswerBytes*2/3)
	path := write(t, textPDF("hello"))
	e := New(WithIdle(time.Minute))
	t.Cleanup(func() { _ = e.Close() })
	e.start = func(string) (*child, error) {
		return fakeChild(func(request) (answer, bool) { return answer{Pages: 9, images: [][]byte{big}}, true }), nil
	}
	d, err := e.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 3; n++ {
		if got, err := d.PageJPEGs(t.Context(), n); err != nil || len(got) != 1 || !bytes.Equal(got[0], big) {
			t.Fatalf("page %d: %d pictures, %v", n, len(got), err)
		}
	}
}
