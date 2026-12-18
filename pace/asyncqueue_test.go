package pace_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/Cyenoch/mygostack/pace"
)

func TestAsyncQueuerFIFOAndLIFO(t *testing.T) {
	for _, order := range []pace.QueueOrder{pace.FIFO, pace.LIFO} {
		gate := make(chan struct{})
		started := make(chan int, 4)
		var mu sync.Mutex
		var results []int
		doneAll := make(chan struct{})

		q := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
			started <- in
			if in == 1 {
				<-gate
			}
			return in * 10, nil
		}, pace.AsyncQueueOptions[int]{
			Concurrency: 1,
			Order:       order,
			OnSuccess: func(out int) {
				mu.Lock()
				results = append(results, out)
				if len(results) == 3 {
					close(doneAll)
				}
				mu.Unlock()
			},
		})

		q.Enqueue(1)
		if got := <-started; got != 1 {
			t.Fatalf("first started = %d, want 1", got)
		}
		q.Enqueue(2)
		q.Enqueue(3)
		if st := q.PeekStatus(); st.Pending != 2 || st.Running != 1 {
			t.Fatalf("status = %+v, want {Pending:2 Running:1}", st)
		}

		close(gate)
		gotStart := []int{1, <-started, <-started}
		<-doneAll

		wantStart := []int{1, 2, 3}
		wantResults := []int{10, 20, 30}
		if order == pace.LIFO {
			wantStart = []int{1, 3, 2}
		}
		if !slices.Equal(gotStart, wantStart) {
			t.Fatalf("order=%v start order = %v, want %v", order, gotStart, wantStart)
		}
		mu.Lock()
		got := slices.Clone(results)
		mu.Unlock()
		slices.Sort(got)
		if !slices.Equal(got, wantResults) {
			t.Fatalf("order=%v sorted results = %v, want %v", order, got, wantResults)
		}
		q.Stop()
	}
}

func TestAsyncQueuerDropPolicies(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan int, 4)
	var mu sync.Mutex
	var results []int
	doneAll := make(chan struct{})

	q := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
		started <- in
		<-gate
		return in, nil
	}, pace.AsyncQueueOptions[int]{
		Concurrency: 1,
		MaxSize:     1,
		Drop:        pace.DropOldest,
		OnSuccess: func(out int) {
			mu.Lock()
			results = append(results, out)
			if len(results) == 2 {
				close(doneAll)
			}
			mu.Unlock()
		},
	})

	_, ok1 := q.Enqueue(1) // running
	if got := <-started; got != 1 {
		t.Fatalf("first started = %d, want 1", got)
	}
	h2, ok2 := q.Enqueue(2) // queued
	_, ok3 := q.Enqueue(3)  // evicts 2
	if !ok1 || !ok2 || !ok3 {
		t.Fatal("DropOldest should accept all enqueues")
	}
	if h2.Cancel() {
		t.Fatal("evicted task handle Cancel() should return false")
	}

	close(gate)
	gotStart := []int{1, <-started}
	<-doneAll
	if !slices.Equal(gotStart, []int{1, 3}) {
		t.Fatalf("DropOldest start order = %v, want [1 3]", gotStart)
	}
	mu.Lock()
	got := slices.Clone(results)
	mu.Unlock()
	slices.Sort(got)
	if !slices.Equal(got, []int{1, 3}) {
		t.Fatalf("DropOldest results = %v, want [1 3]", got)
	}
	q.Stop()

	// DropNewest
	gate2 := make(chan struct{})
	q2 := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
		<-gate2
		return in, nil
	}, pace.AsyncQueueOptions[int]{Concurrency: 1, MaxSize: 1, Drop: pace.DropNewest})
	_, a1 := q2.Enqueue(1)
	_, a2 := q2.Enqueue(2)
	_, a3 := q2.Enqueue(3)
	if !a1 || !a2 || a3 {
		t.Fatalf("DropNewest accept = (%v, %v, %v), want (true, true, false)", a1, a2, a3)
	}
	close(gate2)
	q2.Stop()
}

