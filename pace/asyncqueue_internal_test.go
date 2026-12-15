package pace

import (
	"context"
	"runtime"
	"testing"
	"weak"
)

func TestAsyncQueuerPanicUnwindCleansUpAndSkipsCallbacks(t *testing.T) {
	type bigInput struct{ buf [1024]byte }
	var successCalls, errorCalls, settledCalls int

	q := NewAsyncQueuer(func(_ context.Context, in *bigInput) (string, error) {
		if in != nil {
			panic("task exploded")
		}
		return "ok", nil
	}, AsyncQueueOptions[string]{
		OnSuccess: func(string) { successCalls++ },
		OnError:   func(error) { errorCalls++ },
		OnSettled: func(string, error) { settledCalls++ },
	})

	var handle TaskHandle
	var wp weak.Pointer[bigInput]
	func() {
		payload := &bigInput{}
		wp = weak.Make(payload)

		ctx, cancel := context.WithCancel(context.Background())
		task := &asyncTask[*bigInput]{
			seq:    1,
			gen:    0,
			in:     payload,
			ctx:    ctx,
			cancel: cancel,
			state:  taskRunning,
		}
		handle = TaskHandle{cancel: func() bool { return q.cancelTask(task) }}

		q.mu.Lock()
		q.running = 1
		q.inFlight[1] = task
		st := startedTask[*bigInput]{task: task, in: task.in, ctx: task.ctx}
		task.in = nil
		task.ctx = nil
		q.mu.Unlock()

		var panicked any
		func() {
			defer func() { panicked = recover() }()
			q.runTask(st)
		}()
		if panicked != "task exploded" {
			t.Fatalf("panicked = %v, want task exploded", panicked)
		}
	}()

	runtime.GC()
	runtime.GC()
	if wp.Value() != nil {
		t.Fatal("TaskHandle retained bigInput after panicking runTask")
	}
	runtime.KeepAlive(handle)

	if st := q.PeekStatus(); st.Running != 0 {
		t.Fatalf("Running after panic = %d, want 0", st.Running)
	}
	if successCalls != 0 || errorCalls != 0 || settledCalls != 0 {
		t.Fatalf("callbacks invoked on panic: success=%d error=%d settled=%d", successCalls, errorCalls, settledCalls)
	}

	// Queue remains healthy for subsequent tasks.
	done := make(chan struct{})
	q.onSuccess = func(s string) {
		if s == "ok" {
			close(done)
		}
	}
	if _, ok := q.Enqueue(nil); !ok {
		t.Fatal("Enqueue after panic failed")
	}
	<-done
	q.Stop()
}
