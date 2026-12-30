package httpapi

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// burst is how many orders a customer may create at once, before the rate
// applies.
const burst = 30

// Option changes what New serves.
type Option func(*api)

// WithRateLimit lets each customer create perSecond orders per second, after a
// burst. Zero means no limit. The count is of this instance, in memory: with
// more instances, a customer gets as much from each.
func WithRateLimit(perSecond float64, now func() time.Time) Option {
	return func(a *api) {
		if perSecond > 0 {
			a.limiter = newLimiter(perSecond, now)
		}
	}
}

// limiter keeps, for each customer, the time at which the whole burst is
// available again (GCRA). A customer past that time is the same as a new one,
// and is forgotten.
type limiter struct {
	interval time.Duration // between two requests at the rate
	now      func() time.Time

	mu    sync.Mutex
	full  map[string]time.Time
	swept time.Time
}

func newLimiter(perSecond float64, now func() time.Time) *limiter {
	return &limiter{
		interval: time.Duration(float64(time.Second) / perSecond),
		now:      now,
		full:     map[string]time.Time{},
	}
}

// wait counts a request of the customer and returns zero. If the customer has
// to wait first, it counts nothing and returns for how long.
func (l *limiter) wait(customer string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.swept) >= time.Minute {
		for id, full := range l.full {
			if !full.After(now) {
				delete(l.full, id)
			}
		}
		l.swept = now
	}

	full := l.full[customer]
	if full.Before(now) {
		full = now
	}
	full = full.Add(l.interval)
	if wait := full.Sub(now) - burst*l.interval; wait > 0 {
		return wait
	}
	l.full[customer] = full
	return 0
}

// limited answers 429 to a customer over the limit.
func (a *api) limited(next handler) handler {
	if a.limiter == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request, customerID string) {
		if wait := a.limiter.wait(customerID); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many orders, try again later")
			return
		}
		next(w, r, customerID)
	}
}
