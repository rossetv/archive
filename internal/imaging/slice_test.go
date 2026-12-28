package imaging

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func sliceHeights(t *testing.T, img image.Image) []int {
	t.Helper()
	slices, err := Slices(img, 1600)
	if err != nil {
		t.Fatal(err)
	}
	var heights []int
	for _, s := range slices {
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(s))
		if err != nil {
			t.Fatal(err)
		}
		heights = append(heights, cfg.Height)
	}
	return heights
}

func TestATallPictureIsCutAtABlankRow(t *testing.T) {
	t.Parallel()
	img := image.NewGray(image.Rect(0, 0, 100, 3000))
	for y := range 3000 {
		for x := range 100 {
			if (x+y)%2 == 0 || y >= 1450 && y < 1460 {
				img.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	got := sliceHeights(t, img)
	if len(got) != 2 || got[0] < 1450 || got[0] >= 1460 || got[0]+got[1] != 3000 {
		t.Fatalf("slice heights %v, want a cut inside rows 1450-1459 that loses none", got)
	}
}

func TestAVeryTallPictureIsCutIntoAtMostTwelveSlices(t *testing.T) {
	t.Parallel()
	img := image.NewGray(image.Rect(0, 0, 100, 40000))
	// Blank rows early in each window pull every cut as high as it may go.
	for y := range 40000 {
		for x := range 100 {
			if (x+y)%2 == 0 && y%4000 > 3000 {
				img.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	got := sliceHeights(t, img)
	total := 0
	for _, h := range got {
		total += h
		if h > 1600 {
			t.Errorf("slice of %d rows, want at most 1600", h)
		}
	}
	if len(got) > 12 || total != 12*1600 {
		t.Fatalf("slices %v (%d rows), want at most 12 holding the whole picture", got, total)
	}
}

// jpegHeader is a JPEG that stops after its frame header, enough to size it.
func jpegHeader(t *testing.T, sof byte, w, h uint16) string {
	t.Helper()
	// The JFIF segment lets the size be read without the rest of the file.
	b := append([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 16}, "JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00"...)
	b = append(b, 0xFF, sof, 0, 17, 8)
	b = binary.BigEndian.AppendUint16(b, h)
	b = binary.BigEndian.AppendUint16(b, w)
	b = append(b, 3, 1, 0x22, 0, 2, 0x11, 1, 3, 0x11, 1)
	path := filepath.Join(t.TempDir(), "header.jpg")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOnlyABaselineJPEGMayHoldFiftyMegapixels(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		sof      byte
		w, h     uint16
		tooLarge bool
	}{
		"baseline, 48 megapixels":    {0xC0, 8000, 6000, false},
		"baseline, 56 megapixels":    {0xC0, 8000, 7000, true},
		"progressive, 40 megapixels": {0xC2, 8000, 5000, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := ToJPEG(context.Background(), nil, jpegHeader(t, c.sof, c.w, c.h), JPEG)
			if err == nil || errors.Is(err, ErrTooLarge) != c.tooLarge {
				t.Fatalf("err = %v, want too large: %v", err, c.tooLarge)
			}
		})
	}
}

// frameHeader is a JPEG that ends where its first scan would start, each plane
// at full size unless the first is sampled more finely.
func frameHeader(t *testing.T, sof byte, w, h uint16, planes int, first byte) string {
	t.Helper()
	b := []byte{0xFF, 0xD8, 0xFF, sof, 0, byte(8 + 3*planes), 8}
	b = binary.BigEndian.AppendUint16(b, h)
	b = binary.BigEndian.AppendUint16(b, w)
	b = append(b, byte(planes))
	for i := range planes {
		s := byte(0x11)
		if i == 0 || (planes == 4 && i == 3) {
			s = first
		}
		b = append(b, byte(i+1), s, 0)
	}
	b = append(b, 0xFF, 0xDA, 0, 2)
	path := filepath.Join(t.TempDir(), "frame.jpg")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAPictureThatNeedsMoreMemoryThanThereIsIsRefusedBeforeDecoding(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		sof      byte
		w, h     uint16
		planes   int
		sampling byte
		refused  bool
	}{
		"progressive CMYK, 25 megapixels":            {0xC2, 5000, 5000, 4, 0x11, true},
		"progressive CMYK, 25 megapixels, half tint": {0xC2, 5000, 5000, 4, 0x22, false},
		"progressive colour, 25 megapixels":          {0xC2, 5000, 5000, 3, 0x11, false},
		"progressive grey, 25 megapixels":            {0xC2, 5000, 5000, 1, 0x11, false},
		"baseline CMYK, 25 megapixels":               {0xC0, 5000, 5000, 4, 0x11, false},
		"a phone photo of 48 megapixels":             {0xC0, 8064, 6048, 3, 0x22, false},
		"a grey scan of A4 at 600 dpi":               {0xC0, 4960, 7016, 1, 0x11, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := ToJPEG(context.Background(), nil, frameHeader(t, c.sof, c.w, c.h, c.planes, c.sampling), JPEG)
			// There is no picture after the header, so whatever is let in turns out broken.
			// A refusal for memory is also one for size, which callers record.
			if err == nil || errors.Is(err, ErrTooHeavy) != c.refused || errors.Is(err, ErrTooLarge) != c.refused {
				t.Fatalf("err = %v, want refused for memory: %v", err, c.refused)
			}
		})
	}
}
