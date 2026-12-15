package pace_test

import (
	"runtime"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/Cyenoch/mygostack/pace"
)

func TestDebouncerTrailing(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var got []string
	d := pace.NewDebouncer(func(v string) { got = append(got, v) }, pace.DebounceOptions{
		Wait:  100 * time.Millisecond,
		Clock: clk,
	})

	if d.Pending() || d.PeekPending() {
		t.Fatal("expected idle initially")
	}

	d.Trigger("a")
	if !d.Pending() || !d.PeekPending() {
		t.Fatal("expected pending after trigger")
	}
	clk.Advance(60 * time.Millisecond)
	d.Trigger("b")
	clk.Advance(60 * time.Millisecond)
	if len(got) != 0 {
		t.Fatalf("invoked too early: %v", got)
	}
	clk.Advance(40 * time.Millisecond)
	if len(got) != 1 || got[0] != "b" {
		t.Fatalf("got = %v, want [b]", got)
	}
	if d.Pending() || d.PeekPending() {
		t.Fatal("expected idle after trailing fire")
	}
}

func TestDebouncerLeading(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var got []int
	d := pace.NewDebouncer(func(v int) { got = append(got, v) }, pace.DebounceOptions{
		Wait:  100 * time.Millisecond,
		Edge:  pace.EdgeLeading,
		Clock: clk,
	})

	d.Trigger(1)
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("leading fire failed: %v", got)
	}
	if d.Pending() || d.PeekPending() {
		t.Fatal("EdgeLeading should not report trailing pending")
	}
	if d.Flush() {
		t.Fatal("EdgeLeading Flush() should return false")
	}

	clk.Advance(60 * time.Millisecond)
	d.Trigger(2) // ignored, extends quiet period to t=160ms
	clk.Advance(60 * time.Millisecond)
	d.Trigger(3) // still cooling (t=120ms < 160ms)
	if len(got) != 1 {
		t.Fatalf("should ignore during cooling: %v", got)
	}

	clk.Advance(100 * time.Millisecond)
	d.Trigger(4)
	if len(got) != 2 || got[1] != 4 {
		t.Fatalf("got = %v, want [1 4]", got)
	}

	if !d.Cancel() {
		t.Fatal("Cancel during cooling should return true")
	}
	d.Trigger(5) // cooling was cancelled, so fires immediately
	if len(got) != 3 || got[2] != 5 {
		t.Fatalf("got = %v, want [1 4 5]", got)
	}
}

func TestDebouncerBoth(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var got []string
	d := pace.NewDebouncer(func(v string) { got = append(got, v) }, pace.DebounceOptions{
		Wait:  100 * time.Millisecond,
		Edge:  pace.EdgeBoth,
		Clock: clk,
	})

	// Single trigger: leading only, no trailing call.
	d.Trigger("first")
	if len(got) != 1 || got[0] != "first" {
		t.Fatalf("got = %v, want [first]", got)
	}
	if d.Pending() {
		t.Fatal("Pending() after single EdgeBoth trigger should be false")
	}
	clk.Advance(100 * time.Millisecond)
	if len(got) != 1 {
		t.Fatalf("unexpected trailing fire: %v", got)
	}

	// Burst: leading + trailing.
	d.Trigger("a")
	d.Trigger("b")
	d.Trigger("c")
	if !d.Pending() {
		t.Fatal("Pending() should be true after follow-up triggers")
	}
	if len(got) != 2 || got[1] != "a" {
		t.Fatalf("got = %v, want [first a]", got)
	}
	clk.Advance(100 * time.Millisecond)
	if len(got) != 3 || got[2] != "c" {
		t.Fatalf("got = %v, want [first a c]", got)
	}
	if d.Pending() {
		t.Fatal("Pending() should be false after trailing fire")
	}
}

