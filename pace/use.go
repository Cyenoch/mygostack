package pace

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
)

// UseDebouncer creates a Debouncer bound to the current MyGo reactive owner.
// When opts.Clock is nil, it uses ContextClock(ui.Current()), and cancels any
// pending timer automatically via ui.OnCleanup when the owner is disposed.
func UseDebouncer[T any](fn func(T), opts DebounceOptions) *Debouncer[T] {
	c := ui.Current()
	if opts.Clock == nil {
		opts.Clock = ContextClock(c)
	}
	d := NewDebouncer(fn, opts)
	ui.OnCleanup(func() { d.Cancel() })
	return d
}

// UseDebouncedValue returns a reactive reader that mirrors src after wait has
// elapsed without further changes. It initializes from src.Peek() and watches
// src via ui.Watch so Tester reports zero Untracked, OwnedWrites, or StaticEffects.
// It panics if src is nil.
func UseDebouncedValue[T comparable](src ui.Reader[T], wait time.Duration, opts ...DebounceOptions) ui.Reader[T] {
	if src == nil {
		panic("pace.UseDebouncedValue: nil source reader")
	}
	if len(opts) > 1 {
		panic("pace.UseDebouncedValue: expected at most one DebounceOptions")
	}
	var o DebounceOptions
	if len(opts) == 1 {
		o = opts[0]
	}
	if wait != 0 || o.Wait == 0 {
		o.Wait = wait
	}

	out := ui.NewSignal(src.Peek())
	d := UseDebouncer(func(v T) { out.Set(v) }, o)
	first := true
	ui.Watch(src.Get, func(cur, _ T) {
		if first {
			first = false
			return
		}
		d.Trigger(cur)
	})
	return out
}

// UseDebouncedValueFunc returns a reactive reader that mirrors src() after wait
// using equal to compare values (for non-comparable types such as slices or maps).
// It panics if src is nil.
func UseDebouncedValueFunc[T any](src func() T, equal func(a, b T) bool, wait time.Duration, opts ...DebounceOptions) ui.Reader[T] {
	if src == nil {
		panic("pace.UseDebouncedValueFunc: nil source function")
	}
	if len(opts) > 1 {
		panic("pace.UseDebouncedValueFunc: expected at most one DebounceOptions")
	}
	var o DebounceOptions
	if len(opts) == 1 {
		o = opts[0]
	}
	if wait != 0 || o.Wait == 0 {
		o.Wait = wait
	}

	out := ui.NewSignalFunc(ui.Untrack(src), equal)
	d := UseDebouncer(func(v T) { out.Set(v) }, o)
	first := true
	ui.WatchFunc(src, func(cur, _ T) {
		if first {
			first = false
			return
		}
		d.Trigger(cur)
	}, equal)
	return out
}

// UseThrottler creates a Throttler bound to the current MyGo reactive owner.
// When opts.Clock is nil, it uses ContextClock(ui.Current()), and cancels any
// active cooldown timer on owner disposal.
func UseThrottler[T any](fn func(T), opts ThrottleOptions) *Throttler[T] {
	c := ui.Current()
	if opts.Clock == nil {
		opts.Clock = ContextClock(c)
	}
	t := NewThrottler(fn, opts)
	ui.OnCleanup(func() { t.Cancel() })
	return t
}

// UseThrottledValue returns a reactive reader that mirrors src at most once per
// interval. It initializes from src.Peek() and watches src via ui.Watch.
// It panics if src is nil.
func UseThrottledValue[T comparable](src ui.Reader[T], interval time.Duration, opts ...ThrottleOptions) ui.Reader[T] {
	if src == nil {
		panic("pace.UseThrottledValue: nil source reader")
	}
	if len(opts) > 1 {
		panic("pace.UseThrottledValue: expected at most one ThrottleOptions")
	}
	var o ThrottleOptions
	if len(opts) == 1 {
		o = opts[0]
	}
	if interval != 0 || o.Interval == 0 {
		o.Interval = interval
	}

	out := ui.NewSignal(src.Peek())
	t := UseThrottler(func(v T) { out.Set(v) }, o)
	first := true
	ui.Watch(src.Get, func(cur, _ T) {
		if first {
			first = false
			return
		}
		t.Trigger(cur)
	})
	return out
}

// UseAsyncQueuer creates an AsyncQueuer bound to the current MyGo reactive owner.
// When opts.UIContext is nil, it captures ui.Current(); when opts.Clock is nil,
// it uses ContextClock(opts.UIContext); and it calls Stop() on owner disposal.
func UseAsyncQueuer[In, Out any](fn func(context.Context, In) (Out, error), opts AsyncQueueOptions[Out]) *AsyncQueuer[In, Out] {
	c := ui.Current()
	if opts.UIContext == nil {
		opts.UIContext = c
	}
	if opts.Clock == nil {
		opts.Clock = ContextClock(opts.UIContext)
	}
	q := NewAsyncQueuer(fn, opts)
	ui.OnCleanup(q.Stop)
	return q
}

// UseBatcher creates a Batcher bound to the current MyGo reactive owner.
// When opts.Clock is nil, it uses ContextClock(ui.Current()). On owner disposal,
// it flushes buffered items if opts.FlushOnCleanup is true, or cancels otherwise.
func UseBatcher[T any](fn func([]T), opts BatchOptions) *Batcher[T] {
	c := ui.Current()
	if opts.Clock == nil {
		opts.Clock = ContextClock(c)
	}
	b := NewBatcher(fn, opts)
	ui.OnCleanup(func() {
		if opts.FlushOnCleanup {
			b.Flush()
		} else {
			b.Cancel()
		}
	})
	return b
}
