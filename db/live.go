package db

import (
	"context"
	"errors"

	"github.com/egoist/mygo/ui"
)

// LiveState describes the current read, including an invalidation during a read.
type LiveState uint8

const (
	Idle LiveState = iota
	Running
	RunningDirty
	Paused
	Closed
)

// Result keeps the last successful value for this key across read failures.
type Result[T any] struct {
	Value T
	State LiveState
	Err   error
}

type overlay[T any] struct {
	value     T
	committed bool
}

// Live is a UI-thread reader. Get tracks dependencies and Peek reads once.
type Live[T any] struct {
	signal   *ui.Signal[Result[T]]
	base     Result[T]
	patch    *overlay[T]
	start    func()
	hasValue bool
	valueVer uint64
}

func (l *Live[T]) Get() Result[T]  { return l.signal.Get() }
func (l *Live[T]) Peek() Result[T] { return l.signal.Peek() }

// Async bridges l into a native *ui.Async[T] via ui.NewAsyncSource for ui.Loading,
// ui.Errored, ui.IsPending, and ui.Refresh. Must be called inside a component.
// Each call returns an owner-scoped *ui.Async[T]; already-loaded results resolve
// synchronously before the first read for zero Loading flash.
func (l *Live[T]) Async() *ui.Async[T] {
	a, src := ui.NewAsyncSource[T]()
	src.OnRetry(l.Refresh)

	var (
		resolved    bool
		resolvedVer uint64
		pending     bool
		errored     bool
	)
	resolveIfChanged := func(cur Result[T]) {
		if l.hasValue && (!resolved || l.valueVer != resolvedVer) {
			src.Resolve(cur.Value)
			resolved = true
			resolvedVer = l.valueVer
			errored = false
			pending = false
		}
	}
	sync := func(cur Result[T]) {
		if cur.State == Closed {
			return
		}
		if cur.Err != nil && (cur.State == Idle || cur.State == Paused) {
			resolveIfChanged(cur)
			src.Reject(cur.Err)
			errored = true
			pending = false
			return
		}
		if cur.State == Running || cur.State == RunningDirty {
			resolveIfChanged(cur)
			src.SetPending()
			errored = false
			pending = resolved
			return
		}
		if l.hasValue && (!resolved || errored || l.valueVer != resolvedVer || pending) {
			src.Resolve(cur.Value)
			resolved = true
			resolvedVer = l.valueVer
			errored = false
			pending = false
		}
	}

	sync(l.signal.Peek())
	first := true
	ui.WatchFunc(l.signal.Get, func(cur, _ Result[T]) {
		if first {
			first = false
			return
		}
		sync(cur)
	}, nil)
	return a
}

// Refresh requests an authoritative read or queues one behind a running read.
func (l *Live[T]) Refresh() {
	switch l.base.State {
	case Idle:
		l.start()
	case Running:
		l.show(RunningDirty)
	case RunningDirty, Paused, Closed:
		return
	}
}

func (l *Live[T]) show(state LiveState) {
	l.base.State = state
	r := l.base
	if l.patch != nil {
		r.Value = l.patch.value
	}
	l.signal.Set(r)
}

// Optimistic computes a display value once from the current base. Call finish
// on the UI thread with the write error. Failure reveals the latest base.
// Success keeps the display value until a fresh read succeeds.
func (l *Live[T]) Optimistic(apply func(T) T) (finish func(error), err error) {
	if l.patch != nil || l.base.State == Paused || l.base.State == Closed {
		return nil, errors.New("db: live query inactive or write pending")
	}
	p := &overlay[T]{value: apply(l.base.Value)}
	l.patch = p
	l.valueVer++
	l.show(l.base.State)
	return func(err error) {
		if l.patch != p || p.committed {
			return
		}
		if err != nil {
			l.patch = nil
			l.valueVer++
			l.show(l.base.State)
			return
		}
		p.committed = true
		l.Refresh()
	}, nil
}

// LiveOptions configures a live query on the current window.
type LiveOptions struct {
	Active    ui.Reader[bool] // Nil keeps the query active.
	UIContext *ui.Context     // Defaults to ui.Current() and must match it.
}

// UseLive follows a reactive key and an optional route activity reader. Run
// executes on a goroutine and must only use immutable inputs. The dependency
// must cover every write that can affect the result, including missing rows.
func UseLive[K comparable, T any](hub *Hub, key func() K, dep func(K) Dependency, run func(context.Context, K) (T, error), opts ...LiveOptions) *Live[T] {
	if len(opts) > 1 {
		panic("db: UseLive accepts at most one LiveOptions")
	}
	win := ui.Current()
	var active ui.Reader[bool]
	if len(opts) == 1 {
		if c := opts[0].UIContext; c != nil && c != win {
			panic("db: UseLive UIContext must match the current window")
		}
		active = opts[0].Active
	}
	type selection struct {
		key    K
		active bool
	}
	selected := ui.NewMemo(func() selection { return selection{key(), active == nil || active.Get()} })
	l := &Live[T]{signal: ui.NewSignalFunc(Result[T]{}, nil).OwnedWrite()}
	var detach func()
	ui.Watch(selected.Get, func(sel, prev selection) {
		if detach != nil {
			detach()
			detach = nil
		}
		if sel.key != prev.key {
			l.base = Result[T]{}
			l.patch = nil
			l.hasValue = false
			l.valueVer++
		}
		if !sel.active {
			l.show(Paused)
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		sub := new(subscription)
		var version uint64
		l.start = func() {
			version = sub.version.Load()
			l.show(Running)
			go func() {
				v, err := run(ctx, sel.key)
				win.Post(func() {
					if ctx.Err() != nil || selected.Peek() != sel {
						return
					}
					if l.base.State == RunningDirty || version != sub.version.Load() {
						l.start()
						return
					}
					if err == nil {
						l.base.Value = v
						l.hasValue = true
						l.valueVer++
						if l.patch != nil && l.patch.committed {
							l.patch = nil
						}
					}
					l.base.Err = err
					l.show(Idle)
				})
			}()
		}
		sub.notify = func() {
			win.Post(func() {
				if ctx.Err() == nil && selected.Peek() == sel && sub.version.Load() != version {
					l.Refresh()
				}
			})
		}
		stop := hub.subscribe(dep(sel.key), sub)
		detach = func() { cancel(); stop() }
		l.start()
	})
	ui.OnCleanup(func() {
		if detach != nil {
			detach()
		}
		l.patch = nil
		l.start = nil
		l.show(Closed)
	})
	return l
}
