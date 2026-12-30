package pdf

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
)

// build assembles a PDF from object bodies (object i+1 is objs[i]) with a
// correct xref table. trailerExtra is added to the trailer dictionary.
func build(objs []string, trailerExtra string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R %s>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, trailerExtra, x)
	return b.Bytes()
}

func stream(dict, body string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(body), body)
}

// textPDF has one page per string, each showing that text.
func textPDF(pages ...string) []byte {
	kids := ""
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	for i, t := range pages {
		kids += fmt.Sprintf("%d 0 R ", 4+2*i)
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", 5+2*i),
			stream("", fmt.Sprintf("BT /F1 18 Tf 50 700 Td (%s) Tj ET", t)))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages))
	return build(objs, "")
}

// longText is at least n bytes for textPDF, shown a piece at a time as pdfium
// cuts a longer one.
func longText(n int) string {
	piece := strings.Repeat("words ", 1000)
	return strings.Repeat(piece+") Tj (", n/len(piece)+1)
}

// imagePDF is one page with a 2x2 grey image and no text, of the given size.
func imagePDF(w, h int) []byte {
	return build([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Contents 4 0 R /Resources << /XObject << /Im 5 0 R >> >> >>", w, h),
		stream("", fmt.Sprintf("q %d 0 0 %d 0 0 cm /Im Do Q", w, h)),
		stream("/Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceGray /BitsPerComponent 8", "\x00\x80\xc0\xff"),
	}, "")
}

// encryptedPDF declares standard encryption with made-up keys, so opening
// without the password fails.
func encryptedPDF() []byte {
	o := strings.Repeat("0", 64)
	return build([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] >>",
		fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /P -4 /O <%s> /U <%s> >>", o, o),
	}, "/Encrypt 4 0 R /ID [<00112233445566778899aabbccddeeff> <00112233445566778899aabbccddeeff>] ")
}

