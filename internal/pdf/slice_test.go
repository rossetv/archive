package pdf

import (
	"context"
	"testing"
	"time"
)

func TestOnlyATallPageComesInSlices(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		box  string
		want int
	}{
		"upright page":     {"0 0 612 792", 1},
		"a long till roll": {"0 0 226 2000", 7},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEngine(t, time.Minute)
			d, err := e.Open(context.Background(), write(t, build([]string{
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
				"<< /Type /Page /Parent 2 0 R /MediaBox [" + c.box + "] >>",
			}, "")))
			if err != nil {
				t.Fatal(err)
			}
			got, err := d.PageJPEGs(context.Background(), 1)
			if err != nil || len(got) != c.want {
				t.Fatalf("%d images, %v; want %d", len(got), err, c.want)
			}
		})
	}
}
