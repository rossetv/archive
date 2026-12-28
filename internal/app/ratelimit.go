package app

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/web"
)

// rateWindow and rateMaxKeys bound the limiter: a fixed window per caller, and
// a cap on how many callers it remembers.
const (
	rateWindow  = time.Minute
	rateMaxKeys = 10000
)

// limiter allows each caller address a number of requests per window.
type limiter struct {
	max int
	now func() time.Time
	// refused, when set, is told of each request turned away.
	refused func(ctx context.Context, ip string)

	mu   sync.Mutex
	hits map[string]hitCount
}

type hitCount struct {
	start time.Time
	n     int
}

func newLimiter(max int, now func() time.Time) *limiter {
	return &limiter{max: max, now: now, hits: map[string]hitCount{}}
}

func (l *limiter) allow(ip string) bool {
	// A whole IPv6 /64 belongs to one subscriber.
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		ip = netip.PrefixFrom(a, 64).Masked().String()
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.hits) >= rateMaxKeys {
		for k, h := range l.hits {
			if now.Sub(h.start) >= rateWindow {
				delete(l.hits, k)
			}
		}
		if len(l.hits) >= rateMaxKeys {
			l.evictOldest()
		}
	}
	h := l.hits[ip]
	if now.Sub(h.start) >= rateWindow {
		h = hitCount{start: now}
	}
	if h.n >= l.max {
		return false
	}
	h.n++
	l.hits[ip] = h
	return true
}

// evictOldest drops the quarter of callers whose window began first, so a
// flood of new addresses never wipes the counters of the rest, and the scan
// is paid once per quarter-map of new callers, not on every request.
func (l *limiter) evictOldest() {
	starts := make([]time.Time, 0, len(l.hits))
	for _, h := range l.hits {
		starts = append(starts, h.start)
	}
	slices.SortFunc(starts, time.Time.Compare)
	n := len(starts) / 4
	cut := starts[n]
	for k, h := range l.hits {
		if n > 0 && !h.start.After(cut) {
			delete(l.hits, k)
			n--
		}
	}
}

// limited wraps h so a caller past the limit gets 429. It reads the address
// the web layer resolved, so it must run behind web.New.
func (l *limiter) limited(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := web.ClientIP(r.Context()); !l.allow(ip) {
			w.Header().Set("Retry-After", "60")
			const msg = "too many tries; wait a minute and try again"
			if strings.HasPrefix(r.URL.Path, "/oauth/") {
				web.JSON(w, http.StatusTooManyRequests, map[string]string{"error": "temporarily_unavailable", "error_description": msg})
			} else {
				web.Error(w, http.StatusTooManyRequests, msg)
			}
			if l.refused != nil {
				l.refused(r.Context(), ip)
			}
			return
		}
		h.ServeHTTP(w, r)
	})
}