func write(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "in.pdf")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func newEngine(t *testing.T, idle time.Duration) *Engine {
	t.Helper()
	e := New(WithIdle(idle))
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func TestTextPDFGivesItsTextAndRendersToCap(t *testing.T) {
	ctx := context.Background()
	e := newEngine(t, time.Minute)
	d, err := e.Open(ctx, write(t, textPDF("Hello Archive", "Second page")))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close(ctx)
	if d.Pages != 2 {
		t.Fatalf("pages = %d", d.Pages)
	}
	for i, want := range []string{"Hello Archive", "Second page"} {
		got, err := d.PageText(ctx, i+1)
		if err != nil || !strings.Contains(got.Kept, want) {
			t.Fatalf("page %d text = %q, %v", i+1, got.Kept, err)
		}
	}
	data, w, h, err := d.RenderPage(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != w || b.Dy() != h || max(w, h) != limits.PageRenderLongSide {
		t.Fatalf("rendered %dx%d (decoded %v), want long side %d", w, h, b, limits.PageRenderLongSide)
	}
	if _, err := d.PageText(ctx, 3); err == nil {
		t.Fatal("page past the end was accepted")
	}
}

func TestTheTextOfAPageIsCutAtItsLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := newEngine(t, time.Minute).Open(ctx, write(t, textPDF(longText(limits.MaxPageTextBytes+1))))
	if err != nil {
		t.Fatal(err)
	}
	if text, err := d.PageText(ctx, 1); err != nil || len(text.Kept) != limits.MaxPageTextBytes || text.Size <= limits.MaxPageTextBytes {
		t.Errorf("%d of %d bytes, %v, want %d", len(text.Kept), text.Size, err, limits.MaxPageTextBytes)
	}
}

func TestHugePageIsRenderedWithinThePixelCap(t *testing.T) {
	ctx := context.Background()
	e := newEngine(t, time.Minute)
	d, err := e.Open(ctx, write(t, imagePDF(14400, 7200)))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close(ctx)
	if txt, err := d.PageText(ctx, 1); err != nil || strings.TrimSpace(txt.Kept) != "" {
		t.Fatalf("image-only text = %q, %v", txt.Kept, err)
	}
	_, w, h, err := d.RenderPage(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if w != limits.PageRenderLongSide || h != limits.PageRenderLongSide/2 {
		t.Fatalf("rendered %dx%d", w, h)
	}
}

func TestOpenErrors(t *testing.T) {
	ctx := context.Background()
	e := newEngine(t, time.Minute)
	pages := make([]string, limits.MaxPages+1)
	for i := range pages {
		pages[i] = "x"
	}
	for _, c := range []struct {
		name string
		data []byte
		want error
	}{
		{"password protected", encryptedPDF(), ErrEncrypted},
		{"not a pdf", []byte("just some text, not a pdf"), ErrInvalid},
		{"truncated", textPDF("Hello")[:40], ErrInvalid},
		{"too many pages", textPDF(pages...), ErrTooManyPages},
	} {
		if _, err := e.Open(ctx, write(t, c.data)); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := e.Open(ctx, filepath.Join(t.TempDir(), "gone.pdf")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
	// The engine still works after the failures.
	d, err := e.Open(ctx, write(t, textPDF("ok")))
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close(ctx)
}

func TestEngineStartsLazilyClosesIdleAndRestarts(t *testing.T) {
	ctx := context.Background()
	e := newEngine(t, 100*time.Millisecond)
	if e.Running() {
		t.Fatal("engine running before first use")
	}
	path := write(t, textPDF("again"))
	d, err := e.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Running() {
		t.Fatal("engine not running after open")
	}
	// An open document holds nothing: the engine stops under it and starts
	// again for its next page.
	deadline := time.Now().Add(10 * time.Second)
	for e.Running() {
		if time.Now().After(deadline) {
			t.Fatal("engine did not close when idle")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if text, err := d.PageText(ctx, 1); err != nil || !strings.Contains(text.Kept, "again") {
		t.Fatalf("after idle close: %q, %v", text.Kept, err)
	}
	// Closing the engine under an open document is reported, not a crash.
	_ = e.Close()
	if _, err := d.PageText(ctx, 1); !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	d, err = e.Open(ctx, path)
	if err != nil {
		t.Fatalf("open after Close: %v", err)
	}
	_ = d.Close(ctx)
}

func TestCacheDirKeepsCompiledCodeForTheNextStart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	e := New(WithCacheDir(dir))
	t.Cleanup(func() { _ = e.Close() })
	path := write(t, textPDF("cached"))
	for range 2 {
		d, err := e.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if text, err := d.PageText(ctx, 1); err != nil || !strings.Contains(text.Kept, "cached") {
			t.Fatalf("text %q, %v", text.Kept, err)
		}
		_ = d.Close(ctx)
		_ = e.Close()
		if len(cacheFiles(t, dir)) == 0 {
			t.Fatal("no compiled code was written into the cache folder")
		}
	}
}

// cacheFiles lists the files wazero wrote below the version folders of dir.
func cacheFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestDamagedCacheEntryIsRebuiltAtTheNextStart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := write(t, textPDF("rebuilt"))
	e := New(WithCacheDir(dir))
	t.Cleanup(func() { _ = e.Close() })
	d, err := e.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close(ctx)
	_ = e.Close()
	files := cacheFiles(t, dir)
	if len(files) == 0 {
		t.Fatal("no cache entry to damage")
	}
	for _, f := range files {
		if err := os.Truncate(f, 10); err != nil {
			t.Fatal(err)
		}
	}
	d, err = e.Open(ctx, path)
	if err != nil {
		t.Fatalf("open with a damaged cache: %v", err)
	}
	if text, err := d.PageText(ctx, 1); err != nil || !strings.Contains(text.Kept, "rebuilt") {
		t.Fatalf("text %q, %v", text.Kept, err)
	}
	_ = d.Close(ctx)
	_ = e.Close()
	if len(cacheFiles(t, dir)) == 0 {
		t.Fatal("the damaged cache was removed and not rebuilt")
	}
	for _, f := range cacheFiles(t, dir) {
		if fi, err := os.Stat(f); err != nil || fi.Size() <= 10 {
			t.Fatalf("cache entry %s was not rebuilt: %v", f, err)
		}
	}
}

func TestStartRemovesCacheFoldersOfOtherVersions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	old := filepath.Join(dir, "wazero-v0.0.1-old-os")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	e := New(WithCacheDir(dir))
	t.Cleanup(func() { _ = e.Close() })
	d, err := e.Open(ctx, write(t, textPDF("x")))
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close(ctx)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old version folder still there: %v", err)
	}
	if len(cacheFiles(t, dir)) == 0 {
		t.Fatal("the current cache was removed too")
	}
}

func TestFitLongSide(t *testing.T) {
	for _, c := range []struct {
		pw, ph float64
		w, h   int
	}{
		{612, 792, 1236, 1600},
		{14400, 7200, 1600, 800},
		{1, 1000, 2, 1600},
		{10, 100000, 1, 1600},
		{0, 5, 0, 0},
	} {
		if w, h := fitLongSide(c.pw, c.ph, 1600); w != c.w || h != c.h {
			t.Errorf("fit(%v,%v) = %dx%d, want %dx%d", c.pw, c.ph, w, h, c.w, c.h)
		}
	}
}

func TestSharedHeavySlotBlocksOpenUntilContextEnds(t *testing.T) {
	h := imaging.NewHeavy()
	e := New(WithHeavy(h))
	t.Cleanup(func() { _ = e.Close() })
	_ = h.Acquire(context.Background()) // an image decode holds the slot
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := e.Open(ctx, write(t, textPDF("hello"))); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	h.Release()
	d, err := e.Open(context.Background(), write(t, textPDF("hello")))
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close(context.Background())
}

func TestIdleTimerFiringWhileSlotBusyStillClosesEngine(t *testing.T) {
	ctx := context.Background()
	h := imaging.NewHeavy()
	e := New(WithHeavy(h), WithIdle(100*time.Millisecond))
	t.Cleanup(func() { _ = e.Close() })
	d, err := e.Open(ctx, write(t, textPDF("hello")))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	// An image decode holds the slot past the idle time and re-arms nothing.
	_ = h.Acquire(ctx)
	time.Sleep(300 * time.Millisecond)
	h.Release()
	time.Sleep(500 * time.Millisecond)
	if e.Running() {
		t.Fatal("engine still loaded after the slot was freed")
	}
}

// scanPDF is one 612x792 page with the given content operators over a 2x2
// grey image /Im and a form /Fm that draws /Im across its unit box.
func scanPDF(content string) []byte {
	img := stream("/Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceGray /BitsPerComponent 8", "\x00\x80\xc0\xff")
	form := stream("/Type /XObject /Subtype /Form /BBox [0 0 1 1] /Resources << /XObject << /Im 5 0 R >> >>", "q 1 0 0 1 0 0 cm /Im Do Q")
	return build([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /XObject << /Im 5 0 R /Fm 6 0 R >> >> >>",
		stream("", content),
		img,
		form,
	}, "")
}

func TestHasImageCountsOnlyImagesCoveringHalfThePage(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{"full-page image", "q 612 0 0 792 0 0 cm /Im Do Q", true},
		{"small signature image", "q 120 0 0 40 400 100 cm /Im Do Q", false},
		{"full-page image inside a form", "q 612 0 0 792 0 0 cm /Fm Do Q", true},
		{"small image inside a form", "q 120 0 0 40 400 100 cm /Fm Do Q", false},
		{"two images that together cover half", "q 612 0 0 250 0 0 cm /Im Do Q q 612 0 0 250 0 300 cm /Im Do Q", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEngine(t, time.Minute)
			d, err := e.Open(context.Background(), write(t, scanPDF(c.content)))
			if err != nil {
				t.Fatal(err)
			}
			got, err := d.HasImage(context.Background(), 1)
			if err != nil || got != c.want {
				t.Errorf("HasImage = %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

func TestFindPlacesTextOnThePage(t *testing.T) {
	ctx := context.Background()
	e := New()
	t.Cleanup(func() { _ = e.Close() })
	path := filepath.Join(t.TempDir(), "a.pdf")
	if err := os.WriteFile(path, textPDF("Total due 40 on 2 February"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := e.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(ctx) }()
	// The line starts 50 points in and 92 points down a 612 by 792 page.
	x, y, w, h, ok, err := d.Find(ctx, 1, "total DUE")
	if err != nil || !ok || x < 0.07 || x > 0.1 || y < 0.08 || y > 0.12 || w < 0.05 || w > 0.3 || h <= 0 || h > 0.04 {
		t.Errorf("box = %v %v %v %v, %v, %v", x, y, w, h, ok, err)
	}
	if _, _, _, _, ok, err := d.Find(ctx, 1, "3 March"); ok || err != nil {
		t.Errorf("text the page does not hold: %v, %v", ok, err)
	}
}

// scanImage is a grey A4 scan at 300 dpi, 26 MB once decoded, compressed to
// next to nothing or stored as it is.
func scanImage(compressed bool) string {
	const w, h = 2480, 3508
	filter, data := "", bytes.Repeat([]byte{0x40}, 3*w*h)
	if compressed {
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		_, _ = zw.Write(data)
		_ = zw.Close()
		filter, data = "/Filter /FlateDecode", z.Bytes()
	}
	return stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 %s", w, h, filter), string(data))
}

// a4Scan is one page filled by a scan.
func a4Scan(compressed bool) []byte {
	return build([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /XObject << /Im 5 0 R >> >> >>",
		stream("", "q 595 0 0 842 0 0 cm /Im Do Q"),
		scanImage(compressed),
	}, "")
}

// scansPDF is one page, 4 by 4 units, filled by 16 scans, each its own image;
// inForm puts them in a form that the page draws.
func scansPDF(inForm bool) []byte {
	var draw, names strings.Builder
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "", "", ""}
	img := scanImage(true)
	for i := range 16 {
		fmt.Fprintf(&draw, "q 100 0 0 100 %d %d cm /Im%d Do Q ", i%4*100, i/4*100, i)
		fmt.Fprintf(&names, "/Im%d %d 0 R ", i, len(objs)+1)
		objs = append(objs, img)
	}
	content := draw.String()
	if inForm {
		content = "/Fm Do"
	}
	objs[2] = fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 400] /Contents 4 0 R /Resources << /XObject << /Fm 5 0 R %s >> >> >>", &names)
	objs[3] = stream("", content)
	objs[4] = stream(fmt.Sprintf("/Type /XObject /Subtype /Form /BBox [0 0 400 400] /Resources << /XObject << %s >> >>", &names), draw.String())
	return build(objs, "")
}

// The scans together take more memory than the engine has.
func TestAPageOfManyScansIsDrawnWholeOrRefused(t *testing.T) {
	t.Parallel()
	for name, inForm := range map[string]bool{"on the page": false, "in a form": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			e := newEngine(t, time.Minute)
			d, err := e.Open(ctx, write(t, scansPDF(inForm)))
			if err != nil {
				t.Fatal(err)
			}
			data, w, h, err := d.RenderPage(ctx, 1)
			if inForm && errors.Is(err, ErrFailed) {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			img, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			missing := 0
			for i := range 16 {
				if r, _, _, _ := img.At((2*(i%4)+1)*w/8, (2*(i/4)+1)*h/8).RGBA(); r > 0x8000 {
					missing++
				}
			}
			if missing > 0 {
				t.Errorf("%d of 16 scans left out with no error", missing)
			}
		})
	}
}

// Each case asks for more than the engine's memory holds, were it all kept
// until the documents close.
func TestEveryOneOfManyOpenScansDrawsItsImage(t *testing.T) {
	for name, c := range map[string]struct {
		compressed bool
		open       int
	}{
		"decoded images": {true, 16},
		"large files":    {false, 10},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e := newEngine(t, time.Minute)
			path := write(t, a4Scan(c.compressed))
			var blank []int
			for i := range c.open {
				d, err := e.Open(ctx, path)
				if err != nil {
					t.Fatalf("scan %d: %v", i+1, err)
				}
				defer func() { _ = d.Close(ctx) }()
				data, w, h, err := d.RenderPage(ctx, 1)
				if err != nil {
					t.Fatalf("scan %d: %v", i+1, err)
				}
				img, err := jpeg.Decode(bytes.NewReader(data))
				if err != nil {
					t.Fatalf("scan %d: %v", i+1, err)
				}
				if r, _, _, _ := img.At(w/2, h/2).RGBA(); r > 0x8000 {
					blank = append(blank, i+1)
				}
			}
			if len(blank) > 0 {
				t.Errorf("scans drawn blank with no error: %v", blank)
			}
		})
	}
}

func TestPageSizesHaveTheShapeOfTheDrawnPages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	boxes := []string{
		"/MediaBox [0 0 612 792]",
		"/MediaBox [0 0 612 792] /Rotate 90",
		"/MediaBox [0 0 200 900] /Rotate 270",
		"/MediaBox [0 0 612 792] /CropBox [50 50 350 250]",
		"/MediaBox [0 0 612 792] /UserUnit 2",
	}
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", ""}
	kids := ""
	for i, b := range boxes {
		kids += fmt.Sprintf("%d 0 R ", 3+i)
		objs = append(objs, "<< /Type /Page /Parent 2 0 R "+b+" >>")
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(boxes))
	d, err := newEngine(t, time.Minute).Open(ctx, write(t, build(objs, "")))
	if err != nil {
		t.Fatal(err)
	}
	sizes, err := d.PageSizes(ctx)
	if err != nil || len(sizes) != len(boxes) {
		t.Fatalf("%v, %v", sizes, err)
	}
	for i, s := range sizes {
		_, w, h, err := d.RenderPage(ctx, i+1)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := s.W/s.H, float64(w)/float64(h); math.Abs(got/want-1) > 0.005 {
			t.Errorf("page %d (%s): %v by %v, drawn %d by %d", i+1, boxes[i], s.W, s.H, w, h)
		}
	}
}

func TestImageSizeIsThatOfTheLargestPicture(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	img := func(w, h int) string {
		return stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8", w, h), strings.Repeat("\x80", w*h))
	}
	page := func(content string) []byte {
		return build([]string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /XObject << /Small 5 0 R /Fm 6 0 R >> >> >>",
			stream("", content),
			img(4, 3),
			stream("/Type /XObject /Subtype /Form /BBox [0 0 1 1] /Resources << /XObject << /Big 7 0 R >> >>", "/Big Do"),
			img(30, 40),
		}, "")
	}
	for name, c := range map[string]struct {
		content string
		w, h    int
	}{
		"a small one drawn large, and a large one in a form": {"q 612 0 0 792 0 0 cm /Small Do Q q 10 0 0 10 0 0 cm /Fm Do Q", 30, 40},
		"one picture": {"q 100 0 0 100 0 0 cm /Small Do Q", 4, 3},
		"none":        {"", 0, 0},
	} {
		e := newEngine(t, time.Minute)
		d, err := e.Open(ctx, write(t, page(c.content)))
		if err != nil {
			t.Fatal(err)
		}
		w, h, err := d.ImageSize(ctx, 1)
		if err != nil || w != c.w || h != c.h {
			t.Errorf("%s: ImageSize = %d, %d, %v; want %d, %d", name, w, h, err, c.w, c.h)
		}
	}
}
