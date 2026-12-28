package maintenance

import (
	"context"
	"time"
)

// nextRun returns the first time after now at which the clock reads at
// ("HH:MM", local); an invalid at falls back to the default.
func nextRun(now time.Time, at string) time.Time {
	t, err := time.Parse("15:04", at)
	if err != nil {
		t, _ = time.Parse("15:04", defaultAt)
	}
	now = now.Local()
	next := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if !next.After(now) {
		next = time.Date(now.Year(), now.Month(), now.Day()+1, t.Hour(), t.Minute(), 0, 0, now.Location())
	}
	return next
}

func (s *Service) at(ctx context.Context) string {
	at := defaultAt
	if s.Settings != nil {
		var v string
		if ok, err := s.Settings.Get(ctx, KeyAt, &v); err == nil && ok {
			at = v
		}
	}
	return at
}

// Run blocks until ctx ends. It runs maintenance once at start if the last
// run is more than a day old (or there was none), then every day at the
// configured time.
func (s *Service) Run(ctx context.Context) {
	last, ok, err := s.Last(ctx)
	if err != nil {
		s.log().Error("maintenance: read last run", "err", err)
	}
	if !ok || s.now().Sub(last.At) > 24*time.Hour {
		s.runLogged(ctx, true)
	}
	for {
		now := s.now()
		timer := time.NewTimer(nextRun(now, s.at(ctx)).Sub(now))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			s.runLogged(ctx, false)
		}
	}
}

func (s *Service) runLogged(ctx context.Context, startUp bool) {
	if _, err := s.run(ctx, startUp); err != nil {
		s.log().Error("maintenance run", "err", err)
	}
}
