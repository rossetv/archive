package pipeline

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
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
