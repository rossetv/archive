package imaging

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// The fixture's colr box says nclx with unspecified primaries.
var nclx = []byte{0, 0, 0, 19, 'c', 'o', 'l', 'r', 'n', 'c', 'l', 'x', 0, 2}

// withICC is the fixture with an ICC profile of those red and green in its colr box.
func withICC(t *testing.T, file []byte, redX, greenX float64) []byte {
	t.Helper()
	be := binary.BigEndian
	profile := make([]byte, 132+2*12+2*20)
	be.PutUint32(profile[128:], 2)
	for i, c := range []struct {
		tag string
		x   float64
	}{{"rXYZ", redX}, {"gXYZ", greenX}} {
		at := 156 + 20*i
		copy(profile[132+12*i:], c.tag)
		be.PutUint32(profile[136+12*i:], uint32(at))
		be.PutUint32(profile[at+8:], uint32(c.x*65536))
	}
	box := append(be.AppendUint32(nil, uint32(12+len(profile))), "colrprof"...)
	box = append(box, profile...)
	start := bytes.Index(file, nclx)
	out := append(append(append([]byte{}, file[:start]...), box...), file[start+19:]...)
	more := uint32(len(box) - 19)
	for _, typ := range []string{"meta", "iprp", "ipco"} {
		size := out[bytes.Index(out, []byte(typ))-4:]
		be.PutUint32(size, be.Uint32(size)+more)
	}
	// The one item's place in the file has moved.
	offset := out[bytes.Index(out, []byte("iloc"))+18:]
	be.PutUint32(offset, be.Uint32(offset)+more)
	return out
}

func TestADisplayP3PhotoKeepsItsColoursAsAJPEG(t *testing.T) {
	file, err := os.ReadFile("testdata/tiny.heic")
	if err != nil {
		t.Fatal(err)
	}
	green := func(data []byte) int {
		path := filepath.Join(t.TempDir(), "p.heic")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := FitJPEG(context.Background(), NewHeavy(), path, HEIC, 64, 0)
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		var sum int
		for y := range img.Bounds().Dy() {
			for x := range img.Bounds().Dx() {
				_, g, _, _ := img.At(x, y).RGBA()
				sum += int(g >> 8)
			}
		}
		return sum / (img.Bounds().Dx() * img.Bounds().Dy())
	}
	p3nclx := bytes.Clone(file)
	p3nclx[bytes.Index(p3nclx, nclx)+13] = 12
	// The picture is pink: the same numbers read as P3 are a stronger pink, with
	// less green in sRGB.
	plain := green(file)
	for name, tc := range map[string]struct {
		data      []byte
		converted bool
	}{
		"nclx P3":     {p3nclx, true},
		"ICC P3":      {withICC(t, file, 0.5151, 0.2920), true},
		"ICC not P3":  {withICC(t, file, 0.4361, 0.3851), false},
		"unspecified": {file, false},
	} {
		got := green(tc.data)
		if converted := got < plain-2; converted != tc.converted || !converted && got != plain {
			t.Errorf("%s: green %d, unchanged %d", name, got, plain)
		}
	}
}

func TestP3ToSRGBGivesTheSameColour(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	copy(img.Pix, []byte{200, 60, 40, 255, 128, 128, 128, 255})
	p3ToSRGB(img)
	// The first as macOS converts it, within its rounding; grey stays grey.
	want := []byte{218, 42, 23, 255, 128, 128, 128, 255}
	for i, v := range img.Pix {
		if d := int(v) - int(want[i]); d < -1 || d > 1 {
			t.Fatalf("got %v, want %v", img.Pix, want)
		}
	}
}