func TestAsyncQueuerDrawToMatchCancelOlderInFlight(t *testing.T) {
	started := make(chan int, 4)
	ctx1Done := make(chan struct{})
	allowFinish1 := make(chan struct{})
	var mu sync.Mutex
	var delivered []int
	doneFinal := make(chan struct{})

	q := pace.NewAsyncQueuer(func(ctx context.Context, in int) (int, error) {
		started <- in
		if in == 1 {
			<-ctx.Done()
			close(ctx1Done)
			<-allowFinish1
			// Even if task 1 returns a non-error value, stale seq must drop it.
			return 111, nil
		}
		return in * 10, nil
	}, pace.AsyncQueueOptions[int]{
		Concurrency: 1,
		MaxSize:     1,
		Drop:        pace.DropOldest,
		Stale:       pace.CancelOlderInFlight,
		OnSuccess: func(out int) {
			mu.Lock()
			delivered = append(delivered, out)
			if out == 30 {
				close(doneFinal)
			}
			mu.Unlock()
		},
		OnError: func(err error) {
			t.Errorf("unexpected OnError for superseded/valid task: %v", err)
		},
	})

	q.Enqueue(1)
	<-started
	q.Enqueue(2) // cancels 1, queued 2
	<-ctx1Done
	q.Enqueue(3) // evicts 2, queued 3
	close(allowFinish1)

	<-doneFinal
	mu.Lock()
	got := slices.Clone(delivered)
	mu.Unlock()
	if !slices.Equal(got, []int{30}) {
		t.Fatalf("delivered = %v, want [30]", got)
	}
	q.Stop()
}

func TestAsyncQueuerDiscardOlderResults(t *testing.T) {
	release1 := make(chan struct{})
	release2 := make(chan struct{})
	exited1 := make(chan struct{})
	var mu sync.Mutex
	var delivered []int
	done := make(chan struct{})

	q := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
		if in == 1 {
			defer close(exited1)
			<-release1
		} else {
			<-release2
		}
		return in, nil
	}, pace.AsyncQueueOptions[int]{
		Concurrency: 2,
		Stale:       pace.DiscardOlderResults,
		OnSuccess: func(out int) {
			mu.Lock()
			delivered = append(delivered, out)
			if out == 2 {
				close(done)
			}
			mu.Unlock()
		},
	})

	q.Enqueue(1)
	q.Enqueue(2)
	close(release2)
	<-done
	close(release1)
	<-exited1
	// Enqueue a sentinel to ensure task 1's post-completion path has already settled.
	settled3 := make(chan struct{})
	q3 := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) { return in, nil }, pace.AsyncQueueOptions[int]{
		OnSettled: func(int, error) { close(settled3) },
	})
	q3.Enqueue(0)
	<-settled3
	q3.Stop()
	mu.Lock()
	got := slices.Clone(delivered)
	mu.Unlock()
	if !slices.Equal(got, []int{2}) {
		t.Fatalf("delivered = %v, want [2]", got)
	}
	q.Stop()
}

func TestAsyncQueuerWaitSpacingAndPauseResume(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	started := make(chan int, 4)

	q := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
		started <- in
		return in, nil
	}, pace.AsyncQueueOptions[int]{
		Concurrency: 2,
		Wait:        50 * time.Millisecond,
		Clock:       clk,
	})

	q.Enqueue(1)
	q.Enqueue(2)
	q.Enqueue(3)

	if got := <-started; got != 1 {
		t.Fatalf("first started = %d, want 1", got)
	}
	select {
	case v := <-started:
		t.Fatalf("task %d started before Wait elapsed", v)
	default:
	}

	clk.Advance(50 * time.Millisecond)
	if got := <-started; got != 2 {
		t.Fatalf("second started = %d, want 2", got)
	}

	q.Pause()
	if !q.PeekStatus().Paused {
		t.Fatal("expected Paused=true")
	}
	clk.Advance(100 * time.Millisecond)
	select {
	case v := <-started:
		t.Fatalf("task %d started while paused", v)
	default:
	}

	q.Resume()
	if got := <-started; got != 3 {
		t.Fatalf("third started after Resume = %d, want 3", got)
	}
	q.Stop()
}

