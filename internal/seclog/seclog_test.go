package seclog

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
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

// sampling is a log with its clock and its timers in the test's hands.
type sampling struct {
	*Log
	t       *testing.T
	d       *db.DB
	at      time.Time
	pending []func()
}

func newSampling(t *testing.T) *sampling {
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	s := &sampling{Log: New(d), t: t, d: d, at: time.Date(2026, 1, 1, 12, 0, 5, 0, time.UTC)}
	s.now = func() time.Time { return s.at }
	s.after = func(_ time.Duration, f func()) { s.pending = append(s.pending, f) }
	return s
}

func (s *sampling) refuse(reason, ip string) {
	if err := s.WriteSampled(context.Background(), UploadRefused, reason, ip, nil); err != nil {
		s.t.Error(err)
	}
}

// minute moves the clock on a minute and runs the timers that were waiting.
func (s *sampling) minute() {
	s.at = s.at.Add(time.Minute)
	due := s.pending
	s.pending = nil
	for _, f := range due {
		f()
	}
}

// rows gives the log, oldest first.
func (s *sampling) rows() []Entry {
	es, _, err := s.List(context.Background(), 0, 50)
	if err != nil {
		s.t.Fatal(err)
	}
	slices.Reverse(es)
	return es
}

func TestRepeatedRefusalsShareOneRowAnHour(t *testing.T) {
	s := newSampling(t)
	// The first makes the row; one that finds its write under way only counts.
	s.refuse("a", "203.0.113.9")
	var wg sync.WaitGroup
	for range 19 {
		wg.Go(func() { s.refuse("a", "203.0.113.9") })
	}
	wg.Wait()
	s.refuse("b", "203.0.113.9")
	if got := s.rows(); len(got) != 2 || len(s.pending) != 1 {
		t.Fatalf("%d rows and %d timers, want a row for each reason and one timer", len(got), len(s.pending))
	}
	first := s.at.Unix()
	s.minute()
	a := s.rows()[0]
	if a.Detail["count"] != float64(20) || a.Detail["many_addresses"] != nil {
		t.Fatalf("after a minute: %v", a.Detail)
	}
	if len(s.pending) != 0 {
		t.Fatal("a timer is left with nothing to write")
	}

	s.at = s.at.Add(20 * time.Minute)
	s.refuse("a", "203.0.113.10")
	last := s.at.Unix()
	s.minute()
	got := s.rows()
	a = got[0]
	if len(got) != 2 || a.Detail["count"] != float64(21) || a.Detail["many_addresses"] != true ||
		a.Detail["last"] != float64(last) || a.At != first || a.IP != "203.0.113.9" {
		t.Fatalf("%d rows, the first %+v", len(got), a)
	}
}

func TestANewHourStartsANewRowAndKeepsTheLastCountOfTheOld(t *testing.T) {
	s := newSampling(t)
	s.at = time.Date(2026, 1, 1, 12, 59, 59, 0, time.UTC)
	s.refuse("a", "203.0.113.9")
	s.refuse("a", "203.0.113.9")
	s.at = s.at.Add(time.Second)
	s.refuse("a", "203.0.113.9")
	s.minute()
	got := s.rows()
	if len(got) != 2 || got[0].Detail["count"] != float64(2) || got[1].Detail["count"] != nil {
		t.Fatalf("rows %+v", got)
	}
}

func TestRefusalsAreStillCountedWhenTheLogCannotBeWritten(t *testing.T) {
	s := newSampling(t)
	refuse := func(event string) {
		if _, err := s.d.W.Exec(`CREATE TRIGGER refuse BEFORE ` + event + ` ON security_log BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
			t.Fatal(err)
		}
	}
	allow := func() {
		if _, err := s.d.W.Exec(`DROP TRIGGER refuse`); err != nil {
			t.Fatal(err)
		}
	}
	refuse("INSERT")
	if err := s.WriteSampled(context.Background(), UploadRefused, "a", "", nil); err == nil {
		t.Fatal("want the write to fail")
	}
	s.refuse("a", "")
	allow()
	s.minute()
	s.refuse("a", "")
	refuse("UPDATE")
	s.minute()
	allow()
	s.minute()
	got := s.rows()
	if len(got) != 1 || got[0].Detail["count"] != float64(3) {
		t.Fatalf("rows %+v, want one counting 3", got)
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

// refuseWrites makes the log refuse the given kind of write until the returned call.
func (s *sampling) refuseWrites(event string) (allow func()) {
	exec := func(q string) {
		if _, err := s.d.W.Exec(q); err != nil {
			s.t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER refuse BEFORE ` + event + ` ON security_log BEGIN SELECT RAISE(ABORT, 'no'); END`)
	return func() { exec(`DROP TRIGGER refuse`) }
}

func TestAFailedCountIsStillWrittenAfterItsHour(t *testing.T) {
	s := newSampling(t)
	s.at = time.Date(2026, 1, 1, 12, 59, 0, 0, time.UTC)
	s.refuse("a", "")
	s.refuse("a", "")
	allow := s.refuseWrites("UPDATE")
	s.minute()
	s.refuse("a", "")
	s.minute()
	allow()
	s.minute()
	if got := s.rows(); len(got) != 2 || got[0].Detail["count"] != float64(2) {
		t.Fatalf("rows %+v", got)
	}
}

func TestAWriteThatKeepsFailingIsGivenUp(t *testing.T) {
	s := newSampling(t)
	s.refuseWrites("INSERT")
	_ = s.WriteSampled(context.Background(), UploadRefused, "a", "", nil)
	for range 60 {
		s.minute()
	}
	if len(s.pending) != 0 {
		t.Fatal("still trying after an hour")
	}
}

func TestFlushWritesWhatIsOnlyCounted(t *testing.T) {
	s := newSampling(t)
	for range 3 {
		s.refuse("a", "")
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.rows(); len(got) != 1 || got[0].Detail["count"] != float64(3) {
		t.Fatalf("rows %+v", got)
	}
}

func TestPagingKeepsTheFilter(t *testing.T) {
	s := newSampling(t)
	for _, kind := range []string{SignIn, UploadRefused, SignIn, UploadRefused, SignIn} {
		if err := s.Write(context.Background(), kind, nil, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	var ids []int64
	for cursor, page := int64(0), 0; page < 5; page++ {
		es, next, err := s.List(context.Background(), cursor, 2, SignIn)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			ids = append(ids, e.ID)
		}
		if cursor = next; next == 0 {
			break
		}
	}
	if !slices.Equal(ids, []int64{5, 3, 1}) {
		t.Fatalf("ids %v", ids)
	}
}
