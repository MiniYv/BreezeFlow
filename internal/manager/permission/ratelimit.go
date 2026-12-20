package permission

import (
	"sync"
	"time"

	"obrt/internal/model"
)

// rateLimiter is a lazy sliding window counter keyed by endpoint plus action.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
}

type rateBucket struct {
	limit  model.RateLimit
	window time.Duration
	start  time.Time
	cur    int
	prev   int
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: map[string]*rateBucket{}}
}

// allow consumes one slot when the sliding window has room. A changed limit
// replaces the bucket immediately so hot updates take effect on the next call.
func (r *rateLimiter) allow(key string, limit model.RateLimit, now time.Time) bool {
	limit = sanitizeLimit(limit)
	window, ok := WindowDuration(limit.Window)
	if !ok {
		window = time.Minute
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.buckets[key]
	if b == nil || b.limit != limit {
		b = &rateBucket{limit: limit, window: window, start: now}
		r.buckets[key] = b
	} else {
		b.advance(now)
	}
	weighted := float64(b.prev) * (1 - float64(now.Sub(b.start))/float64(b.window))
	if int(weighted)+b.cur >= limit.Count {
		return false
	}
	b.cur++
	return true
}

func (b *rateBucket) advance(now time.Time) {
	elapsed := now.Sub(b.start)
	if elapsed < b.window {
		return
	}
	if elapsed >= 2*b.window {
		b.prev, b.cur, b.start = 0, 0, now
		return
	}
	b.prev, b.cur, b.start = b.cur, 0, b.start.Add(b.window)
}
