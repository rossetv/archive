package seclog

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/db"
)

func TestWriteThenListPagesNewestFirst(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l := New(d)
	uid := int64(3)
	for i := range 5 {
		if err := l.Write(ctx, SignIn, &uid, "203.0.113.9", map[string]any{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Write(ctx, SignInFailed, nil, "", nil); err != nil {
		t.Fatal(err)
	}
	page, next, err := l.List(ctx, 0, 4)
	if err != nil || len(page) != 4 || next == 0 {
		t.Fatalf("page1 = %d next=%d err=%v", len(page), next, err)
	}
	if page[0].Kind != SignInFailed || page[0].UserID != nil || page[1].UserID == nil || *page[1].UserID != 3 {
		t.Fatalf("first entries wrong: %+v %+v", page[0], page[1])
	}
	if page[1].Detail["n"] != float64(4) {
		t.Fatalf("detail = %v", page[1].Detail)
	}
	rest, next2, err := l.List(ctx, next, 4)
	if err != nil || len(rest) != 2 || next2 != 0 {
		t.Fatalf("page2 = %d next=%d err=%v", len(rest), next2, err)
	}
}

func TestPruneRemovesOnlyOlderEntries(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l := New(d)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := range 3 {
		l.now = func() time.Time { return base.Add(time.Duration(i) * 24 * time.Hour) }
		if err := l.Write(ctx, SignIn, nil, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	n, err := l.Prune(ctx, base.Add(24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	left, _, _ := l.List(ctx, 0, 10)
	if len(left) != 2 {
		t.Fatalf("left %d", len(left))
	}
}

func TestWriteMergedKeepsAFloodToOneCountedEntryPerWindow(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l := New(d)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return base }
	for range 40 {
		if err := l.WriteMerged(ctx, SignInFailed, nil, "203.0.113.9", map[string]any{"method": "password"}, 10*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	// A different address and a different method are their own entries.
	_ = l.WriteMerged(ctx, SignInFailed, nil, "203.0.113.10", map[string]any{"method": "password"}, 10*time.Minute)
	_ = l.WriteMerged(ctx, SignInFailed, nil, "203.0.113.9", map[string]any{"method": "passkey"}, 10*time.Minute)
	l.now = func() time.Time { return base.Add(11 * time.Minute) }
	_ = l.WriteMerged(ctx, SignInFailed, nil, "203.0.113.9", map[string]any{"method": "password"}, 10*time.Minute)

	es, _, err := l.List(ctx, 0, 50)
	if err != nil || len(es) != 4 {
		t.Fatalf("entries = %d, %v", len(es), err)
	}
	counts := map[float64]int{}
	for _, e := range es {
		c, _ := e.Detail["count"].(float64)
		counts[c]++
	}
	if counts[40] != 1 || counts[0] != 3 {
		t.Fatalf("counts = %v, want one entry counting 40 and three single ones", counts)
	}
}

func TestWriteSampledKeepsOneEntryAMinuteAndCountsTheRest(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l := New(d)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return base }
	write := func(kind, reason string) {
		if err := l.WriteSampled(ctx, kind, reason, "203.0.113.9", nil); err != nil {
			t.Error(err)
		}
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { write(UploadRefused, "a") })
	}
	wg.Wait()
	write(UploadRefused, "b")
	write(SignInFailed, "a")
	l.now = func() time.Time { return base.Add(59 * time.Second) }
	write(UploadRefused, "a")
	l.now = func() time.Time { return base.Add(time.Minute) }
	write(UploadRefused, "a")

	es, _, err := l.List(ctx, 0, 50)
	if err != nil || len(es) != 4 {
		t.Fatalf("entries = %d, %v", len(es), err)
	}
	if es[0].Detail["reason"] != "a" || es[0].Detail["left_out"] != float64(20) {
		t.Fatalf("after a minute: %v, want reason a and 20 left out", es[0].Detail)
	}
}

func TestWriteSampledKeepsTheCountWhenTheWriteFails(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l := New(d)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return base }
	if _, err := d.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON security_log BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	if err := l.WriteSampled(ctx, UploadRefused, "a", "", nil); err == nil {
		t.Fatal("want the write to fail")
	}
	if _, err := d.W.Exec(`DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}
	l.now = func() time.Time { return base.Add(time.Minute) }
	if err := l.WriteSampled(ctx, UploadRefused, "a", "", nil); err != nil {
		t.Fatal(err)
	}
	es, _, err := l.List(ctx, 0, 10)
	if err != nil || len(es) != 1 || es[0].Detail["left_out"] != float64(1) {
		t.Fatalf("entries = %v, %v, want one with 1 left out", es, err)
	}
}

func TestASampledWriteDoesNotWaitLongForTheWriter(t *testing.T) {
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	held, finish, done := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		_ = d.Write(context.Background(), func(*sql.Tx) error {
			close(held)
			<-finish
			return nil
		})
	}()
	<-held
	defer close(finish)
	go func() { done <- New(d).WriteSampled(context.Background(), UploadRefused, "a", "", nil) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("wrote past the held writer")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("it waited for the writer")
	}
}
