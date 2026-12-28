package maintenance

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStartUpRunKeepsTodaysSnapshot(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(e.dir, "backup", "archive-"+noon.Format("20060102")+".db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("good copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() { cancel(); <-done }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		res, ok, err := e.Last(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if msg := stepErr(res, "snapshot"); msg != "" {
				t.Fatalf("snapshot step: %s", msg)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no start-up run")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "good copy" {
		t.Fatalf("today's snapshot was replaced (%d bytes, %v)", len(b), err)
	}
}
