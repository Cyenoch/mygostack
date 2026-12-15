package db

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

func (s *Store) bind(key string, f format, l *listener) (*entry, *record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		panic("db: bind after close")
	}
	e := s.entries[key]
	if e == nil {
		e = &entry{store: s, key: key, format: f, listeners: make(map[*listener]struct{})}
		s.entries[key] = e
	} else if e.format.schema != f.schema {
		panic("db: conflicting schemas for " + key)
	}
	if e.stop == nil {
		stop, err := s.backend.Watch(key, e.changed)
		if err != nil {
			e.mu.Lock()
			e.transition(Blocked, fmt.Errorf("watch: %w", err))
			e.mu.Unlock()
		} else {
			e.stop = stop
			e.changed()
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.listeners[l] = struct{}{}
	return e, e.current
}
func (e *entry) unbind(l *listener) {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	e.mu.Lock()
	delete(e.listeners, l)
	last := len(e.listeners) == 0
	e.mu.Unlock()
	if last && e.stop != nil {
		e.stop()
		e.stop = nil
	}
}

// Persist binds a preference to the current view. The signal initially holds
// the cached snapshot or fallback. Local edits during loading take precedence
// over incoming values after validation. Dispose the view before Store.Close.
func Persist[T any](store *Store, key string, fallback T, opts ...Option[T]) *ui.Signal[T] {
	o := configure(opts)
	win := ui.Current()
	value := func(r *record) T {
		if r == nil || r.Schema == 0 {
			return fallback
		}
		v, err := o.decode(r.Payload)
		if err != nil {
			panic(fmt.Errorf("db: inconsistent codec for %q: %w", key, err))
		}
		return v
	}
	var e *entry
	var signal *ui.Signal[T]
	var baseline T
	var closed bool
	l := &listener{post: func(r *record) {
		win.Post(func() {
			if closed || !o.equal(signal.Peek(), baseline) {
				return
			}
			e.mu.Lock()
			valid := e.current == r && e.next == nil
			e.mu.Unlock()
			if !valid {
				return
			}
			baseline = value(r)
			signal.Set(baseline)
		})
	}}
	e, initial := store.bind(key, o.format, l)
	baseline = value(initial)
	signal = ui.NewSignalFunc(baseline, o.equal)
	var cancel func()
	var deadline time.Time
	var last *pending
	capture := func(v T) {
		if o.equal(v, baseline) {
			return
		}
		baseline = v
		if cancel != nil {
			cancel()
		}
		data, err := o.encode(v)
		last = &pending{payload: data, err: err}
		e.queue(last, o.delay <= 0)
		if o.delay > 0 && !closed {
			p := last
			now := win.Now()
			if deadline.IsZero() {
				deadline = now.Add(4 * o.delay)
			}
			cancel = win.After(min(o.delay, deadline.Sub(now)), func() {
				deadline = time.Time{}
				e.submit(p)
			})
		}
	}
	first := true
	ui.WatchFunc(signal.Get, func(v, _ T) {
		if first {
			first = false
			return
		}
		capture(v)
	}, o.equal)
	ui.OnCleanup(func() {
		closed = true
		if cancel != nil {
			cancel()
		}
		capture(signal.Peek())
		e.submit(last)
		e.unbind(l)
	})
	return signal
}
