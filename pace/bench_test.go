package pace_test

import (
	"context"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/pace"
)

func BenchmarkRateLimiterAllowTokenBucket(b *testing.B) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	rl := pace.NewRateLimiter(pace.RateLimitOptions{
		Limit:  1_000_000,
		Window: time.Second,
		Burst:  1_000_000,
		Clock:  clk,
	})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !rl.Allow() {
			rl.Reset()
		}
	}
}

func BenchmarkRateLimiterAllowSlidingWindow(b *testing.B) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	rl := pace.NewRateLimiter(pace.RateLimitOptions{
		Limit:    1024,
		Window:   time.Second,
		Strategy: pace.SlidingWindow,
		Clock:    clk,
	})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !rl.Allow() {
			rl.Reset()
		}
	}
}

func BenchmarkBatcherAddNonTriggering(b *testing.B) {
	batcher := pace.NewBatcher(func([]int) {}, pace.BatchOptions{
		MaxSize: 2048,
	})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		batcher.Add(i)
		if i&1023 == 1023 {
			batcher.Cancel()
		}
	}
}

func BenchmarkDebouncerTrigger(b *testing.B) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	d := pace.NewDebouncer(func(int) {}, pace.DebounceOptions{
		Wait:  50 * time.Millisecond,
		Clock: clk,
	})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		d.Trigger(i)
	}
	d.Cancel()
}

func BenchmarkThrottlerTrigger(b *testing.B) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	th := pace.NewThrottler(func(int) {}, pace.ThrottleOptions{
		Interval: 50 * time.Millisecond,
		Clock:    clk,
	})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		th.Trigger(i)
	}
	th.Cancel()
}

func BenchmarkThrottlerTriggerNow(b *testing.B) {
	th := pace.NewThrottler(func(int) {}, pace.ThrottleOptions{
		Interval: 50 * time.Millisecond,
		Clock:    pace.NewManualClock(time.Time{}),
	})
	b.ReportAllocs()
	for b.Loop() {
		th.TriggerNow(1)
	}
}

func BenchmarkAsyncQueuerEnqueue(b *testing.B) {
	done := make(chan struct{}, 1)
	q := pace.NewAsyncQueuer(func(_ context.Context, v int) (int, error) {
		return v, nil
	}, pace.AsyncQueueOptions[int]{
		Concurrency: 1,
		OnSuccess: func(int) {
			select {
			case done <- struct{}{}:
			default:
			}
		},
	})
	defer q.Stop()

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		q.Enqueue(i)
		<-done
	}
}
