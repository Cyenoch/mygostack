package pace_test

import (
	"runtime"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/Cyenoch/mygostack/pace"
)

func TestThrottlerLeadingTrailing(t *testing.T) {
	start := time.Unix(100, 0)
	clk := pace.NewManualClock(start)
	var got []int
	th := pace.NewThrottler(func(v int) { got = append(got, v) }, pace.ThrottleOptions{
		Interval: 100 * time.Millisecond,
		Clock:    clk,
	})

	if !th.NextAllowedAt().Equal(start) {
		t.Fatalf("idle NextAllowedAt = %v, want %v", th.NextAllowedAt(), start)
	}

	th.Trigger(1) // immediate leading at t=0
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("got = %v, want [1]", got)
	}
	if th.Pending() {
		t.Fatal("Pending should be false before any cooling trigger")
	}
	if !th.NextAllowedAt().Equal(start.Add(100 * time.Millisecond)) {
		t.Fatalf("NextAllowedAt = %v, want +100ms", th.NextAllowedAt())
	}

	clk.Advance(30 * time.Millisecond)
	th.Trigger(2)
	th.Trigger(3)
	if !th.Pending() || !th.PeekPending() {
		t.Fatal("Pending should be true during coolingTrailing")
	}

	clk.Advance(70 * time.Millisecond) // t=100ms: trailing 3 fires, enters fresh 100ms cooling
	if len(got) != 2 || got[1] != 3 {
		t.Fatalf("got = %v, want [1 3]", got)
	}
	if th.Pending() {
		t.Fatal("Pending should be false after trailing execution")
	}

	clk.Advance(20 * time.Millisecond) // t=120ms: still cooling until t=200ms
	th.Trigger(4)
	if len(got) != 2 {
		t.Fatalf("should not fire leading inside trailing cooldown: %v", got)
	}

	clk.Advance(80 * time.Millisecond) // t=200ms: trailing 4 fires
	if len(got) != 3 || got[2] != 4 {
		t.Fatalf("got = %v, want [1 3 4]", got)
	}

	clk.Advance(100 * time.Millisecond) // t=300ms: cooldown finishes cleanly
	if clk.Pending() != 0 {
		t.Fatalf("expected 0 pending timers, got %d", clk.Pending())
	}
}

func TestThrottlerLeadingOnly(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var got []int
	th := pace.NewThrottler(func(v int) { got = append(got, v) }, pace.ThrottleOptions{
		Interval: 100 * time.Millisecond,
		Edge:     pace.ThrottleLeading,
		Clock:    clk,
	})

	th.Trigger(1)
	th.Trigger(2)
	if th.Pending() || th.Flush() {
		t.Fatal("ThrottleLeading should have no pending trailing call")
	}
	clk.Advance(100 * time.Millisecond)
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("got = %v, want [1]", got)
	}
	th.Trigger(3)
	if len(got) != 2 || got[1] != 3 {
		t.Fatalf("got = %v, want [1 3]", got)
	}
}

func TestThrottlerTrailingOnly(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var got []int
	th := pace.NewThrottler(func(v int) { got = append(got, v) }, pace.ThrottleOptions{
		Interval: 100 * time.Millisecond,
		Edge:     pace.ThrottleTrailing,
		Clock:    clk,
	})

	th.Trigger(1)
	if len(got) != 0 || !th.Pending() {
		t.Fatalf("ThrottleTrailing should defer first trigger; got=%v pending=%v", got, th.Pending())
	}
	clk.Advance(50 * time.Millisecond)
	th.Trigger(2)
	clk.Advance(50 * time.Millisecond)
	if len(got) != 1 || got[0] != 2 {
		t.Fatalf("got = %v, want [2]", got)
	}
	if th.Pending() || clk.Pending() != 0 {
		t.Fatal("expected idle and zero timers after ThrottleTrailing execution")
	}
}

func TestThrottlerFlushCancelAndGC(t *testing.T) {
	type payload struct{ buf [512]byte }
	clk := pace.NewManualClock(time.Unix(0, 0))
	var last *payload
	th := pace.NewThrottler(func(v *payload) { last = v }, pace.ThrottleOptions{
		Interval: 100 * time.Millisecond,
		Edge:     pace.ThrottleTrailing,
		Clock:    clk,
	})

	wpFlush := func() weak.Pointer[payload] {
		p := &payload{}
		th.Trigger(p)
		if !th.Flush() {
			t.Fatal("Flush() = false, want true")
		}
		last = nil
		return weak.Make(p)
	}()

	wpCancel := func() weak.Pointer[payload] {
		p := &payload{}
		th.Trigger(p)
		if !th.Cancel() {
			t.Fatal("Cancel() = false, want true")
		}
		return weak.Make(p)
	}()

	runtime.GC()
	runtime.GC()
	if wpFlush.Value() != nil {
		t.Fatal("Throttler retained payload after Flush")
	}
	if wpCancel.Value() != nil {
		t.Fatal("Throttler retained payload after Cancel")
	}
	runtime.KeepAlive(th)
	runtime.KeepAlive(last)
}

func TestThrottlerRealClockPendingRace(t *testing.T) {
	th := pace.NewThrottler(func(int) {}, pace.ThrottleOptions{Interval: time.Millisecond})
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for i := range 50 {
				th.Trigger(base*100 + i)
				_ = th.Pending()
				_ = th.PeekPending()
			}
		}(g)
	}
	wg.Wait()
	th.Cancel()

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("PendingSignal() on RealClock should panic")
			}
		}()
		th.PendingSignal()
	}()
}
