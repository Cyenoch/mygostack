package db

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
)

// Backend stores opaque records. A missing key loads as (nil, nil). Load returns
// owned bytes. Watch reports invalidations and returns a cleanup function.
// Methods must be concurrency-safe. A watch callback may run during Save.
type Backend interface {
	Load(context.Context, string) ([]byte, error)
	Save(context.Context, string, []byte) error
	Delete(context.Context, string) error
	Watch(key string, changed func()) (stop func(), err error)
}

// State is the persistence phase for one key.
type State uint8

const (
	Loading State = iota
	Ready
	Dirty
	Saving
	Failed
	Blocked
)

// Status is a point-in-time snapshot. Revision is the last stored revision.
type Status struct {
	State    State
	Revision uint64
	Err      error
}

// Store shares snapshots and serializes writes per key within one Store.
// Load and Save are separate operations, even with a shared memory backend.
// Concurrent stores may both pass the precondition check. Only observed
// conflicts are reported. Use one Store per writer group or a transactional
// backend with atomic conditional writes when lost updates are unacceptable.
type Store struct {
	backend Backend
	writer  string
	mu      sync.Mutex
	entries map[string]*entry
	closed  bool
}

func NewStore(backend Backend) *Store {
	return &Store{backend: backend, writer: rand.Text(), entries: make(map[string]*entry)}
}

type pending struct {
	payload []byte
	err     error
	due     bool
}

type statusListener struct{ post func(Status, uint64) }

type entry struct {
	store      *Store
	key        string
	format     format
	mu         sync.Mutex
	status     Status
	current    *record // Identity guards queued UI posts. Nil means the initial read is pending.
	raw        []byte
	next       *pending
	reload     bool
	done       chan struct{}
	delivering chan struct{}
	listeners  map[*listener]struct{}
	observers  map[*statusListener]struct{}
	version    uint64
	posts      []func()
	stop       func()
}

// Status returns Loading for keys that have never been bound.
func (s *Store) Status(key string) Status {
	s.mu.Lock()
	e := s.entries[key]
	s.mu.Unlock()
	if e == nil {
		return Status{State: Loading}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status
}

func transition(from, to State) State {
	switch from {
	case Loading, Dirty, Failed:
		return to
	case Ready:
		if to != Saving {
			return to
		}
	case Saving:
		if to != Loading {
			return to
		}
	case Blocked:
		if to == Loading || to == Blocked {
			return to
		}
	}
	panic("db: invalid persistence transition")
}

func (e *entry) transition(state State, err error) {
	if err != nil {
		err = fmt.Errorf("db: key %q: %w", e.key, err)
	}
	e.status = Status{transition(e.status.State, state), e.status.Revision, err}
	e.publishStatus()
}

// A completed read can update the cache after the last watch has stopped.
// Only a bound key can report that cache as current to live observers.
func (e *entry) observedStatus() Status {
	status := e.status
	if status.State == Ready && len(e.listeners) == 0 {
		status.State = Loading
	}
	return status
}

func (e *entry) publishStatus() {
	if len(e.observers) != 0 {
		e.version++
		status, version := e.observedStatus(), e.version
		for l := range e.observers {
			e.posts = append(e.posts, func() { l.post(status, version) })
		}
	}
}

// Capture recipients under the entry lock, then post in value-before-status order.
func (e *entry) unlockAndPost() {
	posts := e.posts
	e.posts = nil
	e.mu.Unlock()
	for _, post := range posts {
		post()
	}
}

// All worker decisions and snapshot changes run under the entry lock. The
// worker drops it for I/O, so edits can replace the tail of a running write.
func (e *entry) start() {
	if e.done != nil || e.status.State == Blocked {
		return
	}
	e.done = make(chan struct{})
	go e.drain(context.Background())
}
func (e *entry) drain(ctx context.Context) {
	e.mu.Lock()
	// A new edit can start the next worker as the previous worker posts.
	// Keep the value and status posts ordered across that handoff.
	if previous := e.delivering; previous != nil {
		e.mu.Unlock()
		<-previous
		e.mu.Lock()
	}
	defer func() {
		if len(e.posts) > 0 {
			e.delivering, e.done = e.done, nil
			e.unlockAndPost()
			e.mu.Lock()
			close(e.delivering)
			e.delivering = nil
		} else {
			close(e.done)
			e.done = nil
		}
		e.mu.Unlock()
	}()
	for {
		switch {
		case e.reload:
			e.reload = false
			if !e.load(ctx) {
				return
			}
		case e.next == nil:
			e.transition(Ready, nil)
			return
		case e.next.err != nil:
			e.transition(Failed, e.next.err)
			return
		case !e.next.due:
			e.transition(Dirty, nil)
			return
		default:
			if !e.save(e.next) {
				return
			}
		}
	}
}
func (e *entry) load(ctx context.Context) bool {
	e.unlockAndPost()
	data, err := e.store.backend.Load(ctx, e.key)
	e.mu.Lock()
	if err != nil {
		e.reload = true
		e.transition(Failed, err)
		return false
	}
	if e.current != nil && sameRecord(e.raw, data) {
		return true
	}
	e.mu.Unlock()
	r, migrated, err := e.format.read(data)
	e.mu.Lock()
	if err != nil {
		e.raw = data
		e.transition(Blocked, err)
		return false
	}
	if e.current != nil && e.next != nil {
		e.raw = data
		e.transition(Blocked, ErrConflict)
		return false
	}
	// Two stores can race between Load and Save. If another writer replaced
	// our revision, follow the stored value and surface the lost write.
	prev := e.current
	e.accept(data, r)
	if prev != nil && prev.Writer == e.store.writer && r.Writer != prev.Writer && r.Revision == prev.Revision {
		e.transition(Failed, ErrConflict)
		return false
	}
	if migrated && e.next == nil {
		e.next = &pending{payload: r.Payload, due: true}
		e.transition(Dirty, nil)
	}
	return true
}

// A missing record differs from a truncated, zero-byte record.
func sameRecord(a, b []byte) bool {
	return (a == nil) == (b == nil) && bytes.Equal(a, b)
}

func (e *entry) accept(raw []byte, r record) {
	e.raw = raw
	e.current = &r
	e.status.Revision = r.Revision
	if e.next == nil {
		for l := range e.listeners {
			e.posts = append(e.posts, func() { l.post(&r) })
		}
	}
}
func (e *entry) save(p *pending) bool {
	if e.status.Revision == ^uint64(0) {
		e.transition(Blocked, errors.New("revision exhausted"))
		return false
	}
	e.transition(Saving, nil)
	r := record{Schema: e.format.schema, Revision: e.status.Revision + 1, Writer: e.store.writer, Payload: p.payload}
	e.unlockAndPost()
	data, err := r.encode()
	if err == nil {
		err = e.format.validate(r.Payload)
	}
	ctx := context.Background()
	var before []byte
	if err == nil {
		before, err = e.store.backend.Load(ctx, e.key)
		if err == nil {
			if !sameRecord(before, e.raw) {
				err = ErrConflict
			} else {
				err = e.store.backend.Save(ctx, e.key, data)
			}
		}
	}
	e.mu.Lock()
	if errors.Is(err, ErrConflict) {
		e.raw = before
		e.transition(Blocked, ErrConflict)
		return false
	}
	if err != nil {
		if e.next != p {
			return true
		}
		e.transition(Failed, err)
		return false
	}
	if e.next == p {
		e.next = nil
	}
	e.accept(data, r)
	return true
}

func (e *entry) changed() {
	e.mu.Lock()
	defer e.unlockAndPost()
	e.invalidate()
}

// Revoke queued Ready snapshots before the worker can begin revalidation.
func (e *entry) invalidate() {
	if e.status.State == Ready {
		e.transition(Loading, nil)
	}
	e.reload = true
	e.start()
}
func (e *entry) queue(p *pending, immediate bool) {
	e.mu.Lock()
	defer e.unlockAndPost()
	if e.status.State == Blocked {
		return
	}
	// An expired timer may have woken the worker before it took the lock.
	if e.next != nil && e.next.due && e.status.State != Saving {
		immediate = true
	}
	e.next = p
	if e.status.State != Loading && e.status.State != Saving {
		e.transition(Dirty, nil)
	}
	if immediate || p.err != nil {
		p.due = true
		e.start()
	}
}
func (e *entry) submit(p *pending) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p != nil && p == e.next {
		p.due = true
		e.start()
	}
}

