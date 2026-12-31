package jobs

import (
	"context"
	"sync"
	"time"
)

// Limiter is a resizable semaphore that caps calls in flight, and holds the one
// pause all calls to a provider wait out after it refused one for coming too fast.
type Limiter struct {
	// FirstPause, MaxPause and GiveUp replace the defaults of 3 s, 1 min and
	// 10 min when set, before the first call.
	FirstPause, MaxPause, GiveUp time.Duration

	pauses  map[string]*pause
	mu      sync.Mutex
	limit   int // between least and most
	least   int
	most    int
	taken   int // calls taken since limit last changed
	shrunk  time.Time
	inUse   int
	waiting []chan struct{}
}

// NewLimiter returns a limiter allowing n concurrent holders (at least 1).
func NewLimiter(n int) *Limiter { return NewGrowingLimiter(n, n) }

// NewGrowingLimiter returns a limiter that starts with least concurrent holders
// (at least 1) and allows more, up to most, as calls are taken. A refusal
// halves what it allows, but for least.
func NewGrowingLimiter(least, most int) *Limiter {
	l := &Limiter{}
	l.SetLimit(least)
	l.most = max(l.least, most)
	return l
}

// growAfter is how many calls are taken before one more is let out beside the
// others: with every slot in use, a quarter more each time they have all come back.
const growAfter = 4

// SetLimit fixes the cap at once; holders above a lowered cap keep running.
func (l *Limiter) SetLimit(n int) {
	l.mu.Lock()
	l.limit = max(n, 1)
	l.least, l.most = l.limit, l.limit
	l.grant()
	l.mu.Unlock()
}

// grow counts a call that was taken and began at began; the caller holds mu. It
// says nothing of whether more would be taken when the slots were not all in
// use beside it, or when it went out before the last refusal.
func (l *Limiter) grow(began time.Time) {
	if l.limit >= l.most || l.inUse < l.limit-1 || !began.After(l.shrunk) {
		return
	}
	if l.taken++; l.taken < growAfter {
		return
	}
	l.taken = 0
	l.limit++
	l.grant()
}

// shrink follows a refusal that set a pause; the caller holds mu.
func (l *Limiter) shrink() {
	l.taken, l.shrunk = 0, time.Now()
	l.limit = max(l.limit/2, l.least)
}

// Acquire blocks until a slot is free or ctx ends.
func (l *Limiter) Acquire(ctx context.Context) error {
	l.mu.Lock()
	if l.inUse < l.limit && len(l.waiting) == 0 {
		l.inUse++
		l.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	l.waiting = append(l.waiting, ch)
	l.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		l.mu.Lock()
		defer l.mu.Unlock()
		select {
		case <-ch: // granted while cancelling: hand the slot back
			l.inUse--
			l.grant()
		default:
			for i, w := range l.waiting {
				if w == ch {
					l.waiting = append(l.waiting[:i], l.waiting[i+1:]...)
					break
				}
			}
		}
		return ctx.Err()
	}
}

// Release frees a slot taken by Acquire.
func (l *Limiter) Release() {
	l.mu.Lock()
	l.inUse--
	l.grant()
	l.mu.Unlock()
}

// grant hands free slots to waiters in order; the caller holds mu.
func (l *Limiter) grant() {
	for l.inUse < l.limit && len(l.waiting) > 0 {
		l.inUse++
		close(l.waiting[0])
		l.waiting = l.waiting[1:]
	}
}