func TestAsyncQueuerErrorSettledAndCancelControls(t *testing.T) {
	wantErr := errors.New("boom")
	settled := make(chan error, 2)
	q := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
		return 0, wantErr
	}, pace.AsyncQueueOptions[int]{
		OnSettled: func(_ int, err error) { settled <- err },
	})

	h, ok := q.Enqueue(1)
	if !ok {
		t.Fatal("Enqueue failed")
	}
	if err := <-settled; !errors.Is(err, wantErr) {
		t.Fatalf("settled err = %v, want %v", err, wantErr)
	}
	if h.Cancel() {
		t.Fatal("Cancel after completion should return false")
	}

	q.Pause()
	h2, _ := q.Enqueue(2)
	q.Enqueue(3)
	if !h2.Cancel() {
		t.Fatal("Cancel queued task should return true")
	}
	if st := q.PeekStatus(); st.Pending != 1 {
		t.Fatalf("Pending = %d, want 1", st.Pending)
	}
	q.ClearPending()
	if st := q.PeekStatus(); st.Pending != 0 {
		t.Fatalf("Pending after ClearPending = %d, want 0", st.Pending)
	}

	q.Stop()
	q.Stop() // idempotent
	if _, ok := q.Enqueue(4); ok {
		t.Fatal("Enqueue after Stop should return false")
	}
}

func TestAsyncQueuerHeadlessStatusConcurrencyRace(t *testing.T) {
	q := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
		return in, nil
	}, pace.AsyncQueueOptions[int]{Concurrency: 2})
	defer q.Stop()

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("StatusSignal() without UIContext should panic")
			}
		}()
		q.StatusSignal()
	}()

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for i := range 50 {
				q.Enqueue(base*100 + i)
				_ = q.Status()
				_ = q.PeekStatus()
			}
		}(g)
	}
	wg.Wait()
}

func TestAsyncQueuerConcurrentWaitTimerNoLeak(t *testing.T) {
	clk := pace.NewManualClock(time.Unix(0, 0))
	q := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
		return in, nil
	}, pace.AsyncQueueOptions[int]{
		Concurrency: 1,
		Wait:        50 * time.Millisecond,
		Clock:       clk,
	})

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 40 {
				q.Enqueue(id*100 + i)
				if i%10 == 0 {
					q.Pause()
					q.Resume()
				}
			}
		}(g)
	}
	wg.Wait()
	q.Stop()
	if clk.Pending() != 0 {
		t.Fatalf("leaked %d wait timers after Stop()", clk.Pending())
	}

	// Verify CancelAll also leaves zero wait timers.
	q2 := pace.NewAsyncQueuer(func(_ context.Context, in int) (int, error) {
		return in, nil
	}, pace.AsyncQueueOptions[int]{
		Concurrency: 1,
		Wait:        50 * time.Millisecond,
		Clock:       clk,
	})
	q2.Enqueue(1)
	q2.Enqueue(2)
	q2.CancelAll()
	if clk.Pending() != 0 {
		t.Fatalf("leaked %d wait timers after CancelAll()", clk.Pending())
	}
	q2.Stop()
}

