package imaging

import (
	"context"
	"errors"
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
			t.Fatalf("%s: %v after %d runs, want a first refusal after %d", what, err, starts(), ran)
		}
	}
	once("thumbnail", thumbnail(), 1)
	once("reading after the thumbnail", read(), 2)
	once("reading while it rests", read(), 2)
	endRests()
	if err := read(); !errors.Is(err, ErrGivenUp) {
		t.Errorf("second reading: %v", err)
	}
	if err := thumbnail(); !errors.Is(err, ErrGivenUp) {
		t.Errorf("second thumbnail: %v", err)
	}
	heavy.Forget(photo)
	once("after forgetting", read(), 5)
}
