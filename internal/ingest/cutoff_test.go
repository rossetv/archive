package ingest

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestAFileWhoseSendingBreaksOffIsNotFiled(t *testing.T) {
	s, d := setup(t)
	in := up("bill.pdf", nil)
	// An HTTP body says so once, and reads as ended after that.
	in.Reader = &once{r: io.MultiReader(strings.NewReader("%PDF-1.4\n"), iotest.ErrReader(io.ErrUnexpectedEOF))}
	_, err := s.Ingest(context.Background(), principal(1, 1), in)
	if !errors.Is(err, io.ErrUnexpectedEOF) || count(t, d, `SELECT count(*) FROM documents`) != 0 {
		t.Fatalf("err = %v", err)
	}
}

// once gives its reader's first error one time, and the end from then on.
type once struct {
	r      io.Reader
	failed bool
}

func (o *once) Read(p []byte) (int, error) {
	if o.failed {
		return 0, io.EOF
	}
	n, err := o.r.Read(p)
	o.failed = err != nil
	return n, err
}
