package pace_test

import (
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/Cyenoch/mygostack/pace"
)

func TestBatcherSizeAndIsolation(t *testing.T) {
	var batches [][]int
	b := pace.NewBatcher(func(items []int) {
		batches = append(batches, items)
	}, pace.BatchOptions{MaxSize: 3})

	b.Add(1)
	b.Add(2)
	if b.Pending() != 2 || b.PeekPending() != 2 {
		t.Fatalf("Pending() = %d, want 2", b.Pending())
	}
	b.Add(3)
	if b.Pending() != 0 {
		t.Fatalf("Pending() after MaxSize flush = %d, want 0", b.Pending())
	}

	b.Add(4)
	b.Add(5)
	if !b.Flush() {
		t.Fatal("Flush() = false, want true")
	}
	if b.Flush() {
		t.Fatal("second Flush() = true, want false")
	}

	if len(batches) != 2 {
		t.Fatalf("batches count = %d, want 2", len(batches))
	}
	if !slices.Equal(batches[0], []int{1, 2, 3}) {
		t.Fatalf("batches[0] = %v, want [1 2 3]", batches[0])
	}
	if !slices.Equal(batches[1], []int{4, 5}) {
		t.Fatalf("batches[1] = %v, want [4 5]", batches[1])
	}
}

func TestBatcherMaxWaitNotResetByAdd(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	var batches [][]string
	b := pace.NewBatcher(func(items []string) {
		batches = append(batches, items)
	}, pace.BatchOptions{
		MaxSize: 5,
		MaxWait: 100 * time.Millisecond,
		Clock:   clk,
	})

	b.Add("a")
	clk.Advance(60 * time.Millisecond)
	b.Add("b")
	clk.Advance(40 * time.Millisecond) // 100ms since first item "a"

	if len(batches) != 1 || !slices.Equal(batches[0], []string{"a", "b"}) {
		t.Fatalf("batches = %v, want [[a b]]", batches)
	}
	if clk.Pending() != 0 {
		t.Fatalf("timers remaining = %d, want 0", clk.Pending())
	}
}

func TestBatcherClearsBufferPointersOnFlushAndCancel(t *testing.T) {
	type item struct{ data [512]byte }
	clk := pace.NewManualClock(time.Unix(0, 0))
	b := pace.NewBatcher(func(items []*item) {}, pace.BatchOptions{
		MaxSize: 4,
		MaxWait: 100 * time.Millisecond,
		Clock:   clk,
	})

	wpFlush := func() weak.Pointer[item] {
		x := &item{}
		b.Add(x)
		b.Flush()
		return weak.Make(x)
	}()

	wpCancel := func() weak.Pointer[item] {
		x := &item{}
		b.Add(x)
		if !b.Cancel() {
			t.Fatal("Cancel() = false, want true")
		}
		return weak.Make(x)
	}()

	runtime.GC()
	runtime.GC()
	if wpFlush.Value() != nil {
		t.Fatal("Batcher retained item pointer after Flush")
	}
	if wpCancel.Value() != nil {
		t.Fatal("Batcher retained item pointer after Cancel")
	}
	if clk.Pending() != 0 {
		t.Fatalf("timers remaining = %d, want 0", clk.Pending())
	}
	runtime.KeepAlive(b)
}

func TestBatcherRealClockPendingRace(t *testing.T) {
	b := pace.NewBatcher(func([]int) {}, pace.BatchOptions{
		MaxSize: 16,
		MaxWait: time.Millisecond,
	})
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for i := range 50 {
				b.Add(base*100 + i)
				_ = b.Pending()
				_ = b.PeekPending()
			}
		}(g)
	}
	wg.Wait()
	b.Cancel()

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("PendingSignal() on RealClock should panic")
			}
		}()
		b.PendingSignal()
	}()
}
