package imaging

import (
	"bytes"
	"context"
	"errors"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/limits"
)

func TestOnlyAPictureOfAThumbnailsSizeIsShrunk(t *testing.T) {
	thumb := func(w, h int) []byte {
		data, err := EncodeThumb(image.NewGray(image.Rect(0, 0, w, h)))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	w, h := limits.ThumbWidth, ThumbHeight(limits.ThumbWidth)
	if _, err := Shrink(t.Context(), thumb(w, h), w/2); err != nil {
		t.Errorf("the largest thumbnail: %v", err)
	}
	for name, data := range map[string][]byte{
		"wide": thumb(w+1, h), "tall": thumb(w, h+1),
		"long": append(thumb(w, h), make([]byte, maxThumbBytes)...),
	} {
		if _, err := Shrink(t.Context(), data, w/2); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v, want ErrTooLarge", name, err)
		}
	}
}

func TestAPhotoWhoseProcessAnswersWronglyIsABrokenOne(t *testing.T) {
	for name, said := range map[string]func(*bytes.Buffer) error{
		"no picture": func(b *bytes.Buffer) error { return SendAnswer(b, answer{Width: 1, Height: 1}, nil) },
		"too long":   func(b *bytes.Buffer) error { _, err := b.Write(bytes.Repeat([]byte{0xff}, 200)); return err },
		"no answer at all": func(b *bytes.Buffer) error {
			_, err := b.Write(append([]byte{0, 0, 0, 5}, make([]byte, 200)...))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			odd := filepath.Join(t.TempDir(), "odd")
			// It stays when it has answered.
			if err := os.WriteFile(odd, []byte("#!/bin/sh\n/bin/cat \"$0.said\"\nexec /bin/sleep 30\n"), 0o700); err != nil { //nolint:gosec // run by the test
				t.Fatal(err)
			}
			var b bytes.Buffer
			if err := said(&b); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(odd+".said", b.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			was, limit := program, photoTime
			t.Cleanup(func() { program, photoTime = was, limit })
			program, photoTime = func() (string, error) { return odd, nil }, 10*time.Second
			if data, err := PageJPEGs(context.Background(), NewHeavy(), filepath.Join("testdata", "tiny.heic"), HEIC); !errors.Is(err, ErrBroken) {
				t.Errorf("%d pictures, %v, want ErrBroken", len(data), err)
			}
		})
	}
}