// Flush bypasses debounce and retries pending I/O. Cancellation stops waiting,
// leaving the store responsible for writes already handed to it.
func (s *Store) Flush(ctx context.Context) error {
	s.mu.Lock()
	entries := make([]*entry, 0, len(s.entries))
	for _, e := range s.entries {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	var errs []error
	for _, e := range entries {
		e.mu.Lock()
		if e.next != nil {
			e.next.due = true
		}
		if e.next != nil || e.reload {
			e.start()
		}
		done := e.done
		if done == nil {
			done = e.delivering
		}
		e.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := s.Status(e.key).Err; err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Close stops watching and flushes. Dispose all bound views before closing.
func (s *Store) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	for _, e := range s.entries {
		if e.stop != nil {
			e.stop()
			e.stop = nil
		}
	}
	s.mu.Unlock()
	return s.Flush(ctx)
}

// Reset deletes a blocked record and discards conflicting edits. It rereads
// the key before returning, including any replacement made during deletion.
func (s *Store) Reset(ctx context.Context, key string) error {
	s.mu.Lock()
	e := s.entries[key]
	if e == nil || s.closed {
		s.mu.Unlock()
		return errors.New("db: reset requires a bound key in an open store")
	}
	e.mu.Lock()
	s.mu.Unlock()
	if e.status.State != Blocked || e.done != nil {
		e.mu.Unlock()
		return errors.New("db: reset requires an idle blocked record")
	}
	e.done = make(chan struct{})
	e.mu.Unlock()
	before, err := s.backend.Load(ctx, key)
	if err == nil {
		if !sameRecord(before, e.raw) {
			err = ErrConflict
		} else {
			err = s.backend.Delete(ctx, key)
		}
	}
	e.mu.Lock()
	if err != nil {
		close(e.done)
		e.done = nil
		e.mu.Unlock()
		return err
	}
	e.next = nil
	e.reload = true
	e.raw = nil
	e.current = nil
	e.status.Revision = 0
	e.transition(Loading, nil)
	e.unlockAndPost()
	e.drain(ctx)
	return s.Status(key).Err
}
