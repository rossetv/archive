package pipeline

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/pdf"
)

func TestAPhotoGivenUpOnIsNotReadUntilRetry(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	ctx := context.Background()
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 100, 60)), nil); err != nil {
		t.Fatal(err)
	}
	id := e.upload(t, "bill.jpg", photo.Bytes())
	e.status(t, id, "ready")
	e.jobsIdle(t)
	sha := e.str(t, `SELECT sha256 FROM documents WHERE id = ?`, id)
	if err := e.p.Files.PutDerived(sha, pdf.SlowMark, nil); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE documents SET status = 'processing' WHERE id = ?`, id)
	_, _, err := e.p.open(ctx, document{id: id, sha: sha, mime: "image/jpeg"})
	if !errors.Is(err, imaging.ErrTooSlow) {
		t.Fatalf("reading it: %v", err)
	}
	e.p.OnFailed(jobs.Job{DocumentID: id, Kind: KindOCR}, err)
	want := "needs_look|retry|Reading this picture took too long. Try again, or add a smaller copy of it."
	if got := e.str(t, `SELECT status || '|' || step || '|' || reason FROM documents WHERE id = ?`, id); got != want {
		t.Errorf("document %q", got)
	}
	if _, _, err := e.p.Rerun(ctx, e.alex, []int64{id}, "retry", 1); err != nil {
		t.Fatal(err)
	}
	if f, err := e.p.Files.OpenDerived(sha, pdf.SlowMark); err == nil {
		_ = f.Close()
		t.Error("Retry kept the mark")
	}
}

func TestAPhotoThatTakesTooMuchMemoryIsNotCalledTooLarge(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	// The header of a progressive CMYK picture of 5000 by 5000.
	id := e.upload(t, "photo.jpg", []byte("\xff\xd8\xff\xc2\x00\x14\x08\x13\x88\x13\x88\x04\x01\x11\x00\x02\x11\x00\x03\x11\x00\x04\x11\x00\xff\xda\x00\x02"))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); !strings.Contains(got, "memory") || strings.Contains(got, "megapixels") {
		t.Errorf("document %q, want the memory named and not the size", got)
	}
}
