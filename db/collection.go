package db

import (
	"errors"
	"maps"
	"slices"
	"sync"
)

// ErrConflict reports that a snapshot changed before a conditional write.
var ErrConflict = errors.New("db: revision conflict")

// Collection stores immutable values in insertion order. Use Hub and Table with UseLive.
type Collection[K comparable, T any] struct {
	mu   sync.RWMutex
	rev  uint64
	data Batch[K, T]
	hub  Hub
}

// Batch is a private snapshot, valid only inside the Tx callback.
type Batch[K comparable, T any] struct {
	key     func(T) K
	index   map[K]int
	rows    []T
	changes Changes
}

// NewCollection takes a stable key extractor. Concurrent writes may call it
// concurrently. An extraction panic aborts the entire batch before mutation.
func NewCollection[K comparable, T any](key func(T) K) *Collection[K, T] {
	return &Collection[K, T]{
		data: Batch[K, T]{key: key, index: make(map[K]int)},
		hub:  Hub{keys: map[string]any{"": keyTag[K]{}}},
	}
}
func (c *Collection[K, T]) Hub() *Hub       { return &c.hub }
func (c *Collection[K, T]) Table() Table[K] { return Table[K]{} }
func (c *Collection[K, T]) Get(k K) (T, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.data.Get(k)
}
func (c *Collection[K, T]) Rows() []T { c.mu.RLock(); defer c.mu.RUnlock(); return c.data.Rows() }
func (b *Batch[K, T]) Rows() []T      { return slices.Clone(b.rows) }
func (b *Batch[K, T]) Get(k K) (T, bool) {
	if i, ok := b.index[k]; ok {
		return b.rows[i], true
	}
	var zero T
	return zero, false
}
func (b *Batch[K, T]) Upsert(values ...T) {
	b.upsert(b.keys(values), values)
}

func (b *Batch[K, T]) keys(values []T) []K {
	keys := make([]K, len(values))
	for i, v := range values {
		keys[i] = b.key(v)
	}
	return keys
}

func (b *Batch[K, T]) upsert(keys []K, values []T) {
	for pos, v := range values {
		k := keys[pos]
		if i, ok := b.index[k]; ok {
			b.rows[i] = v
		} else {
			b.index[k] = len(b.rows)
			b.rows = append(b.rows, v)
		}
		b.changes.Touch(Table[K]{}.Row(k))
	}
}
func (b *Batch[K, T]) Delete(keys ...K) {
	var positions []int
	for _, k := range keys {
		if i, ok := b.index[k]; ok {
			if positions == nil {
				positions = make([]int, len(b.rows))
			}
			positions[i] = -1
			delete(b.index, k)
			b.changes.Touch(Table[K]{}.Row(k))
		}
	}
	if positions == nil {
		return
	}
	// Map old offsets to new ones without re-running user code under lock.
	n := 0
	for i, pos := range positions {
		if pos < 0 {
			continue
		}
		positions[i] = n
		b.rows[n] = b.rows[i]
		n++
	}
	for k, i := range b.index {
		b.index[k] = positions[i]
	}
	b.rows = slices.Delete(b.rows, n, len(b.rows))
}
func (c *Collection[K, T]) Upsert(values ...T) {
	keys := c.data.keys(values)
	changes := c.write(func(b *Batch[K, T]) { b.upsert(keys, values) })
	c.hub.Publish(&changes)
}
func (c *Collection[K, T]) Delete(keys ...K) {
	changes := c.write(func(b *Batch[K, T]) { b.Delete(keys...) })
	c.hub.Publish(&changes)
}
func (c *Collection[K, T]) write(fn func(*Batch[K, T])) Changes {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(&c.data)
	changes := c.data.changes
	c.data.changes = Changes{}
	if len(changes.touched) > 0 {
		c.rev++
	}
	return changes
}

// Tx publishes one atomic change on success. Errors and panics discard the draft.
// Concurrent writes win and cause Tx to return ErrConflict.
func (c *Collection[K, T]) Tx(fn func(*Batch[K, T]) error) error {
	c.mu.RLock()
	rev := c.rev
	draft := Batch[K, T]{key: c.data.key, index: maps.Clone(c.data.index), rows: c.data.Rows()}
	c.mu.RUnlock()
	if err := fn(&draft); err != nil {
		return err
	}
	if len(draft.changes.touched) == 0 {
		return nil
	}
	c.mu.Lock()
	if rev != c.rev {
		c.mu.Unlock()
		return ErrConflict
	}
	c.rev++
	c.data.rows, c.data.index = draft.rows, draft.index
	c.mu.Unlock()
	c.hub.Publish(&draft.changes)
	return nil
}
