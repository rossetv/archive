package jobs

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var errRefused = errors.New("429")

// A synctest bubble steps the clock only when every goroutine is blocked, so
// the waits take no time and their lengths are exact.

func TestARefusedCallIsMadeAgainAfterRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(1)
		start := time.Now()
		var at []time.Duration
		err := l.Do(context.Background(), "a", func() error {
			at = append(at, time.Since(start))
			if len(at) == 1 {
				return RateLimited(errRefused, 20*time.Second)
			}
			return nil
		})
		if err != nil || len(at) != 2 || at[1] != 20*time.Second {
			t.Fatalf("err %v, calls at %v", err, at)
		}
	})
}

func TestWithoutRetryAfterThePauseGrowsUpToACapAndASuccessResetsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(1)
		l.FirstPause, l.MaxPause = time.Second, 4*time.Second
		gaps := func(refusals int) (got []time.Duration) {
			var last time.Time
			calls := 0
			err := l.Do(context.Background(), "a", func() error {
				if calls > 0 {
					got = append(got, time.Since(last))
				}
				calls++
				last = time.Now()
				if calls <= refusals {
					return RateLimited(errRefused, 0)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		s := time.Second
		want := []time.Duration{s, 2 * s, 4 * s, 4 * s}
		for range 2 { // the second time starts small again
			if got := gaps(4); !slices.Equal(got, want) {
				t.Fatalf("pauses %v, want %v", got, want)
			}
		}
	})
}

func TestCallsRefusedTogetherSetOnePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(2)
		l.FirstPause = time.Second
		start := time.Now()
		var both sync.WaitGroup
		both.Add(2)
		var calls atomic.Int32
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				refused := false
				_ = l.Do(context.Background(), "a", func() error {
					if calls.Add(1) <= 2 {
						both.Done()
						both.Wait() // both are in flight when the first is refused
						refused = true
						return RateLimited(errRefused, 0)
					}
					if refused && time.Since(start) != time.Second {
						t.Errorf("called again after %v, want one pause of 1s", time.Since(start))
					}
					return nil
				})
			})
		}
		wg.Wait()
		if calls.Load() != 4 {
			t.Errorf("%d calls, want both made again", calls.Load())
		}
	})
}

// A call that was under way before the refusal says nothing of what came after.
func TestASuccessThatBeganBeforeAPauseDoesNotResetIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(2)
		l.FirstPause = time.Second
		underWay, finish := make(chan struct{}), make(chan struct{})
		done := make(chan struct{})
		go func() {
			_ = l.Do(context.Background(), "a", func() error { close(underWay); <-finish; return nil })
			close(done)
		}()
		<-underWay
		var at []time.Duration
		start := time.Now()
		_ = l.Do(context.Background(), "a", func() error {
			at = append(at, time.Since(start))
			switch len(at) {
			case 1:
				return RateLimited(errRefused, 0)
			case 2:
				close(finish) // it succeeds after the first refusal
				<-done
				return RateLimited(errRefused, 0)
			}
			return nil
		})
		if len(at) != 3 || at[2]-at[1] != 2*time.Second {
			t.Fatalf("calls at %v, want the second pause to be 2s", at)
		}
	})
}

func TestASuccessThatBeganAfterTheRowStartedEndsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(2)
		l.FirstPause = time.Second
		underWay, finish := make(chan struct{}), make(chan struct{})
		done := make(chan struct{})
		var at []time.Duration
		start := time.Now()
		_ = l.Do(context.Background(), "a", func() error {
			at = append(at, time.Since(start))
			switch len(at) {
			case 1:
				return RateLimited(errRefused, 0)
			case 2: // a second call starts beside this one, which is then refused
				go func() {
					_ = l.Do(context.Background(), "a", func() error { close(underWay); <-finish; return nil })
					close(done)
				}()
				<-underWay
				return RateLimited(errRefused, 0)
			case 3:
				close(finish)
				<-done
				return RateLimited(errRefused, 0)
			}
			return nil
		})
		if len(at) != 4 || at[3]-at[2] != time.Second {
			t.Fatalf("calls at %v, want the pause after the success to be 1s", at)
		}
	})
}

