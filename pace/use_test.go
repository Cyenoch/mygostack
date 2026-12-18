package pace_test

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Cyenoch/mygostack/pace"
	"github.com/egoist/mygo/ui"
)

func assertCleanTester(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("Tester.Untracked() = %v, want empty", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Fatalf("Tester.OwnedWrites() = %v, want empty", got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Fatalf("Tester.StaticEffects() = %v, want empty", got)
	}
}

func TestUseDebouncedValueAndCleanup(t *testing.T) {
	show := ui.NewSignal(true)
	src := ui.NewSignal("init")
	sliceSrc := ui.NewSignalFunc([]int{1}, slices.Equal[[]int])

	var debouncedRef ui.Reader[string]
	var debouncedSlice ui.Reader[[]int]
	var rawDebouncer *pace.Debouncer[string]
	var rawFired []string

	tt := ui.NewTester(func() {
		ui.Show(show, func() {
			debouncedRef = pace.UseDebouncedValue(src, 100*time.Millisecond)
			debouncedSlice = pace.UseDebouncedValueFunc(sliceSrc.Get, slices.Equal[[]int], 100*time.Millisecond)
			rawDebouncer = pace.UseDebouncer(func(v string) {
				rawFired = append(rawFired, v)
			}, pace.DebounceOptions{Wait: 100 * time.Millisecond})

			ui.Textf("deb:%s", debouncedRef)
			ui.Textf("pend:%v", rawDebouncer.PendingSignal())
			sliceLen := ui.NewMemo(func() int { return len(debouncedSlice.Get()) })
			ui.Textf("len:%d", sliceLen)
		})
	}, 300, 200)
	defer tt.Close()

	// Initial value must mirror src.Peek() immediately without firing debounce on mount.
	if !tt.HasExactText("deb:init") || !tt.HasExactText("pend:false") || rawDebouncer.Pending() {
		t.Fatalf("unexpected initial state: texts=%v pending=%v", tt.Texts(), rawDebouncer.Pending())
	}

	src.Set("next")
	sliceSrc.Set([]int{1, 2, 3})
	rawDebouncer.Trigger("raw1")
	tt.Advance(50 * time.Millisecond)
	if !tt.HasExactText("deb:init") || !tt.HasExactText("pend:true") {
		t.Fatalf("debounced updated early or pending not reactive: %v", tt.Texts())
	}

	tt.Advance(60 * time.Millisecond)
	if !tt.HasExactText("deb:next") || !tt.HasExactText("pend:false") {
		t.Fatalf("debounced did not update after wait: %v", tt.Texts())
	}
	if !tt.HasExactText("len:3") {
		t.Fatalf("debounced slice did not update: %v", tt.Texts())
	}
	if len(rawFired) != 1 || rawFired[0] != "raw1" {
		t.Fatalf("rawFired = %v, want [raw1]", rawFired)
	}

	// Unmounting must cancel pending timers via OnCleanup.
	rawDebouncer.Trigger("dropped")
	show.Set(false)
	tt.Advance(200 * time.Millisecond)
	if len(rawFired) != 1 {
		t.Fatalf("timer fired after unmount cleanup: %v", rawFired)
	}

	assertCleanTester(t, tt)
}

func TestUseThrottledValueAndCleanup(t *testing.T) {
	show := ui.NewSignal(true)
	src := ui.NewSignal(0)
	var throttled ui.Reader[int]
	var th *pace.Throttler[int]
	var thCalls []int

	tt := ui.NewTester(func() {
		ui.Show(show, func() {
			throttled = pace.UseThrottledValue(src, 100*time.Millisecond)
			th = pace.UseThrottler(func(v int) { thCalls = append(thCalls, v) }, pace.ThrottleOptions{
				Interval: 100 * time.Millisecond,
			})
			ui.Textf("val:%d", throttled)
		})
	}, 300, 200)
	defer tt.Close()

	if !tt.HasExactText("val:0") {
		t.Fatalf("unexpected initial text: %v", tt.Texts())
	}

	src.Set(1) // leading
	tt.Frame()
	if !tt.HasExactText("val:1") {
		t.Fatalf("expected leading update val:1, got %v", tt.Texts())
	}

	src.Set(2)
	src.Set(3)
	tt.Advance(100 * time.Millisecond)
	if !tt.HasExactText("val:3") {
		t.Fatalf("expected trailing update val:3, got %v", tt.Texts())
	}

	th.Trigger(10)
	th.Trigger(20)
	show.Set(false)
	tt.Advance(200 * time.Millisecond)
	if len(thCalls) != 1 || thCalls[0] != 10 {
		t.Fatalf("expected trailing throttler call cancelled on unmount, got %v", thCalls)
	}

	assertCleanTester(t, tt)
}

func TestUseAsyncQueuerUIThreadAffinityAndCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		show := ui.NewSignal(true)
		resultSig := ui.NewSignal("idle")
		started := make(chan int, 4)
		release1 := make(chan struct{})
		ctx2Cancelled := make(chan struct{})
		delivered1 := make(chan struct{})

		var q *pace.AsyncQueuer[int, string]

		tt := ui.NewTester(func() {
			ui.Show(show, func() {
				q = pace.UseAsyncQueuer(func(ctx context.Context, in int) (string, error) {
					started <- in
					if in == 1 {
						<-release1
						return "done-1", nil
					}
					if in == 2 {
						<-ctx.Done()
						close(ctx2Cancelled)
						return "", ctx.Err()
					}
					return "done-other", nil
				}, pace.AsyncQueueOptions[string]{
					Concurrency: 1,
					Wait:        50 * time.Millisecond,
					OnSuccess: func(s string) {
						// Must run on UI thread: setting reactive signal directly here must be safe & clean.
						resultSig.Set(s)
						close(delivered1)
					},
				})
				ui.Textf("res:%s", resultSig)
				runningCount := ui.NewMemo(func() int { return q.Status().Running })
				ui.Textf("run:%d", runningCount)
			})
		}, 300, 200)
		defer tt.Close()

		q.Enqueue(1)
		if got := <-started; got != 1 {
			t.Fatalf("started = %d, want 1", got)
		}
		close(release1)

		// Wait deterministically for worker uiCtx.Post before pumping a single frame
		// so virtual time advances by only 16ms (< Wait=50ms).
		synctest.Wait()
		tt.Frame()
		select {
		case <-delivered1:
		default:
			t.Fatal("expected delivered1 to close on first frame after worker Post")
		}
		if !tt.HasExactText("res:done-1") {
			t.Fatalf("expected res:done-1, got %v", tt.Texts())
		}

		// Enqueue task 2: Wait=50ms uses ContextClock, so it must wait for Tester.Advance.
		q.Enqueue(2)
		synctest.Wait()
		select {
		case v := <-started:
			t.Fatalf("task %d started before Wait elapsed", v)
		default:
		}
		tt.Advance(50 * time.Millisecond)
		if got := <-started; got != 2 {
			t.Fatalf("started = %d, want 2", got)
		}

		// Unmounting must Stop() the queuer and cancel task 2's ctx.
		show.Set(false)
		tt.Frame()
		<-ctx2Cancelled

		assertCleanTester(t, tt)
	})
}