func TestAsyncQueuerTaskHandleReleasesInputOnCompleteCancelEvict(t *testing.T) {
	type payload struct{ data [1024]byte }

	// 1. Completed task while caller keeps TaskHandle alive.
	done1 := make(chan struct{})
	q1 := pace.NewAsyncQueuer(func(_ context.Context, p *payload) (int, error) {
		return len(p.data), nil
	}, pace.AsyncQueueOptions[int]{
		OnSuccess: func(int) { close(done1) },
	})
	var h1 pace.TaskHandle
	wp1 := func() weak.Pointer[payload] {
		p := &payload{}
		h1, _ = q1.Enqueue(p)
		return weak.Make(p)
	}()
	<-done1
	runtime.GC()
	runtime.GC()
	if wp1.Value() != nil {
		t.Fatal("TaskHandle retained payload after task completion")
	}
	runtime.KeepAlive(h1)
	q1.Stop()

	// 2. Cancelled queued and running tasks while caller keeps TaskHandles alive.
	started2 := make(chan struct{})
	q2 := pace.NewAsyncQueuer(func(ctx context.Context, p *payload) (int, error) {
		close(started2)
		<-ctx.Done()
		return 0, ctx.Err()
	}, pace.AsyncQueueOptions[int]{Concurrency: 1})
	var hRun, hQueued pace.TaskHandle
	wpRun := func() weak.Pointer[payload] {
		p := &payload{}
		hRun, _ = q2.Enqueue(p)
		return weak.Make(p)
	}()
	<-started2
	wpQueued := func() weak.Pointer[payload] {
		p := &payload{}
		hQueued, _ = q2.Enqueue(p)
		return weak.Make(p)
	}()
	if !hQueued.Cancel() {
		t.Fatal("hQueued.Cancel() = false, want true")
	}
	if !hRun.Cancel() {
		t.Fatal("hRun.Cancel() = false, want true")
	}
	runtime.GC()
	runtime.GC()
	if wpQueued.Value() != nil || wpRun.Value() != nil {
		t.Fatal("TaskHandle retained payload after Cancel")
	}
	runtime.KeepAlive(hRun)
	runtime.KeepAlive(hQueued)
	q2.Stop()

	// 3. Evicted via DropOldest while caller keeps evicted TaskHandle alive.
	gate3 := make(chan struct{})
	q3 := pace.NewAsyncQueuer(func(_ context.Context, p *payload) (int, error) {
		<-gate3
		return 1, nil
	}, pace.AsyncQueueOptions[int]{Concurrency: 1, MaxSize: 1, Drop: pace.DropOldest})
	q3.Enqueue(&payload{}) // running
	var hEvicted pace.TaskHandle
	wpEvicted := func() weak.Pointer[payload] {
		p := &payload{}
		hEvicted, _ = q3.Enqueue(p)
		return weak.Make(p)
	}()
	q3.Enqueue(&payload{}) // evicts hEvicted
	runtime.GC()
	runtime.GC()
	if wpEvicted.Value() != nil {
		t.Fatal("evicted TaskHandle retained payload after DropOldest")
	}
	runtime.KeepAlive(hEvicted)
	close(gate3)
	q3.Stop()
}

func TestAsyncQueuerPanicPropagatesWithoutSuccessCallback(t *testing.T) {
	if os.Getenv("GO_PACE_PANIC_PROBE") == "1" {
		q := pace.NewAsyncQueuer(func(_ context.Context, _ int) (string, error) {
			panic("worker_boom")
		}, pace.AsyncQueueOptions[string]{
			OnSuccess: func(string) { os.Stdout.WriteString("BAD_SUCCESS\n") },
			OnSettled: func(string, error) { os.Stdout.WriteString("BAD_SETTLED\n") },
		})
		q.Enqueue(1)
		select {}
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestAsyncQueuerPanicPropagatesWithoutSuccessCallback$")
	cmd.Env = append(os.Environ(), "GO_PACE_PANIC_PROBE=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected subprocess to crash with panic; output:\n%s", out)
	}
	s := string(out)
	if !strings.Contains(s, "worker_boom") {
		t.Fatalf("expected panic message in output, got:\n%s", s)
	}
	if strings.Contains(s, "BAD_SUCCESS") || strings.Contains(s, "BAD_SETTLED") {
		t.Fatalf("panic erroneously invoked success/settled callback:\n%s", s)
	}
}