// A call under way since before the row may be refused after a success ended it.
func TestALateRefusalThatNamesTooLongIsNotWaitedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(3)
		l.FirstPause = time.Second
		start := time.Now()
		held := func(result error) (finish func()) {
			underWay, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				first := true
				_ = l.Do(context.Background(), "a", func() error {
					if !first {
						return nil
					}
					first = false
					close(underWay)
					<-release
					return result
				})
				close(done)
			}()
			<-underWay
			return func() { close(release); <-done }
		}
		late := held(RateLimited(errRefused, time.Hour))
		calls := 0
		if err := l.Do(context.Background(), "a", func() error {
			if calls++; calls == 1 {
				return RateLimited(errRefused, 0)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		beside := held(nil)
		late()
		beside() // a success after the late refusal does not undo the hour
		err := l.Do(context.Background(), "a", func() error { t.Error("called during the pause"); return nil })
		if !errors.Is(err, errRefused) || time.Since(start) != time.Second {
			t.Fatalf("err %v after %v, want the refusal at once", err, time.Since(start))
		}
	})
}

func TestEveryCallerWaitsOutAPauseWithoutASlotAndNeverExceedsThem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(2)
		start := time.Now()
		l.Pause("a", start.Add(time.Minute))
		var running, most atomic.Int32
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				_ = l.Do(context.Background(), "a", func() error {
					if time.Since(start) < time.Minute {
						t.Error("called during the pause")
					}
					n := running.Add(1)
					for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
					}
					time.Sleep(time.Second)
					running.Add(-1)
					return nil
				})
			})
		}
		synctest.Wait()
		// Another provider is not held up, and finds both slots free.
		for range 2 {
			if err := l.Do(context.Background(), "b", func() error { return nil }); err != nil || time.Since(start) != 0 {
				t.Fatalf("other provider waited %v (%v)", time.Since(start), err)
			}
		}
		wg.Wait()
		if most.Load() != 2 {
			t.Fatalf("%d calls at once, want 2", most.Load())
		}
	})
}

func TestACallQueuedForASlotWaitsOutAPauseSetMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(1)
		if err := l.Acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		var waited time.Duration
		done := make(chan struct{})
		go func() {
			_ = l.Do(context.Background(), "a", func() error { waited = time.Since(start); return nil })
			close(done)
		}()
		synctest.Wait()
		l.Pause("a", start.Add(time.Minute))
		l.Release()
		<-done
		if waited != time.Minute {
			t.Fatalf("called after %v, want 1m", waited)
		}
	})
}

func TestTheEndOfItsContextEndsAWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(1)
		start := time.Now()
		l.Pause("a", start.Add(time.Hour))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := l.Do(ctx, "a", func() error { t.Error("called during the pause"); return nil })
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
			t.Fatalf("err %v after %v", err, time.Since(start))
		}
		if err := l.Wait(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Wait returned %v", err)
		}
	})
}

func TestRefusalsInARowForTooLongGiveTheErrorBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(1)
		start := time.Now()
		calls := 0
		refuse := func() error { calls++; return RateLimited(errRefused, 0) }
		err := l.Do(context.Background(), "a", refuse)
		if !errors.Is(err, errRefused) || time.Since(start) < 9*time.Minute || time.Since(start) > 10*time.Minute {
			t.Fatalf("err %v after %v and %d calls", err, time.Since(start), calls)
		}
		// Another caller is given it too, without a call of its own.
		before, at := calls, time.Now()
		if err := l.Do(context.Background(), "a", refuse); !errors.Is(err, errRefused) || calls != before || time.Since(at) != 0 {
			t.Fatalf("err %v after %v and %d more calls", err, time.Since(at), calls-before)
		}
		// Left alone for longer than that, the provider is waited for afresh.
		time.Sleep(time.Hour)
		calls = 0
		err = l.Do(context.Background(), "a", func() error {
			if calls++; calls == 1 {
				return RateLimited(errRefused, 0)
			}
			return nil
		})
		if err != nil || calls != 2 {
			t.Fatalf("after a quiet hour: err %v, %d calls", err, calls)
		}
	})
}

// refuseLater refuses after a round trip, so calls let go together all start first.
func refuseLater() error {
	time.Sleep(100 * time.Millisecond)
	return RateLimited(errRefused, 0)
}

// answered makes calls the provider takes, one after another, until ctx ends.
func answered(ctx context.Context, t *testing.T, l *Limiter) {
	for ctx.Err() == nil {
		err := l.Do(ctx, "a", func() error { time.Sleep(time.Second); return nil })
		if err != nil && ctx.Err() == nil {
			t.Errorf("a call the provider takes came back with %v", err)
			return
		}
	}
}

func TestACallRefusedEveryTimeWhileOthersGetThroughIsGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(2)
		var wg sync.WaitGroup
		defer wg.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		wg.Go(func() { answered(ctx, t, l) })
		start := time.Now()
		err := l.Do(ctx, "a", refuseLater)
		if took := time.Since(start); !errors.Is(err, errRefused) || took < 10*time.Minute || took > 11*time.Minute {
			t.Fatalf("err %v after %v", err, took)
		}
	})
}

