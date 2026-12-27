package mail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
)

// fillHeld puts one row in held mail that takes all the bytes it may hold.
func (e *env) fillHeld() {
	e.t.Helper()
	if _, err := e.d.W.Exec(`INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at) VALUES ('x@example.net', 1, ?, ?, ?)`,
		strings.Repeat("a", 64), limits.HeldMailMaxCount*limits.HeldMailMaxBytes, e.svc.Now().Add(time.Hour).Unix()); err != nil {
		e.t.Fatal(err)
	}
}

// stored reports whether these bytes are kept as a file.
func (e *env) stored(raw []byte) bool {
	e.t.Helper()
	sum := sha256.Sum256(raw)
	p, err := e.svc.Files.Path(hex.EncodeToString(sum[:]))
	if err != nil {
		e.t.Fatal(err)
	}
	_, err = os.Stat(p)
	return err == nil
}

func TestMailThatHeldMailHasNoRoomForLeavesNoFile(t *testing.T) {
	e := newEnv(t)
	e.fillHeld()
	raw := msg("stranger@example.net", acceptAddr, "r1@example.net", goodAuth, pdfAtt("a.pdf", "a"))
	e.deliver(raw)
	e.poll()
	if got := e.skipped(); len(got) != 1 || !strings.Contains(got[0].Outcome, "full") || e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatalf("skipped = %+v", got)
	}
	if e.stored(raw) {
		t.Fatal("the refused message is on disk")
	}
}

func TestMailRefusedOnlyOnceWrittenLeavesNoFile(t *testing.T) {
	e := newEnv(t)
	raw := msg("stranger@example.net", acceptAddr, "r2@example.net", goodAuth, pdfAtt("a.pdf", "a"))
	e.deliver(raw)
	at, filled := e.svc.Now(), false
	// Held mail fills up between the write of the file and that of its row.
	e.svc.Now = func() time.Time {
		if !filled && e.stored(raw) {
			filled = true
			e.svc.Now = func() time.Time { return at }
			e.fillHeld()
		}
		return at
	}
	e.poll()
	if !filled || e.n(`SELECT count(*) FROM held_mail`) != 1 || e.stored(raw) {
		t.Fatalf("filled %v, the refused message stayed: %v", filled, e.stored(raw))
	}
}

type failingReader struct {
	r    io.Reader
	left int
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.left <= 0 {
		return 0, errors.New("disk read error")
	}
	n, err := f.r.Read(p[:min(len(p), f.left)])
	f.left -= n
	return n, err
}

func TestADiskErrorWhileFilingHeldMailKeepsIt(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "r3@example.net", netAuth, pdfAtt("a.pdf", "a"),
		att{name: "b.pdf", mime: "application/pdf", body: append(pdf("b"), make([]byte, 64<<10)...)}))
	// Fails inside the second attachment.
	e.svc.stored = func(r io.Reader) io.Reader { return &failingReader{r, 20 << 10} }
	if n, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err == nil {
		t.Fatalf("accept = %d, no error", n)
	}
	if e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatal("the message is gone")
	}
	e.svc.stored = nil
	if n, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err != nil || n != 2 {
		t.Fatalf("accept again = %d, %v", n, err)
	}
}

func TestFilingHeldMailWaitsForTheHeavySlot(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "r4@example.net", netAuth, pdfAtt("a.pdf", "a")))
	e.svc.Heavy = imaging.NewHeavy()
	if err := e.svc.Heavy.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("filed while the slot was taken: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	e.svc.Heavy.Release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
