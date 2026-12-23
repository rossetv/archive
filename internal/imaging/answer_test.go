package imaging

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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
		"long": append(thumb(w, h), make([]byte, MaxThumbBytes)...),
	} {
		if _, err := Shrink(t.Context(), data, w/2); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v, want ErrTooLarge", name, err)
		}
	}
}

// answering has every photo's process say what said writes, and then stay.
func answering(t *testing.T, said func(io.Writer) error) {
	t.Helper()
	odd := filepath.Join(t.TempDir(), "odd")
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
}

var tiny = filepath.Join("testdata", "tiny.heic")

func TestAPhotoWhoseProcessAnswersWronglyIsABrokenOne(t *testing.T) {
	read := func() error { _, err := PageJPEGs(context.Background(), NewHeavy(), tiny, HEIC); return err }
	thumbnail := func() error { _, err := Thumbnail(context.Background(), NewHeavy(), tiny, HEIC); return err }
	picture := func(size int) func(io.Writer) error {
		return func(w io.Writer) error { return SendAnswer(w, answer{}, [][]byte{make([]byte, size)}) }
	}
	for name, c := range map[string]struct {
		said func(io.Writer) error
		ask  func() error
		want error
	}{
		"no picture": {func(w io.Writer) error { return SendAnswer(w, answer{Width: 1, Height: 1}, nil) }, read, ErrBroken},
		"too long":   {func(w io.Writer) error { _, err := w.Write(bytes.Repeat([]byte{0xff}, 200)); return err }, read, ErrBroken},
		"garbled": {func(w io.Writer) error {
			_, err := w.Write(append([]byte{0, 0, 0, 5}, make([]byte, 200)...))
			return err
		}, read, ErrBroken},
		"a picture too long":      {picture(MaxPictureBytes + 1), read, ErrBroken},
		"the longest picture":     {picture(MaxPictureBytes), read, nil},
		"a thumbnail too long":    {picture(MaxThumbBytes + 1), thumbnail, ErrBroken},
		"the longest a thumbnail": {picture(MaxThumbBytes), thumbnail, nil},
	} {
		t.Run(name, func(t *testing.T) {
			answering(t, c.said)
			if err := c.ask(); !errors.Is(err, c.want) {
				t.Errorf("%v, want %v", err, c.want)
			}
		})
	}
}

func TestTheWordsOfAPhotosErrorAreCutOnAWholeCharacter(t *testing.T) {
	answering(t, func(w io.Writer) error {
		return SendAnswer(w, answer{Kind: 3, Err: "a" + strings.Repeat("\u00e9", 100_000)}, nil)
	})
	_, err := Thumbnail(context.Background(), NewHeavy(), tiny, HEIC)
	if !errors.Is(err, ErrBroken) || len(err.Error()) > 1100 || !utf8.ValidString(err.Error()) {
		t.Errorf("%d bytes, valid %v", len(err.Error()), utf8.ValidString(err.Error()))
	}
}
