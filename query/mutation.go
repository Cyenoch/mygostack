package query

import (
	"context"
	"errors"
	"log"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

// MutationPhase describes a single submission.
type MutationPhase uint8

const (
	MutationIdle MutationPhase = iota
	MutationPending
	MutationSuccess
	MutationError
)

// ErrMutationPending rejects overlapping writes on the same mutation.
var ErrMutationPending = errors.New("query: mutation already pending")

type mutationState[Out any] struct {
	phase MutationPhase
	data  Out
	err   error
}

type mutationRun[Out any] struct {
	done      chan<- mutationState[Out]
	committed atomic.Bool
	rollback  func()
}

// Mutation owns one submission at a time. Configure hooks and read signals
// on the UI thread. Only MutateAsync is called from a worker.
// Hook panics surface as ui.PanicError alongside any write error. After a
// successful write, a hook panic preserves the output and skips rollback.
type Mutation[In, Out any] struct {
	win       *ui.Context
	owner     context.Context
	fn        func(context.Context, In) (Out, error)
	active    *mutationRun[Out]
	onMutate  func(In) (func(), error)
	onSuccess func(Out, In)
	onError   func(error, In)
	onSettled func(Out, error, In)

	state   *ui.Signal[mutationState[Out]]
	phase   ui.Reader[MutationPhase]
	pending ui.Reader[bool]
	data    ui.Reader[Out]
	err     ui.Reader[error]
}

// UseMutation binds a worker function to the current Owner. Disposal cancels
// the request and rolls back any pending optimistic update on the UI thread.
func UseMutation[In, Out any](h Handle, fn func(context.Context, In) (Out, error)) *Mutation[In, Out] {
	c, _ := h.resolveHandle()
	win := ui.Current()
	owner, dispose := context.WithCancel(c.baseCtx)
	state := ui.NewSignalFunc(mutationState[Out]{}, nil)
	m := &Mutation[In, Out]{
		win: win, owner: owner, fn: fn, state: state,
		phase: ui.NewMemo(func() MutationPhase { return state.Get().phase }),
		data:  ui.NewMemoFunc(func() Out { return state.Get().data }, nil),
		err:   ui.NewMemoFunc(func() error { return state.Get().err }, func(a, b error) bool { return a == nil && b == nil }),
	}
	m.pending = ui.NewMemo(func() bool { return m.phase.Get() == MutationPending })
	ui.OnCleanup(func() {
		run := m.active
		rollback := run != nil && !run.committed.Load()
		dispose()
		if run != nil {
			m.release(run, mutationState[Out]{phase: MutationError, err: context.Canceled})
			if rollback {
				run.undoDisposed()
			}
		}
	})
	return m
}

// OnMutate prepares the optimistic update. An error skips the worker.
func (m *Mutation[In, Out]) OnMutate(fn func(In) (func(), error)) *Mutation[In, Out] {
	m.onMutate = fn
	return m
}

// OnSuccess runs after a successful write.
func (m *Mutation[In, Out]) OnSuccess(fn func(Out, In)) *Mutation[In, Out] {
	m.onSuccess = fn
	return m
}

// OnError runs after rollback.
func (m *Mutation[In, Out]) OnError(fn func(error, In)) *Mutation[In, Out] {
	m.onError = fn
	return m
}

// OnSettled runs after OnSuccess or OnError.
func (m *Mutation[In, Out]) OnSettled(fn func(Out, error, In)) *Mutation[In, Out] {
	m.onSettled = fn
	return m
}

// Phase tracks the submission lifecycle.
func (m *Mutation[In, Out]) Phase() ui.Reader[MutationPhase] { return m.phase }

// Pending tracks whether a submission is in progress.
func (m *Mutation[In, Out]) Pending() ui.Reader[bool] { return m.pending }

// IsPending reads Pending reactively.
func (m *Mutation[In, Out]) IsPending() bool { return m.pending.Get() }

// Data tracks the latest successful output, cleared on submission and reset.
func (m *Mutation[In, Out]) Data() ui.Reader[Out] { return m.data }

// Err tracks the latest failure.
func (m *Mutation[In, Out]) Err() ui.Reader[error] { return m.err }

// PeekErr reads the latest failure without subscribing.
func (m *Mutation[In, Out]) PeekErr() error { return m.state.Peek().err }

// Reset clears a settled result. Pending writes run to completion.
func (m *Mutation[In, Out]) Reset() {
	if m.active == nil && m.owner.Err() == nil {
		m.state.Set(mutationState[Out]{})
	}
}

// Mutate starts a submission from a UI handler. Repeat clicks while pending are ignored.
func (m *Mutation[In, Out]) Mutate(in In) {
	m.start(m.owner, in, nil)
}

// MutateAsync blocks a background caller until the UI settles the result or
// the context ends. Concurrent calls return ErrMutationPending. Canceling
// the wait does not undo a write that the worker reports as successful.
func (m *Mutation[In, Out]) MutateAsync(ctx context.Context, in In) (Out, error) {
	done := make(chan mutationState[Out], 1)
	m.win.Post(func() { m.start(ctx, in, done) })
	var zero Out
	select {
	case result := <-done:
		return result.data, result.err
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-m.owner.Done():
		return zero, m.owner.Err()
	}
}

// Each callback has its own boundary so a panic cannot skip later hooks.
func invokeHook(fn func()) (err error) {
	defer catchPanic(&err)
	fn()
	return nil
}

func (r *mutationRun[Out]) undo() error {
	rollback := r.rollback
	r.rollback = nil
	if rollback == nil {
		return nil
	}
	return invokeHook(rollback)
}

func (r *mutationRun[Out]) undoDisposed() {
	if err := r.undo(); err != nil {
		log.Printf("query: rollback panicked during disposal: %s", err.(*ui.PanicError).Stack)
	}
}

func (m *Mutation[In, Out]) release(run *mutationRun[Out], result mutationState[Out]) {
	m.active = nil
	if run.done != nil {
		run.done <- result
		close(run.done)
	}
}

func (m *Mutation[In, Out]) start(parent context.Context, in In, done chan<- mutationState[Out]) {
	if m.owner.Err() != nil || parent.Err() != nil {
		return
	}
	if m.active != nil {
		if done != nil {
			done <- mutationState[Out]{phase: MutationError, err: ErrMutationPending}
			close(done)
		}
		return
	}
	run := &mutationRun[Out]{done: done}
	m.active = run
	m.state.Set(mutationState[Out]{phase: MutationPending})
	if m.owner.Err() != nil {
		return
	}
	if m.onMutate != nil {
		var err error
		if p := invokeHook(func() { run.rollback, err = m.onMutate(in) }); p != nil {
			err = p
		}
		if m.owner.Err() != nil {
			run.undoDisposed()
			return
		}
		if err != nil {
			var zero Out
			m.finish(run, in, zero, err)
			return
		}
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(m.owner, cancel)
	go func() {
		defer stop()
		defer cancel()
		out, err := func() (out Out, err error) {
			defer catchPanic(&err)
			if err := m.owner.Err(); err != nil {
				return out, err
			}
			if err := ctx.Err(); err != nil {
				return out, err
			}
			return m.fn(ctx, in)
		}()
		run.committed.Store(err == nil)
		m.win.Post(func() { m.finish(run, in, out, err) })
	}()
}

func (m *Mutation[In, Out]) finish(run *mutationRun[Out], in In, out Out, writeErr error) {
	if m.active != run || m.owner.Err() != nil {
		return
	}
	result := mutationState[Out]{phase: MutationSuccess, data: out, err: writeErr}
	record := func(err error) {
		if err != nil {
			result.err = errors.Join(result.err, err)
		}
	}
	if writeErr != nil {
		var zero Out
		result.data = zero
		record(run.undo())
		if m.owner.Err() == nil && m.onError != nil {
			record(invokeHook(func() { m.onError(writeErr, in) }))
		}
	} else if m.onSuccess != nil {
		record(invokeHook(func() { m.onSuccess(out, in) }))
	}
	if m.owner.Err() == nil && m.onSettled != nil {
		record(invokeHook(func() { m.onSettled(out, writeErr, in) }))
	}
	if m.active != run || m.owner.Err() != nil {
		return
	}
	if result.err != nil {
		result.phase = MutationError
	}
	m.release(run, result)
	m.state.Set(result)
}
