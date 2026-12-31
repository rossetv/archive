package pipeline

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Not parallel: it counts goroutines.
func TestAPersonWaitsForTheDecoderBehindFewJobs(t *testing.T) {
	const papers = 3 * decoders
	e := newEnv(t, 0)
	if err := e.p.Heavy.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.workers(t, papers)
	var ids []int64
	for i := range papers {
		ids = append(ids, e.upload(t, fmt.Sprintf("photo-%d.jpg", i), append(jpegPhoto(), byte(i))))
	}
	parkedAll(t, papers, "(*Pipeline).extract", "(*Slot).Acquire", "(*Weighted).Acquire")
	if n := blockedIn("(*Pipeline).extract", "(*Slot).Acquire"); n != decoders {
		t.Errorf("%d jobs wait for the decoder, want %d", n, decoders)
	}
	e.p.Heavy.Release()
	for _, id := range ids {
		e.status(t, id, "ready")
	}
}

// Not parallel, as above.
func TestAPhotoIsOpenedOnlyWithRoomForItsPictures(t *testing.T) {
	e := newEnv(t, 0)
	e.stop()
	id := e.upload(t, "photo.jpg", jpegPhoto())
	e.exec(t, `UPDATE jobs SET kind = 'ocr'`)
	if !e.p.pictures.TryAcquire(pictureRoom) || !e.p.decoding.TryAcquire(decoders) {
		t.Fatal("not all was free")
	}
	e.workers(t, 1)
	parked(t, "(*Pipeline).waitPlace", "(*Pipeline).ocr")
	e.p.pictures.Release(pictureRoom)
	parked(t, "(*Pipeline).open", "(*Pipeline).ocr")
	e.p.decoding.Release(decoders)
	e.status(t, id, "ready")
	e.stop()
	if !e.p.pictures.TryAcquire(pictureRoom) || !e.p.decoding.TryAcquire(decoders) {
		t.Error("something was not given back")
	}
}

// Not parallel, as above.
func TestAPaperThatWaitedForItsCallIsGivenTheNamesOfNow(t *testing.T) {
	const papers = 4
	e := newEnv(t, 0)
	e.status(t, e.upload(t, "first.pdf", letter("The first one")), "ready")
	if err := e.p.Limiter.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.p.Limiter.SetLimit(1)
	e.workers(t, papers)
	var ids []int64
	for i := range papers {
		ids = append(ids, e.upload(t, fmt.Sprintf("later-%d.pdf", i), letter(fmt.Sprintf("Letter %d", i))))
	}
	parkedAll(t, papers, "(*Pipeline).classifyOnce", "(*Limiter).Acquire")
	e.fake.mu.Lock()
	before := len(e.fake.classifyInputs)
	made := 0
	// Each call but the last finds a name made while it was out.
	e.fake.duringClassify = func() {
		made++
		if _, err := e.db.W.Exec(`UPDATE senders SET name = ?`, fmt.Sprintf("Harbour %d", made)); err != nil {
			t.Error(err)
		}
	}
	e.fake.classified["sender"] = ""
	e.fake.mu.Unlock()
	e.p.Limiter.Release()
	for _, id := range ids {
		e.status(t, id, "ready")
	}
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	for i, prompt := range e.fake.classifyInputs[before:] {
		if want := fmt.Sprintf("Harbour %d", i); i > 0 && !strings.Contains(prompt, want) {
			t.Errorf("call %d was not given %q, made before it began", i, want)
		}
	}
}
