package db

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

type listener struct {
	win     *ui.Context
	applied *record
	apply   func(*record)
}

func (l *listener) post(r *record) {
	l.win.Post(func() { l.apply(r) })
}

// entryFor returns an idle placeholder until Persist supplies a codec.
// The caller holds s.mu.
func (s *Store) entryFor(key string) *entry {
	e := s.entries[key]
	if e == nil {
		e = &entry{store: s, key: key}
		s.entries[key] = e
	}
	return e
}

func (s *Store) bind(key string, f format, l *listener) (*entry, *record) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		panic("db: bind after close")
	}
	e := s.entryFor(key)
	if e.format.schema == 0 {
		e.format = f
		e.listeners = make(map[*listener]struct{})
	} else if e.format.schema != f.schema {
		s.mu.Unlock()
		panic("db: conflicting schemas for " + key)
	}
	var watchErr error
	watch := e.stop == nil
	if watch {
		e.stop, watchErr = s.backend.Watch(key, e.changed)
	}
	e.mu.Lock()
	s.mu.Unlock()
	defer e.unlockAndPost()
	if watchErr != nil {
		e.transition(Blocked, fmt.Errorf("watch: %w", watchErr))
	} else if watch {
		e.invalidate()
	}
	e.listeners[l] = struct{}{}
	return e, e.current
}

type statusReader struct {
	entry   *entry
	signal  *ui.Signal[Status]
	version uint64
}

func (r *statusReader) Get() Status  { return r.current(r.signal.Get()) }
func (r *statusReader) Peek() Status { return r.current(r.signal.Peek()) }

// A child can remount and read its parent's signal before the next UI post.
func (r *statusReader) current(status Status) Status {
	if e := r.entry; e != nil && status.State == Ready {
		e.mu.Lock()
		if r.version != e.version {
			status.State = Loading
		}
		e.mu.Unlock()
	}
	return status
}

// UseStatus observes the key on the current view's UI thread until disposal.
// It starts no I/O. Unknown keys stay Loading until Persist binds them.
// When the last Persist binding leaves, Ready becomes Loading until revalidation.
// Newer snapshots may supersede intermediate states before UI delivery.
// A nil store always reports Loading. Use Store.Status outside a view.
func UseStatus(store *Store, key string) ui.Reader[Status] {
	if store == nil {
		return ui.NewSignalFunc(Status{State: Loading}, nil)
	}
	win := ui.Current()
	store.mu.Lock()
	if store.closed {
		store.mu.Unlock()
		return ui.NewSignalFunc(store.Status(key), nil)
	}
	e := store.entryFor(key)
	e.mu.Lock()
	store.mu.Unlock()
	initial, version, r := e.observedStatus(), e.version, e.current
	// The worker may have finished between Persist and UseStatus, while
	// this window still has the corresponding value update queued.
	var pending []*listener
	if initial.State == Ready {
		for value := range e.listeners {
			if value.win == win && value.applied != r {
				pending = append(pending, value)
			}
		}
	}
	start := initial
	if len(pending) != 0 {
		start = Status{State: Loading}
	}
	// Revalidation can restore the same revision after a synchronous Loading read.
	reader := &statusReader{entry: e, signal: ui.NewSignalFunc(start, nil), version: version}
	l := &statusListener{post: func(status Status, version uint64) {
		win.Post(func() {
			if reader.entry == nil {
				return
			}
			e.mu.Lock()
			current := e.version == version
			e.mu.Unlock()
			if current {
				reader.version = version
				reader.signal.Set(status)
			}
		})
	}}
	if e.observers == nil {
		e.observers = make(map[*statusListener]struct{})
	}
	e.observers[l] = struct{}{}
	e.mu.Unlock()
	if len(pending) != 0 {
		for _, value := range pending {
			value.post(r)
		}
		l.post(initial, version)
	}
	ui.OnCleanup(func() {
		reader.entry = nil
		store.mu.Lock()
		e.mu.Lock()
		delete(e.observers, l)
		if len(e.observers) == 0 && e.format.schema == 0 {
			delete(store.entries, key)
		}
		e.mu.Unlock()
		store.mu.Unlock()
	})
	return reader
}

func (e *entry) unbind(l *listener) {
	e.store.mu.Lock()
	e.mu.Lock()
	delete(e.listeners, l)
	var stop func()
	if len(e.listeners) == 0 {
		stop = e.stop
		e.stop = nil
		if e.status.State == Ready {
			e.publishStatus()
		}
	}
	e.store.mu.Unlock()
	e.unlockAndPost()
	if stop != nil {
		stop()
	}
}

// Persist binds a preference to the current view. The signal initially holds
// the cached snapshot or fallback. Local edits during loading take precedence
// over incoming values after validation. Dispose the view before Store.Close.
func Persist[T any](store *Store, key string, fallback T, opts ...Option) *ui.Signal[T] {
	return Preference[T]{}.Persist(store, key, fallback, opts...)
}

// Persist binds the preference using its codec and equality function.
func (p Preference[T]) Persist(store *Store, key string, fallback T, opts ...Option) *ui.Signal[T] {
	p = p.withDefaults()
	o := persistConfig{format: format{schema: 1}}
	for _, apply := range opts {
		apply(&o)
	}
	o.validate = func(data []byte) error { _, err := p.decode(data); return err }
	win := ui.Current()
	value := func(r *record) T {
		if r == nil || r.Schema == 0 {
			return fallback
		}
		v, err := p.decode(r.Payload)
		if err != nil {
			panic(fmt.Errorf("db: inconsistent codec for %q: %w", key, err))
		}
		return v
	}
	var e *entry
	var signal *ui.Signal[T]
	var baseline T
	var closed bool
	l := &listener{win: win}
	l.apply = func(r *record) {
		if closed || l.applied == r || !p.equal(signal.Peek(), baseline) {
			return
		}
		e.mu.Lock()
		valid := e.current == r && e.next == nil
		e.mu.Unlock()
		if !valid {
			return
		}
		l.applied = r
		baseline = value(r)
		signal.Set(baseline)
	}
	e, initial := store.bind(key, o.format, l)
	l.applied = initial
	baseline = value(initial)
	signal = ui.NewSignalFunc(baseline, p.equal)
	var cancel func()
	var deadline time.Time
	var last *pending
	capture := func(v T) {
		if p.equal(v, baseline) {
			return
		}
		baseline = v
		if cancel != nil {
			cancel()
		}
		data, err := p.encode(v)
		last = &pending{payload: data, err: err}
		e.queue(last, o.delay <= 0)
		if o.delay > 0 && !closed {
			write := last
			now := win.Now()
			if deadline.IsZero() {
				deadline = now.Add(4 * o.delay)
			}
			cancel = win.After(min(o.delay, deadline.Sub(now)), func() {
				deadline = time.Time{}
				e.submit(write)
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
	}, p.equal)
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
