package jobs

import (
	"context"
	"sync"
)

// Limiter is a resizable semaphore that caps calls in flight.
type Limiter struct {
	mu      sync.Mutex
	limit   int
	inUse   int
	waiting []chan struct{}
}

// NewLimiter returns a limiter allowing n concurrent holders (at least 1).
func NewLimiter(n int) *Limiter {
	l := &Limiter{}
	l.SetLimit(n)
	return l
}

// SetLimit changes the cap at once; holders above a lowered cap keep running.
func (l *Limiter) SetLimit(n int) {
	if n < 1 {
		n = 1
	}
	l.mu.Lock()
	l.limit = n
	l.grant()
	l.mu.Unlock()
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
