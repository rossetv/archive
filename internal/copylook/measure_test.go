package copylook

import (
	"context"
	"image"
	"reflect"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestMeasureTellsTheRealPixels(t *testing.T) {
	t.Parallel()
	l := looker(t)
	sharp := image.NewRGBA(image.Rect(0, 0, 2480, 3508))
	scan300 := scanned(t, sharp)
	// A photo in a PDF whose page has as many points as it has pixels.
	wrapped := pdfOf(t, 1240, 1754, paperSheet())
	for name, c := range map[string]struct {
		newer, older         Scan
		wantNewer, wantOlder api.CopySeen
	}{
		"a wrapped photo beside a scan": {wrapped, scan300,
			api.CopySeen{Pages: 1, DPI: 150, Pixels: 1754}, api.CopySeen{Pages: 1, DPI: 300, Pixels: 3508}},
		"a photo beside a typed page": {photo(t, paperSheet()), scanned(t, nil, nil),
			api.CopySeen{Pages: 1, DPI: 150, Pixels: 1754}, api.CopySeen{Pages: 2, Typed: true, Later: []api.CopySheet{{Typed: true}}}},
		"small pictures after a sharp first page": {scanned(t, sharp, paperSheet(), nil), scan300,
			api.CopySeen{Pages: 3, DPI: 300, Pixels: 3508, Later: []api.CopySheet{{Pixels: 1754}, {Typed: true}}}, api.CopySeen{Pages: 1, DPI: 300, Pixels: 3508}},
	} {
		newer, older, err := l.Measure(context.Background(), c.newer, c.older)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, got := range []struct{ got, want api.CopySeen }{{newer, c.wantNewer}, {older, c.wantOlder}} {
			if !reflect.DeepEqual(got.got, got.want) {
				t.Errorf("%s: %+v, want %+v", name, got.got, got.want)
			}
		}
	}
}