func TestCallsAProviderTakesAreNotGivenUpForOneItGoesOnRefusing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(2)
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		var wg sync.WaitGroup
		wg.Go(func() {
			for ctx.Err() == nil {
				_ = l.Do(ctx, "a", refuseLater)
				time.Sleep(time.Second)
			}
		})
		answered(ctx, t, l)
		wg.Wait()
	})
}

func TestCallsAreWaitedOutFromTheLastAnswerOfTheirProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(4)
		start := time.Now()
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				err := l.Do(context.Background(), "a", refuseLater)
				// Ten minutes from the last answer, not from the first refusal.
				if took := time.Since(start); !errors.Is(err, errRefused) || took < 13*time.Minute || took > 16*time.Minute {
					t.Errorf("err %v after %v", err, took)
				}
			})
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		answered(ctx, t, l)
		wg.Wait()
	})
}

func TestAStopDuringTheWaitAfterARefusalEndsItAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(1)
		ctx, stop := context.WithCancel(context.Background())
		start := time.Now()
		time.AfterFunc(5*time.Second, stop)
		calls := 0
		err := l.Do(ctx, "a", func() error { calls++; return RateLimited(errRefused, time.Minute) })
		if !errors.Is(err, context.Canceled) || errors.Is(err, errRefused) || calls != 1 || time.Since(start) != 5*time.Second {
			t.Fatalf("err %v after %v and %d calls", err, time.Since(start), calls)
		}
	})
}

func TestAPauseTooLongToWaitOutGivesTheErrorBackAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(1)
		l.GiveUp = time.Minute
		start := time.Now()
		err := l.Do(context.Background(), "a", func() error { return RateLimited(errRefused, time.Hour) })
		if !errors.Is(err, errRefused) || time.Since(start) != 0 {
			t.Fatalf("err %v after %v", err, time.Since(start))
		}
	})
}

func TestAnyOtherErrorComesBackFromTheOneCall(t *testing.T) {
	l := NewLimiter(1)
	calls, boom := 0, errors.New("boom")
	if err := l.Do(context.Background(), "a", func() error { calls++; return boom }); err != boom || calls != 1 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
}

func TestCallsGrowInNumberWhileTakenAndHalveWhenRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewGrowingLimiter(4, 8)
		// round makes more calls than may be out, and reports the most that were.
		round := func(refuse bool) int {
			var out, most atomic.Int32
			var wg sync.WaitGroup
			for range 40 {
				wg.Go(func() {
					refused := false
					err := l.Do(t.Context(), "p", func() error {
						n := out.Add(1)
						defer out.Add(-1)
						for was := most.Load(); n > was && !most.CompareAndSwap(was, n); was = most.Load() {
						}
						time.Sleep(time.Second)
						if refuse && !refused {
							refused = true
							return RateLimited(errors.New("slow down"), time.Second)
						}
						return nil
					})
					if err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			return int(most.Load())
		}
		for range 40 {
			if err := l.Do(t.Context(), "p", func() error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
		if l.limit != 4 {
			t.Errorf("%d calls may be out after calls one at a time, which show nothing", l.limit)
		}
		if n := round(false); n != 8 {
			t.Errorf("%d calls out at most, want them to grow to 8", n)
		}
		if err := l.Do(t.Context(), "p", refusedOnce()); err != nil {
			t.Fatal(err)
		}
		if l.limit != 4 {
			t.Errorf("%d calls may be out after a refusal, want half of 8", l.limit)
		}
		if err := l.Do(t.Context(), "p", refusedOnce()); err != nil {
			t.Fatal(err)
		}
		if l.limit != 4 {
			t.Errorf("%d calls may be out, want no fewer than the 4 it began with", l.limit)
		}
		// One of eight calls is refused, and the others, out before it, are taken.
		if n := round(false); n != 8 {
			t.Errorf("%d calls out at most, want them to grow to 8 again", n)
		}
		var wg sync.WaitGroup
		for range 7 {
			wg.Go(func() { _ = l.Do(t.Context(), "p", func() error { time.Sleep(time.Minute); return nil }) })
		}
		synctest.Wait()
		if err := l.Do(t.Context(), "p", refusedOnce()); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if l.limit != 4 {
			t.Errorf("%d calls may be out: those sent before the refusal undid it", l.limit)
		}
		if n := round(true); n > 8 {
			t.Errorf("%d calls out, more than 8", n)
		}
	})
}

// refusedOnce is a call that is taken the second time.
func refusedOnce() func() error {
	refused := false
	return func() error {
		if refused {
			return nil
		}
		refused = true
		return RateLimited(errors.New("slow down"), time.Second)
	}
}