func TestDebouncerMaxWait(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var got []int
	d := pace.NewDebouncer(func(v int) { got = append(got, v) }, pace.DebounceOptions{
		Wait:    100 * time.Millisecond,
		MaxWait: 250 * time.Millisecond,
		Clock:   clk,
	})

	for i := 1; i <= 5; i++ {
		d.Trigger(i)
		clk.Advance(60 * time.Millisecond)
	}
	// Triggered at t=0, 60, 120, 180, 240. MaxWait fires at t=250 (value 5).
	if len(got) != 1 || got[0] != 5 {
		t.Fatalf("at t=300ms got = %v, want [5]", got)
	}
	if d.Pending() {
		t.Fatal("should be idle after MaxWait fired")
	}

	// EdgeBoth + MaxWait
	var bothGot []int
	dBoth := pace.NewDebouncer(func(v int) { bothGot = append(bothGot, v) }, pace.DebounceOptions{
		Wait:    100 * time.Millisecond,
		MaxWait: 250 * time.Millisecond,
		Edge:    pace.EdgeBoth,
		Clock:   clk,
	})
	dBoth.Trigger(10) // leading at t=0
	for i := 1; i <= 4; i++ {
		clk.Advance(60 * time.Millisecond)
		dBoth.Trigger(10 + i)
	}
	// t=240: still waiting until t=250 (MaxWait from t=0)
	clk.Advance(10 * time.Millisecond)
	if len(bothGot) != 2 || bothGot[0] != 10 || bothGot[1] != 14 {
		t.Fatalf("EdgeBoth+MaxWait got = %v, want [10 14]", bothGot)
	}
}

func TestDebouncerFlushCancelAndReentrant(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var got []string
	var d *pace.Debouncer[string]
	d = pace.NewDebouncer(func(v string) {
		got = append(got, v)
		if v == "reenter" {
			d.Cancel()
		}
	}, pace.DebounceOptions{
		Wait:  50 * time.Millisecond,
		Clock: clk,
	})

	if d.Flush() || d.Cancel() {
		t.Fatal("idle Flush/Cancel should return false")
	}

	d.Trigger("x")
	if !d.Flush() {
		t.Fatal("Flush() = false, want true")
	}
	if d.Pending() || clk.Pending() != 0 {
		t.Fatal("expected idle and no timers after Flush")
	}

	d.Trigger("y")
	if !d.Cancel() {
		t.Fatal("Cancel() = false, want true")
	}
	clk.Advance(100 * time.Millisecond)
	if len(got) != 1 || got[0] != "x" {
		t.Fatalf("got = %v, want [x]", got)
	}

	d.Trigger("reenter")
	if !d.Flush() {
		t.Fatal("Flush(reenter) = false, want true")
	}
}

func TestDebouncerClearsPointerOnFlushAndCancel(t *testing.T) {
	type payload struct{ data [1024]byte }
	clk := pace.NewManualClock(time.Unix(0, 0))
	d := pace.NewDebouncer(func(*payload) {}, pace.DebounceOptions{
		Wait:  50 * time.Millisecond,
		Clock: clk,
	})

	wp1 := func() weak.Pointer[payload] {
		p := &payload{}
		d.Trigger(p)
		d.Flush()
		return weak.Make(p)
	}()
	wp2 := func() weak.Pointer[payload] {
		p := &payload{}
		d.Trigger(p)
		d.Cancel()
		return weak.Make(p)
	}()

	runtime.GC()
	runtime.GC()
	if wp1.Value() != nil {
		t.Fatal("Debouncer retained payload after Flush")
	}
	if wp2.Value() != nil {
		t.Fatal("Debouncer retained payload after Cancel")
	}
	runtime.KeepAlive(d)
}

func TestDebouncerConcurrentRace(t *testing.T) {
	done := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	d := pace.NewDebouncer(func(int) {
		mu.Lock()
		calls++
		mu.Unlock()
	}, pace.DebounceOptions{Wait: 2 * time.Millisecond})

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for i := range 50 {
				d.Trigger(base*100 + i)
				_ = d.Pending()
				_ = d.PeekPending()
			}
		}(g)
	}
	wg.Wait()
	d.Flush()
	close(done)
	<-done
	mu.Lock()
	c := calls
	mu.Unlock()
	if c == 0 {
		t.Fatal("expected at least one invocation")
	}

	// PendingSignal on RealClock must panic cleanly instead of racing.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("PendingSignal() on RealClock should panic")
			}
		}()
		d.PendingSignal()
	}()
}
