// Package db provides local collections, live queries and preference bindings.
package db

import (
	"sync"
	"sync/atomic"
)

// Table identifies a relation by name within a Hub. Use one key type per name.
type Table[K comparable] struct{ name string }

func NewTable[K comparable](name string) Table[K] { return Table[K]{name} }

// Dependency selects a row or every row in a table.
type Dependency struct {
	table string
	row   any
	all   bool
}

func (t Table[K]) Row(key K) Dependency { return Dependency{table: t.name, row: key} }
func (t Table[K]) All() Dependency      { return Dependency{table: t.name, all: true} }

// Changes accumulates invalidations until a transaction commits.
type Changes struct {
	touched map[Dependency]struct{}
	all     bool
}

func (c *Changes) Touch(deps ...Dependency) {
	if c.touched == nil {
		c.touched = make(map[Dependency]struct{})
	}
	for _, d := range deps {
		c.touched[d] = struct{}{}
	}
}
func (c *Changes) TouchAll() { c.all = true }

type subscription struct {
	version atomic.Uint64
	notify  func()
}

// Hub is a concurrency-safe invalidation domain for one database. Its zero value is ready to use.
type Hub struct {
	mu    sync.Mutex
	index map[Dependency]map[*subscription]struct{}
}

// Subscribe registers a callback invoked on the publishing goroutine and returns an unsubscribe function.
// A callback already selected for delivery may run after unsubscribe.
func (h *Hub) Subscribe(d Dependency, notify func()) func() {
	return h.subscribe(d, &subscription{notify: notify})
}
func (h *Hub) subscribe(d Dependency, s *subscription) func() {
	h.mu.Lock()
	if h.index == nil {
		h.index = make(map[Dependency]map[*subscription]struct{})
	}
	if h.index[d] == nil {
		h.index[d] = make(map[*subscription]struct{})
	}
	h.index[d][s] = struct{}{}
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.index[d], s)
		if len(h.index[d]) == 0 {
			delete(h.index, d)
		}
		h.mu.Unlock()
	}
}

// Publish notifies each matching subscriber once, outside the hub lock.
func (h *Hub) Publish(c *Changes) {
	h.mu.Lock()
	send := make(map[*subscription]struct{})
	add := func(d Dependency) {
		for s := range h.index[d] {
			send[s] = struct{}{}
		}
	}
	if c.all {
		for d := range h.index {
			add(d)
		}
	} else {
		for d := range c.touched {
			if d.all {
				for k := range h.index {
					if k.table == d.table {
						add(k)
					}
				}
			} else {
				add(d)
				add(Dependency{table: d.table, all: true})
			}
		}
	}
	for s := range send {
		s.version.Add(1)
	}
	h.mu.Unlock()
	for s := range send {
		s.notify()
	}
}
