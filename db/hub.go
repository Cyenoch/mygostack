// Package db provides local collections, live queries and preference bindings.
package db

import (
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
)

// Table identifies a relation by name within a Hub. Use one key type per name.
type Table[K comparable] struct{ name string }

func NewTable[K comparable](name string) Table[K] { return Table[K]{name} }

type keyTag[K comparable] struct{}

// Dependency selects a row or every row in a table.
type Dependency struct {
	table string
	tag   any
	row   any
	all   bool
}

func (t Table[K]) Row(key K) Dependency {
	return Dependency{table: t.name, tag: keyTag[K]{}, row: key}
}
func (t Table[K]) All() Dependency {
	return Dependency{table: t.name, tag: keyTag[K]{}, all: true}
}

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
	keys  map[string]any
	index map[Dependency]map[*subscription]struct{}
}

// BindKeys reserves the touched tables' key types for the Hub's lifetime,
// without notifying subscribers. A conflict leaves all bindings intact.
func (h *Hub) BindKeys(c *Changes) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.bindKeys(c.touched)
}

// bindKeys runs under h.mu and reserves new names only after the full batch agrees.
func (h *Hub) bindKeys(touched map[Dependency]struct{}) error {
	var staged map[string]any
	for d := range touched {
		if d.tag == nil {
			return fmt.Errorf("db: zero Dependency, use Table.Row or Table.All")
		}
		tag := h.keys[d.table]
		if tag == nil {
			tag = staged[d.table]
		}
		if tag == nil {
			if staged == nil {
				staged = make(map[string]any)
			}
			staged[d.table] = d.tag
		} else if tag != d.tag {
			return fmt.Errorf("db: table %q has conflicting key types %T and %T", d.table, tag, d.tag)
		}
	}
	if staged == nil {
		return nil
	}
	if h.keys == nil {
		h.keys = staged
	} else {
		maps.Copy(h.keys, staged)
	}
	return nil
}

// Subscribe registers a callback invoked on the publishing goroutine and returns an unsubscribe function.
// A callback already selected for delivery may run after unsubscribe.
func (h *Hub) Subscribe(d Dependency, notify func()) func() {
	return h.subscribe(d, &subscription{notify: notify})
}
func (h *Hub) subscribe(d Dependency, s *subscription) func() {
	touched := map[Dependency]struct{}{d: {}}
	h.mu.Lock()
	if err := h.bindKeys(touched); err != nil {
		h.mu.Unlock()
		panic(err)
	}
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
	if err := h.bindKeys(c.touched); err != nil {
		h.mu.Unlock()
		panic(err)
	}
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
				add(Dependency{table: d.table, tag: d.tag, all: true})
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