func TestUseBatcherFlushOnCleanupAndDrop(t *testing.T) {
	showDrop := ui.NewSignal(true)
	showFlush := ui.NewSignal(true)
	var droppedBatches [][]int
	var flushedBatches [][]int
	var bDrop, bFlush *pace.Batcher[int]

	tt := ui.NewTester(func() {
		ui.Show(showDrop, func() {
			bDrop = pace.UseBatcher(func(items []int) {
				droppedBatches = append(droppedBatches, items)
			}, pace.BatchOptions{
				MaxSize:        5,
				MaxWait:        100 * time.Millisecond,
				FlushOnCleanup: false,
			})
			ui.Textf("drop:%d", bDrop.PendingSignal())
		})
		ui.Show(showFlush, func() {
			bFlush = pace.UseBatcher(func(items []int) {
				flushedBatches = append(flushedBatches, items)
			}, pace.BatchOptions{
				MaxSize:        5,
				MaxWait:        100 * time.Millisecond,
				FlushOnCleanup: true,
			})
			ui.Textf("flush:%d", bFlush.PendingSignal())
		})
	}, 300, 200)
	defer tt.Close()

	bDrop.Add(1)
	bFlush.Add(10)
	bFlush.Add(20)
	tt.Frame()
	if !tt.HasExactText("drop:1") || !tt.HasExactText("flush:2") {
		t.Fatalf("unexpected pending texts: %v", tt.Texts())
	}

	// Unmount both: bDrop cancels, bFlush flushes!
	showDrop.Set(false)
	showFlush.Set(false)
	tt.Advance(200 * time.Millisecond)

	if len(droppedBatches) != 0 {
		t.Fatalf("droppedBatches = %v, want empty", droppedBatches)
	}
	if len(flushedBatches) != 1 || !slices.Equal(flushedBatches[0], []int{10, 20}) {
		t.Fatalf("flushedBatches = %v, want [[10 20]]", flushedBatches)
	}

	assertCleanTester(t, tt)
}

func TestUseAsyncQueuerDrawToMatchUI(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resultSig := ui.NewSignal("none")
		started := make(chan int, 4)
		ctx1Done := make(chan struct{})
		allow1 := make(chan struct{})
		delivered := make(chan string, 2)
		var q *pace.AsyncQueuer[int, string]

		tt := ui.NewTester(func() {
			q = pace.UseAsyncQueuer(func(ctx context.Context, stroke int) (string, error) {
				started <- stroke
				if stroke == 1 {
					<-ctx.Done()
					close(ctx1Done)
					<-allow1
					return "stale-1", nil
				}
				return "match-" + string(rune('0'+stroke)), nil
			}, pace.AsyncQueueOptions[string]{
				Concurrency: 1,
				MaxSize:     1,
				Drop:        pace.DropOldest,
				Stale:       pace.CancelOlderInFlight,
				OnSuccess: func(res string) {
					resultSig.Set(res)
					delivered <- res
				},
			})
			ui.Textf("match:%s", resultSig)
		}, 300, 200)
		defer tt.Close()

		q.Enqueue(1)
		<-started
		q.Enqueue(2) // cancels 1
		<-ctx1Done
		q.Enqueue(3) // evicts 2
		close(allow1)

		synctest.Wait()
		tt.Frame() // drains task 1's Post -> drops stale-1 and starts task 3
		synctest.Wait()
		tt.Frame() // drains task 3's Post -> delivers match-3

		select {
		case res := <-delivered:
			if res != "match-3" {
				t.Fatalf("got unexpected stale delivery %q", res)
			}
		default:
			t.Fatal("expected match-3 delivery after two deterministic frames")
		}
		select {
		case extra := <-delivered:
			t.Fatalf("got unexpected extra delivery %q", extra)
		default:
		}
		if !tt.HasExactText("match:match-3") {
			t.Fatalf("texts = %v, want match:match-3", tt.Texts())
		}
		assertCleanTester(t, tt)
	})
}
