package pace

import (
	"math/bits"
	"sync"
	"time"
)

// RateLimitStrategy selects the rate limiting algorithm.
// Its zero value is TokenBucket.
type RateLimitStrategy uint8

const (
	// TokenBucket refills tokens continuously at Limit/Window up to Burst capacity.
	TokenBucket RateLimitStrategy = iota
	// SlidingWindow tracks exact request timestamps in a fixed-capacity ring buffer of size Limit.
	SlidingWindow
)

// RateLimitOptions configures a RateLimiter.
type RateLimitOptions struct {
	Limit    int
	Window   time.Duration
	Burst    int // TokenBucket capacity; defaults to Limit when <= 0.
	Strategy RateLimitStrategy
	Clock    Clock // Defaults to RealClock() when nil.
}

// RateLimiter enforces rate limits using either TokenBucket or SlidingWindow.
// All methods are safe for concurrent use.
type RateLimiter struct {
	mu       sync.Mutex
	strategy RateLimitStrategy
	limit    int
	window   time.Duration
	burst    int
	clock    Clock

	// TokenBucket state (exact integer fractional remainder in [0, window)).
	tokens     uint64
	rem        uint64
	lastRefill time.Time

	// SlidingWindow ring buffer state.
	ring  []time.Time
	head  int
	count int
}

// NewRateLimiter creates a RateLimiter configured by opts.
func NewRateLimiter(opts RateLimitOptions) *RateLimiter {
	clk := defaultClock(opts.Clock)
	limit := max(opts.Limit, 0)
	burst := opts.Burst
	if burst <= 0 {
		burst = limit
	}
	r := &RateLimiter{
		strategy:   opts.Strategy,
		limit:      limit,
		window:     opts.Window,
		burst:      burst,
		clock:      clk,
		lastRefill: clk.Now(),
	}
	if opts.Strategy == TokenBucket {
		r.tokens = uint64(burst)
	} else if limit > 0 {
		r.ring = make([]time.Time, limit)
	}
	return r
}

// Allow reports whether 1 request is permitted now and consumes it if allowed.
func (r *RateLimiter) Allow() bool {
	return r.AllowN(1)
}

// AllowN reports whether n requests are permitted now and consumes them if allowed.
func (r *RateLimiter) AllowN(n int) bool {
	if n <= 0 {
		return n == 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.limit <= 0 {
		return false
	}
	if r.strategy == SlidingWindow {
		if n > r.limit {
			return false
		}
		if r.window <= 0 {
			return true
		}
		now := r.clock.Now()
		r.evictSlidingLocked(now)
		if r.count+n > r.limit {
			return false
		}
		for range n {
			idx := (r.head + r.count) % r.limit
			r.ring[idx] = now
			r.count++
		}
		return true
	}

	// TokenBucket
	if n > r.burst {
		return false
	}
	if r.window <= 0 {
		return true
	}
	now := r.clock.Now()
	r.refillTokenBucketLocked(now)
	if r.tokens < uint64(n) {
		return false
	}
	r.tokens -= uint64(n)
	return true
}

// Remaining returns the number of requests currently available without waiting.
func (r *RateLimiter) Remaining() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.limit <= 0 {
		return 0
	}
	if r.strategy == SlidingWindow {
		if r.window <= 0 {
			return r.limit
		}
		r.evictSlidingLocked(r.clock.Now())
		return r.limit - r.count
	}

	if r.window <= 0 {
		return r.burst
	}
	r.refillTokenBucketLocked(r.clock.Now())
	return int(r.tokens)
}

// RetryAfter returns the minimum duration until at least 1 request will be allowed.
// It returns 0 if a request is allowed immediately (or if Limit <= 0, 0 is not meaningful: returns 0 when Window <= 0).
func (r *RateLimiter) RetryAfter() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.limit <= 0 || r.window <= 0 {
		return 0
	}
	now := r.clock.Now()
	if r.strategy == SlidingWindow {
		r.evictSlidingLocked(now)
		if r.count < r.limit {
			return 0
		}
		return r.ring[r.head].Add(r.window).Sub(now)
	}

	r.refillTokenBucketLocked(now)
	if r.tokens >= 1 {
		return 0
	}
	need := uint64(r.window) - r.rem
	lim := uint64(r.limit)
	waitNs := (need-1)/lim + 1
	return time.Duration(waitNs)
}

// Reset restores the rate limiter to its initial full-capacity state at Clock.Now().
func (r *RateLimiter) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.clock.Now()
	if r.strategy == SlidingWindow {
		r.head = 0
		r.count = 0
		clear(r.ring)
		return
	}
	r.tokens = uint64(r.burst)
	r.rem = 0
	r.lastRefill = now
}

func (r *RateLimiter) evictSlidingLocked(now time.Time) {
	cutoff := now.Add(-r.window)
	for r.count > 0 && !r.ring[r.head].After(cutoff) {
		r.ring[r.head] = time.Time{}
		r.head = (r.head + 1) % r.limit
		r.count--
	}
}

func (r *RateLimiter) refillTokenBucketLocked(now time.Time) {
	if !now.After(r.lastRefill) {
		return
	}
	burst := uint64(r.burst)
	if r.tokens >= burst {
		r.rem = 0
		r.lastRefill = now
		return
	}
	elapsed := uint64(now.Sub(r.lastRefill))
	r.lastRefill = now
	win := uint64(r.window)
	lim := uint64(r.limit)

	wholeWin := elapsed / win
	if wholeWin > 0 {
		need := burst - r.tokens
		if wholeWin >= (need+lim-1)/lim {
			r.tokens = burst
			r.rem = 0
			return
		}
		r.tokens += wholeWin * lim
		elapsed %= win
	}

	q := lim / win
	rm := lim % win
	if q > 0 {
		add := elapsed * q
		if r.tokens+add >= burst {
			r.tokens = burst
			r.rem = 0
			return
		}
		r.tokens += add
	}

	hi, lo := bits.Mul64(elapsed, rm)
	lo, carry := bits.Add64(lo, r.rem, 0)
	hi += carry
	quo, newRem := bits.Div64(hi, lo, win)
	r.rem = newRem
	if r.tokens+quo >= burst {
		r.tokens = burst
		r.rem = 0
		return
	}
	r.tokens += quo
}
