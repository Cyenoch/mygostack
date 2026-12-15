package pace_test

import (
	"sync"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/pace"
)

func TestRateLimiterTokenBucketExactRefill(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	rl := pace.NewRateLimiter(pace.RateLimitOptions{
		Limit:  10,
		Window: time.Second,
		Burst:  15,
		Clock:  clk,
	})

	if rl.Remaining() != 15 {
		t.Fatalf("initial Remaining() = %d, want 15", rl.Remaining())
	}
	if !rl.AllowN(15) {
		t.Fatal("AllowN(15) = false, want true")
	}
	if rl.Allow() {
		t.Fatal("Allow() after exhausting burst = true, want false")
	}
	if got := rl.RetryAfter(); got != 100*time.Millisecond {
		t.Fatalf("RetryAfter() = %v, want 100ms", got)
	}

	// 10 x 100ms must refill to exact 10 tokens with zero floating-point drift.
	for range 10 {
		clk.Advance(100 * time.Millisecond)
	}
	if rl.Remaining() != 10 {
		t.Fatalf("Remaining() after 10x100ms = %d, want 10", rl.Remaining())
	}

	// Sub-nanosecond / integer ceiling RetryAfter check for Limit=3, Window=10ns.
	rl2 := pace.NewRateLimiter(pace.RateLimitOptions{
		Limit:  3,
		Window: 10 * time.Nanosecond,
		Clock:  clk,
	})
	if !rl2.AllowN(3) {
		t.Fatal("rl2.AllowN(3) failed")
	}
	ra := rl2.RetryAfter()
	if ra != 4*time.Nanosecond {
		t.Fatalf("rl2.RetryAfter() = %v, want 4ns", ra)
	}
	clk.Advance(ra - time.Nanosecond)
	if rl2.Allow() {
		t.Fatal("rl2.Allow() succeeded 1ns before RetryAfter")
	}
	clk.Advance(time.Nanosecond)
	if !rl2.Allow() {
		t.Fatal("rl2.Allow() failed at RetryAfter")
	}

	rl2.Reset()
	if rl2.Remaining() != 3 {
		t.Fatalf("after Reset() Remaining() = %d, want 3", rl2.Remaining())
	}
}

func TestRateLimiterSlidingWindow(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	rl := pace.NewRateLimiter(pace.RateLimitOptions{
		Limit:    3,
		Window:   100 * time.Millisecond,
		Strategy: pace.SlidingWindow,
		Clock:    clk,
	})

	if !rl.Allow() {
		t.Fatal("t=0 Allow failed")
	}
	clk.Advance(30 * time.Millisecond) // t=30ms
	if !rl.AllowN(2) {
		t.Fatal("t=30ms AllowN(2) failed")
	}
	if rl.Remaining() != 0 {
		t.Fatalf("Remaining() = %d, want 0", rl.Remaining())
	}
	if rl.Allow() {
		t.Fatal("Allow() should fail when window is full")
	}
	if ra := rl.RetryAfter(); ra != 70*time.Millisecond {
		t.Fatalf("RetryAfter() = %v, want 70ms", ra)
	}

	clk.Advance(69 * time.Millisecond) // t=99ms
	if rl.Allow() {
		t.Fatal("t=99ms Allow() succeeded prematurely")
	}
	clk.Advance(1 * time.Millisecond) // t=100ms: t=0 entry expires
	if rl.Remaining() != 1 || !rl.Allow() {
		t.Fatal("t=100ms should have freed 1 slot")
	}
	if ra := rl.RetryAfter(); ra != 30*time.Millisecond {
		t.Fatalf("RetryAfter() = %v, want 30ms (for t=30ms entries)", ra)
	}

	rl.Reset()
	if rl.Remaining() != 3 {
		t.Fatalf("after Reset() Remaining() = %d, want 3", rl.Remaining())
	}
}

func TestRateLimiterEdgeCasesAndConcurrent(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	zeroLim := pace.NewRateLimiter(pace.RateLimitOptions{Limit: 0, Window: time.Second, Clock: clk})
	if zeroLim.Allow() || zeroLim.Remaining() != 0 {
		t.Fatal("zero Limit should allow nothing")
	}

	rl := pace.NewRateLimiter(pace.RateLimitOptions{Limit: 100, Window: time.Second, Clock: clk})
	if !rl.AllowN(0) || rl.AllowN(-1) || rl.AllowN(101) {
		t.Fatal("AllowN boundary mismatch")
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_ = rl.Allow()
				_ = rl.Remaining()
				_ = rl.RetryAfter()
			}
		}()
	}
	wg.Wait()
}
