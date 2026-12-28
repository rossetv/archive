package imaging

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/rossetv/archive/internal/limits"
)

func writeImage(t *testing.T, name string, w, h int, enc func(*os.File, image.Image) error) string {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			im.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	p := filepath.Join(t.TempDir(), name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := enc(f, im); err != nil {
		t.Fatal(err)
	}
	return p
}

func encJPEG(f *os.File, im image.Image) error { return jpeg.Encode(f, im, nil) }
func encPNG(f *os.File, im image.Image) error  { return png.Encode(f, im) }

// hugePNG is a header-only PNG claiming 60000x60000 pixels.
func hugePNG(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 60000)
	binary.BigEndian.PutUint32(ihdr[4:], 60000)
	ihdr[8], ihdr[9] = 8, 2
	chunk := append([]byte("IHDR"), ihdr...)
	_ = binary.Write(&b, binary.BigEndian, uint32(13))
	b.Write(chunk)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	p := filepath.Join(t.TempDir(), "huge.png")
	if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDimensionsReadsHeaders(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		path string
		kind Kind
	}{
		"jpeg": {writeImage(t, "a.jpg", 40, 30, encJPEG), JPEG},
		"png":  {writeImage(t, "a.png", 40, 30, encPNG), PNG},
		"heic": {filepath.Join("testdata", "tiny.heic"), HEIC},
	} {
		w, h, err := Dimensions(context.Background(), nil, tc.path, tc.kind)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "heic" {
			if w != 64 || h != 48 {
				t.Errorf("heic: got %dx%d", w, h)
			}
		} else if w != 40 || h != 30 {
			t.Errorf("%s: got %dx%d", name, w, h)
		}
	}
}

