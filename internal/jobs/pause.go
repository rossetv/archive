package jobs

import (
	"cmp"
	"context"
	"errors"
	"time"
)

// The pause after a refusal that named no time starts at firstPause and doubles
// up to maxPause; refusals in a row are waited out for giveUpAfter.
const (
	firstPause  = 3 * time.Second
	maxPause    = time.Minute
	giveUpAfter = 10 * time.Minute
)

// pause holds back the calls to one provider.
type pause struct {
	until  time.Time
	since  time.Time     // of the first refusal in a row; zero after a success
	grown  time.Duration // the last pause no Retry-After set
	number int           // of the pauses refusals have set
	err    error         // the last refusal
}

type rateLimited struct {
	error
	retryAfter time.Duration
}

func (e *rateLimited) Unwrap() error { return e.error }

// RateLimited marks err, inside a call given to Do, as a refusal that waiting
// cures; retryAfter is what the provider asked for, 0 when it named no time.
func RateLimited(err error, retryAfter time.Duration) error {
	if err == nil {
		return nil
	}
	return &rateLimited{err, retryAfter}
}

// Do calls a provider while holding one slot. While call returns a RateLimited
// error it is made again after the provider's pause, so it must be safe to
// repeat. Once refusals have gone on too long, or the pause would reach past
// that, the last refusal is returned. ctx ends a wait, with its error. The
// caller must not already hold a slot, or it would keep it through the pause.
func (l *Limiter) Do(ctx context.Context, provider string, call func() error) error {
	for {
		if err := l.Wait(ctx, provider); err != nil {
			return err
		}
		if err := l.Acquire(ctx); err != nil {
			return err
		}
		l.mu.Lock()
		p := l.pauseOf(provider)
		number, began := p.number, time.Now()
		paused := began.Before(p.until)
		l.mu.Unlock()
		if paused { // set while this call queued for its slot
			l.Release()
			continue
		}
		err := func() error {
			defer l.Release()
			return call()
		}()
		var r *rateLimited
		switch {
		case errors.As(err, &r):
			l.refused(provider, number, began, r)
			continue
		case err == nil:
			l.succeeded(provider, number, began)
		}
		return err
	}
}

// Wait blocks until the provider is not paused, taking no slot; it fails as Do does.
func (l *Limiter) Wait(ctx context.Context, provider string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		p := l.pauseOf(provider)
		left := time.Until(p.until)
		// With no row under way, as after a late refusal, it counts from now.
		since := p.since
		if since.IsZero() {
			since = time.Now()
		}
		tooLong := p.err != nil && p.until.Sub(since) > cmp.Or(l.GiveUp, giveUpAfter)
		refusal := p.err
		l.mu.Unlock()
		if left <= 0 {
			return nil
		}
		if tooLong {
			return refusal
		}
		t := time.NewTimer(left)
		select {
		case <-ctx.Done():
			t.Stop()
		case <-t.C:
		}
	}
}

// Pause holds back every call to provider until a time; an earlier one does not
// cut a pause short.
func (l *Limiter) Pause(provider string, until time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pauseOf(provider).extend(until)
}

func (p *pause) extend(until time.Time) {
	if until.After(p.until) {
		p.until = until
	}
}

// pauseOf returns the provider's pause; the caller holds mu.
func (l *Limiter) pauseOf(provider string) *pause {
	p := l.pauses[provider]
	if p == nil {
		if l.pauses == nil {
			l.pauses = map[string]*pause{}
		}
		p = &pause{}
		l.pauses[provider] = p
	}
	return p
}

// refused sets the pause after a call that began, at began, when number pauses
// had been set.
func (l *Limiter) refused(provider string, number int, began time.Time, r *rateLimited) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.pauseOf(provider)
	now := time.Now()
	p.err = r.error
	if number != p.number {
		// Refused beside the call that set the pause: it is one refusal, not two.
		if r.retryAfter > 0 {
			p.extend(now.Add(r.retryAfter))
		}
		return
	}
	// A provider left alone this long is not refusing "in a row" any more.
	if p.since.IsZero() || began.Sub(p.until) > cmp.Or(l.GiveUp, giveUpAfter) {
		p.since, p.grown = now, 0
	}
	d := r.retryAfter
	if d <= 0 {
		p.grown = min(max(2*p.grown, cmp.Or(l.FirstPause, firstPause)), cmp.Or(l.MaxPause, maxPause))
		d = p.grown
	}
	p.number++
	p.extend(now.Add(d))
}

// succeeded ends the row of refusals after a call that began since the last pause
// was set, or since the row started: the provider is answering.
func (l *Limiter) succeeded(provider string, number int, began time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.pauseOf(provider); number == p.number || began.After(p.since) {
		p.since, p.grown = time.Time{}, 0
	}
}
