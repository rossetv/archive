package imaging

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"io"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/textcheck"
)

const (
	// MaxAnswerBytes caps the pictures of one answer. The most there is to send
	// is limits.MaxPageSlices slices, each limits.PageRenderLongSide square: 31
	// million pixels, which take 27 MB as pure noise.
	MaxAnswerBytes = 64 << 20
	// MaxPictureBytes caps one picture: limits.PageLargePixels take 7 MB as pure
	// noise.
	MaxPictureBytes = 16 << 20
	// MaxThumbBytes is three times what a thumbnail of pure noise takes.
	MaxThumbBytes = 1 << 20
	// maxErrBytes caps the words of an error.
	maxErrBytes = 1 << 10
	// maxHeadBytes caps the rest of an answer, the longest being the text of a
	// page, of limits.MaxPageTextBytes. Decoded, it can take some thirty times
	// its length.
	maxHeadBytes = 1 << 20
)

// ErrAnswer is returned for an answer that no sound child gives.
var ErrAnswer = errors.New("imaging: not a proper answer")

// CheckPictures refuses, with ErrAnswer, an answer that has no picture or one
// of more than most bytes.
func CheckPictures(pictures [][]byte, most int) error {
	if len(pictures) == 0 {
		return fmt.Errorf("%w: no picture", ErrAnswer)
	}
	for _, p := range pictures {
		if len(p) > most {
			return fmt.Errorf("%w: a picture of %d bytes", ErrAnswer, len(p))
		}
	}
	return nil
}

// ErrText is what is kept of the words of a child's error.
func ErrText(s string) string { return textcheck.Cut(s, maxErrBytes) }

// answerSizes goes before an answer: the bytes of its head and of each picture,
// 0 for those there are not.
type answerSizes [1 + limits.MaxPageSlices]uint32

// SendAnswer writes a child's answer, for ReadAnswer in its parent: head as
// gob, then the pictures as they are.
func SendAnswer(w io.Writer, head any, pictures [][]byte) error {
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(head); err != nil {
		return err
	}
	var sizes answerSizes
	if len(pictures) >= len(sizes) {
		return fmt.Errorf("imaging: %d pictures in one answer", len(pictures))
	}
	sizes[0] = uint32(b.Len()) //nolint:gosec // far below 4 GiB
	for i, p := range pictures {
		sizes[1+i] = uint32(len(p)) //nolint:gosec // far below 4 GiB
	}
	if err := binary.Write(w, binary.BigEndian, sizes); err != nil {
		return err
	}
	for _, part := range append([][]byte{b.Bytes()}, pictures...) {
		if _, err := w.Write(part); err != nil {
			return err
		}
	}
	return nil
}

// ReadAnswer reads one answer into head and gives its pictures, or ErrAnswer
// before it takes more memory than a proper one needs.
func ReadAnswer(r io.Reader, head any) (pictures [][]byte, err error) {
	var sizes answerSizes
	if err := binary.Read(r, binary.BigEndian, &sizes); err != nil {
		return nil, err
	}
	var total uint64
	for _, n := range sizes[1:] {
		total += uint64(n)
	}
	if sizes[0] > maxHeadBytes || total > MaxAnswerBytes {
		return nil, fmt.Errorf("%w: %d bytes and %d of pictures", ErrAnswer, sizes[0], total)
	}
	b := make([]byte, sizes[0])
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(head); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrAnswer, err)
	}
	for _, n := range sizes[1:] {
		if n == 0 {
			continue
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(r, p); err != nil {
			return nil, err
		}
		pictures = append(pictures, p)
	}
	return pictures, nil
}
