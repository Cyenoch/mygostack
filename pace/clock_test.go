package pace_test

import (
	"sync"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/pace"
	"github.com/egoist/mygo/ui"
)

func TestManualClockOrderAndStop(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clk := pace.NewManualClock(start)

	if !clk.Now().Equal(start) {
		t.Fatalf("Now() = %v, want %v", clk.Now(), start)
	}

	var order []string
	clk.AfterFunc(20*time.Millisecond, func() { order = append(order, "20a") })
	stopMid := clk.AfterFunc(15*time.Millisecond, func() { order = append(order, "15") })
	clk.AfterFunc(20*time.Millisecond, func() { order = append(order, "20b") })
	clk.AfterFunc(5*time.Millisecond, func() { order = append(order, "5") })

	if clk.Pending() != 4 {
		t.Fatalf("Pending() = %d, want 4", clk.Pending())
	}
	if !stopMid() {
		t.Fatal("first stopMid() = false, want true")
	}
	if stopMid() {
		t.Fatal("second stopMid() = true, want false")
	}
	if clk.Pending() != 3 {
		t.Fatalf("Pending() after stop = %d, want 3", clk.Pending())
	}

	clk.Advance(10 * time.Millisecond)
	if len(order) != 1 || order[0] != "5" {
		t.Fatalf("after 10ms order = %v, want [5]", order)
	}
	if !clk.Now().Equal(start.Add(10 * time.Millisecond)) {
		t.Fatalf("Now() = %v, want +10ms", clk.Now())
	}

	clk.Advance(10 * time.Millisecond)
	want := []string{"5", "20a", "20b"}
	if len(order) != len(want) {
		t.Fatalf("after 20ms order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order[%d] = %q, want %q", i, order[i], want[i])
		}
	}
	if clk.Pending() != 0 {
		t.Fatalf("Pending() = %d, want 0", clk.Pending())
	}
}

func TestManualClockReentrantAndNegative(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(100, 0))
	var ran int
	clk.AfterFunc(-5*time.Millisecond, func() {
		ran++
		clk.AfterFunc(10*time.Millisecond, func() { ran++ })
	})
	clk.Advance(-1 * time.Millisecond)
	if ran != 1 {
		t.Fatalf("ran = %d, want 1", ran)
	}
	clk.Advance(10 * time.Millisecond)
	if ran != 2 {
		t.Fatalf("ran = %d, want 2", ran)
	}
}

func TestManualClockConcurrent(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var mu sync.Mutex
	count := 0
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				stop := clk.AfterFunc(5*time.Millisecond, func() {
					mu.Lock()
					count++
					mu.Unlock()
				})
				_ = stop
			}
		}()
	}
	wg.Wait()
	clk.Advance(10 * time.Millisecond)
	if count != 160 {
		t.Fatalf("count = %d, want 160", count)
	}
}

func TestContextClockNilPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("ContextClock(nil) did not panic")
		}
	}()
	pace.ContextClock(nil)
}

func TestContextClockWithTester(t *testing.T) {
	var clk pace.Clock
	fired := 0
	tt := ui.NewTester(func() {
		clk = pace.ContextClock(ui.Current())
		ui.Text("clock")
	}, 200, 100)
	defer tt.Close()

	t0 := clk.Now()
	stopCancel := clk.AfterFunc(50*time.Millisecond, func() { fired += 100 })
	stopKeep := clk.AfterFunc(50*time.Millisecond, func() { fired++ })

	if !stopCancel() {
		t.Fatal("stopCancel() = false, want true")
	}
	if stopCancel() {
		t.Fatal("second stopCancel() = true, want false")
	}

	// Tester.Advance(d) ends with Frame(), moving the virtual clock by d + 16ms.
	tt.Advance(20 * time.Millisecond)
	if fired != 0 {
		t.Fatalf("fired early: %d", fired)
	}
	tt.Advance(20 * time.Millisecond)
	if fired != 1 {
		t.Fatalf("fired = %d, want 1", fired)
	}
	if stopKeep() {
		t.Fatal("stopKeep() after fire = true, want false")
	}
	if !clk.Now().After(t0) {
		t.Fatalf("clk.Now() did not advance: %v vs %v", clk.Now(), t0)
	}
}

func TestRealClockSmoke(t *testing.T) {
	clk := pace.RealClock()
	if clk.Now().IsZero() {
		t.Fatal("RealClock().Now() is zero")
	}
	stop := clk.AfterFunc(time.Hour, func() {})
	if !stop() {
		t.Fatal("RealClock().AfterFunc stop() = false, want true")
	}
}
