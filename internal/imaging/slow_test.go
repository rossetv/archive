package imaging

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAPhotoProcessThatStaysFrozenIsEndedAndGivenUpTheSecondTime(t *testing.T) {
	dir := t.TempDir()
	frozen := filepath.Join(dir, "frozen")
	if err := os.WriteFile(frozen, []byte("#!/bin/sh\necho >> \"$0.starts\"\nexec /bin/sleep 30\n"), 0o700); err != nil { //nolint:gosec // run by the test
		t.Fatal(err)
	}
	photo := filepath.Join(dir, "photo")
	if err := os.WriteFile(photo, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	was, limit := program, photoTime
	t.Cleanup(func() { program, photoTime = was, limit })
	program, photoTime = func() (string, error) { return frozen, nil }, 500*time.Millisecond

	ctx, heavy := context.Background(), NewHeavy()
	read := func() error { _, err := PageJPEGs(ctx, heavy, photo, JPEG); return err }
	thumbnail := func() error { _, err := Thumbnail(ctx, heavy, photo, JPEG); return err }
	// endRests stands for the wait until a refused photo may be tried again.
	endRests := func() {
		for k, r := range heavy.slow {
			r.until = time.Now()
			heavy.slow[k] = r
		}
	}
	starts := func() int {
		data, err := os.ReadFile(frozen + ".starts")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "\n")
	}
	once := func(what string, err error, ran int) {
		t.Helper()
		if !errors.Is(err, ErrTooSlow) || errors.Is(err, ErrGivenUp) || starts() != ran {
			t.Fatalf("%s: %v after %d runs, want a plain refusal after %d", what, err, starts(), ran)
		}
	}
	view := func() error { _, err := ViewJPEG(ctx, heavy, photo, JPEG, false); return err }
	// Looking rests the photo but never gives it up, and uses up none of the
	// reading's tries.
	once("thumbnail", thumbnail(), 1)
	once("view", view(), 2)
	endRests()
	once("second thumbnail", thumbnail(), 3)
	once("second view", view(), 4)
	once("reading", read(), 5)
	once("reading while it rests", read(), 5)
	endRests()
	if err := read(); !errors.Is(err, ErrGivenUp) {
		t.Errorf("second reading: %v", err)
	}
	heavy.Forget(photo)
	once("after forgetting", read(), 7)
}

func TestAHEICsSizeIsReadInAProcessThatCanBeEnded(t *testing.T) {
	dir := t.TempDir()
	frozen := filepath.Join(dir, "frozen")
	if err := os.WriteFile(frozen, []byte("#!/bin/sh\necho >> \"$0.starts\"\nexec /bin/sleep 30\n"), 0o700); err != nil { //nolint:gosec // run by the test
		t.Fatal(err)
	}
	was, limit := program, photoTime
	t.Cleanup(func() { program, photoTime = was, limit })
	program = func() (string, error) { return frozen, nil }
	photo := filepath.Join("testdata", "tiny.heic")

	photoTime = 200 * time.Millisecond
	if w, h, err := Dimensions(context.Background(), NewHeavy(), photo, HEIC); !errors.Is(err, ErrTooSlow) {
		t.Errorf("past its time: %dx%d %v", w, h, err)
	}

	photoTime = time.Minute
	if err := os.Remove(frozen + ".starts"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Cancelled once the process is running, as a request is that its reader leaves.
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(frozen + ".starts"); err == nil {
				cancel()
			}
			time.Sleep(time.Millisecond)
		}
	}()
	if w, h, err := Dimensions(ctx, NewHeavy(), photo, HEIC); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %dx%d %v", w, h, err)
	}
}

func TestAThumbnailWhoseProcessIsKilledRestsBeforeItIsTriedAgain(t *testing.T) {
	killed := filepath.Join(t.TempDir(), "killed")
	if err := os.WriteFile(killed, []byte("#!/bin/sh\nkill -9 $$\n"), 0o700); err != nil { //nolint:gosec // run by the test
		t.Fatal(err)
	}
	was := program
	t.Cleanup(func() { program = was })
	program = func() (string, error) { return killed, nil }
	photo := filepath.Join("testdata", "tiny.heic")

	heavy := NewHeavy()
	if _, err := Thumbnail(context.Background(), heavy, photo, HEIC); err == nil || errors.Is(err, ErrTooSlow) {
		t.Fatalf("killed: %v, want its own failure", err)
	}
	if _, err := Thumbnail(context.Background(), heavy, photo, HEIC); !errors.Is(err, ErrTooSlow) {
		t.Errorf("straight after: %v, want a refusal", err)
	}
}