func TestToJPEGRefusesOversizeFromHeaderAlone(t *testing.T) {
	t.Parallel()
	_, _, _, err := ToJPEG(context.Background(), nil, hugePNG(t), PNG)
	if err != ErrTooLarge {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
}

func TestToJPEGDownscalesLongSide(t *testing.T) {
	t.Parallel()
	p := writeImage(t, "big.png", limits.PageRenderLongSide*2, 400, encPNG)
	data, w, h, err := ToJPEG(context.Background(), nil, p, PNG)
	if err != nil {
		t.Fatal(err)
	}
	if w != limits.PageRenderLongSide || h != 200 {
		t.Errorf("got %dx%d", w, h)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != w || cfg.Height != h {
		t.Errorf("output is not a JPEG of the reported size: %v %v", cfg, err)
	}
}

func TestToJPEGKeepsSmallImageSize(t *testing.T) {
	t.Parallel()
	_, w, h, err := ToJPEG(context.Background(), nil, writeImage(t, "s.jpg", 50, 20, encJPEG), JPEG)
	if err != nil || w != 50 || h != 20 {
		t.Fatalf("got %dx%d %v", w, h, err)
	}
}

func TestToJPEGConvertsHEIC(t *testing.T) {
	t.Parallel()
	data, w, h, err := ToJPEG(context.Background(), nil, filepath.Join("testdata", "tiny.heic"), HEIC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil || w != 64 || h != 48 {
		t.Errorf("got %dx%d %v", w, h, err)
	}
}

func TestToJPEGWaitsForHeavySlotUntilContextEnds(t *testing.T) {
	t.Parallel()
	heavy := NewHeavy()
	_ = heavy.Acquire(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _, err := ToJPEG(ctx, heavy, writeImage(t, "s.jpg", 10, 10, encJPEG), JPEG)
	if err != context.Canceled {
		t.Fatalf("got %v", err)
	}
}

func TestDetect(t *testing.T) {
	t.Parallel()
	heic, _ := os.ReadFile(filepath.Join("testdata", "tiny.heic"))
	for want, head := range map[Kind][]byte{JPEG: {0xFF, 0xD8, 0xFF, 0xE0}, PNG: []byte("\x89PNG\r\n\x1a\n"), HEIC: heic[:32]} {
		if got, ok := Detect(head); !ok || got != want {
			t.Errorf("%s: got %q %v", want, got, ok)
		}
	}
	if _, ok := Detect([]byte("%PDF-1.7 whatever")); ok {
		t.Error("pdf detected as image")
	}
}

// jpegWithOrientation encodes a w x h image whose left half is red and right
// half blue, with an EXIF orientation tag.
func jpegWithOrientation(t *testing.T, w, h, orientation int) string {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{R: 255, A: 255}
			if x >= w/2 {
				c = color.RGBA{B: 255, A: 255}
			}
			im.SetRGBA(x, y, c)
		}
	}
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, im, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	// TIFF: little-endian, one IFD entry (orientation, SHORT, count 1).
	tiff := []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 0x01, 3, 0, 1, 0, 0, 0, byte(orientation), 0, 0, 0, 0, 0, 0, 0}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	var out bytes.Buffer
	out.Write(enc.Bytes()[:2])
	out.Write([]byte{0xFF, 0xE1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)})
	out.Write(seg)
	out.Write(enc.Bytes()[2:])
	p := filepath.Join(t.TempDir(), "o.jpg")
	if err := os.WriteFile(p, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestToJPEGAppliesExifOrientation(t *testing.T) {
	t.Parallel()
	// Orientation 6 means the file must be turned a quarter clockwise to be
	// upright: the 40x30 landscape becomes 30x40 and its left (red) half the top.
	data, w, h, err := ToJPEG(context.Background(), nil, jpegWithOrientation(t, 40, 30, 6), JPEG)
	if err != nil || w != 30 || h != 40 {
		t.Fatalf("%dx%d %v", w, h, err)
	}
	im, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	top, _, _, _ := im.At(15, 5).RGBA()
	_, _, bottom, _ := im.At(15, 35).RGBA()
	if top>>8 < 200 || bottom>>8 < 200 {
		t.Fatalf("red should be on top and blue below: %d %d", top>>8, bottom>>8)
	}
	// No tag leaves the photo as it is.
	_, w, h, err = ToJPEG(context.Background(), nil, jpegWithOrientation(t, 40, 30, 1), JPEG)
	if err != nil || w != 40 || h != 30 {
		t.Fatalf("%dx%d %v", w, h, err)
	}
}

func TestDetectNeedsAHEICBrandNotJustTheContainer(t *testing.T) {
	t.Parallel()
	box := func(major string, compat ...string) []byte {
		b := []byte("\x00\x00\x00\x1cftyp" + major + "\x00\x00\x00\x00")
		for _, c := range compat {
			b = append(b, c...)
		}
		return append(b, make([]byte, 32-len(b))...)
	}
	if _, ok := Detect(box("avif", "mif1", "miaf")); ok {
		t.Error("an AVIF file was taken for HEIC")
	}
	if _, ok := Detect(box("mif1", "msf1")); ok {
		t.Error("a bare container brand was taken for HEIC")
	}
	if k, ok := Detect(box("mif1", "miaf", "heic")); !ok || k != HEIC {
		t.Errorf("a HEIC brand among the compatible ones: %q %v", k, ok)
	}
	if k, ok := Detect(box("heic")); !ok || k != HEIC {
		t.Errorf("a HEIC major brand: %q %v", k, ok)
	}
}

func TestDimensionsAreThoseOfTheUprightPhoto(t *testing.T) {
	t.Parallel()
	for o := 1; o <= 8; o++ {
		path := jpegWithOrientation(t, 40, 30, o)
		_, w, h, err := ToJPEG(context.Background(), nil, path, JPEG)
		if err != nil {
			t.Fatal(err)
		}
		if dw, dh, err := Dimensions(context.Background(), nil, path, JPEG); err != nil || dw != w || dh != h {
			t.Errorf("orientation %d: %dx%d %v, the photo is shown %dx%d", o, dw, dh, err, w, h)
		}
	}
}

func TestFitJPEGKeepsWithinTheSideAndTheBytes(t *testing.T) {
	t.Parallel()
	p := writeImage(t, "a.png", 400, 200, encPNG)
	fit := func(side, most int) (image.Config, int) {
		data, err := FitJPEG(context.Background(), nil, p, PNG, side, most)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return cfg, len(data)
	}
	if cfg, _ := fit(100, 0); cfg.Width != 100 || cfg.Height != 50 {
		t.Errorf("side: %dx%d", cfg.Width, cfg.Height)
	}
	_, whole := fit(4096, 0)
	if cfg, n := fit(4096, whole/2); n > whole/2 || cfg.Width >= 400 {
		t.Errorf("bytes: %d of %d at %d wide", n, whole, cfg.Width)
	}
	if _, err := FitJPEG(context.Background(), nil, p, PNG, 100, 10); !errors.Is(err, ErrTooLarge) {
		t.Errorf("impossible size: %v", err)
	}
}
