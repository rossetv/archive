package pdf

import (
	"context"
	"testing"
	"time"
)

// pagePDF is one 612x792 page of Helvetica with the given content operators;
// extra is added to the page's dictionary.
func pagePDF(extra, content string) []byte {
	return build([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " + extra + " /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		stream("", content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}, "")
}

type box struct{ x, y, w, h float64 }

// covers allows for the rounding to whole device units.
func (b box) covers(o box) bool {
	const e = 0.001
	return b.x <= o.x+e && b.y <= o.y+e && b.x+b.w >= o.x+o.w-e && b.y+b.h >= o.y+o.h-e
}

func finder(t *testing.T, data []byte) func(string) box {
	t.Helper()
	ctx := context.Background()
	d, err := newEngine(t, time.Minute).Open(ctx, write(t, data))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(ctx) })
	return func(text string) box {
		t.Helper()
		x, y, w, h, ok, err := d.Find(ctx, 1, text)
		if err != nil || !ok {
			t.Fatalf("Find(%q) = %v, %v", text, ok, err)
		}
		return box{x, y, w, h}
	}
}

func TestFindMarksTheFirstLineOfAValueCopiedWithItsLineBreak(t *testing.T) {
	t.Parallel()
	find := finder(t, pagePDF("", "BT /F1 18 Tf 50 700 Td (Acme Widgets) Tj 0 -20 Td (Limited) Tj ET"))
	got, first, second := find("Acme Widgets\r\n  Limited"), find("Acme Widgets"), find("Limited")
	if !got.covers(first) || got.y+got.h > second.y+second.h/2 {
		t.Errorf("box = %+v, first line %+v, second %+v", got, first, second)
	}
}

func TestFindCoversAllOfAValueSetInTwoSizes(t *testing.T) {
	t.Parallel()
	for name, data := range map[string][]byte{
		"upright": pagePDF("", "BT /F1 12 Tf 50 700 Td (Total ) Tj /F1 30 Tf (1234) Tj /F1 12 Tf ( EUR) Tj ET"),
		// Drawn sideways on a turned page, so it reads left to right.
		"turned page": pagePDF("/Rotate 90", "BT /F1 12 Tf 0 1 -1 0 300 50 Tm (Total ) Tj /F1 30 Tf (1234) Tj /F1 12 Tf ( EUR) Tj ET"),
	} {
		t.Run(name, func(t *testing.T) {
			find := finder(t, data)
			got := find("Total 1234 EUR")
			for _, part := range []string{"Total", "1234", "EUR"} {
				if p := find(part); !got.covers(p) {
					t.Errorf("box = %+v, leaves out %q at %+v", got, part, p)
				}
			}
		})
	}
}

func TestFindPlacesTextWhereAPageTurnedSidewaysShowsIt(t *testing.T) {
	t.Parallel()
	// 50 points from the left and 700 up, which a quarter turn shows near the
	// top right, running down.
	got := finder(t, pagePDF("/Rotate 90", "BT /F1 18 Tf 50 700 Td (Total due) Tj ET"))("Total due")
	if got.x < 0.85 || got.y > 0.1 || got.h <= got.w {
		t.Errorf("box = %+v", got)
	}
}

func TestFindMarksOnlyAWholeWordOrNumber(t *testing.T) {
	t.Parallel()
	find := finder(t, pagePDF("", "BT /F1 18 Tf 50 700 Td (Annual 12/04/2022 1,240.00) Tj 0 -40 Td (Ann 2/04/2022 240.00) Tj ET"))
	for _, value := range []string{"Ann", "2/04/2022", "240.00"} {
		if got := find(value); got.y < 0.12 {
			t.Errorf("%q marked on the first line at %+v", value, got)
		}
	}
}
