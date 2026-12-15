// Package persist supplies platform-specific backends for db.Persist.
package persist

import (
	"bytes"
	"context"
	"sync"

	"github.com/Cyenoch/mygostack/db"
)

type memory struct {
	mu       sync.Mutex
	data     map[string][]byte
	watchers map[string]map[*func()]struct{}
}

// OpenMemory creates an isolated, in-memory store.
func OpenMemory() *db.Store { return db.NewStore(NewMemory()) }

// NewMemory creates an in-memory backend that can be shared across stores.
// Each method is synchronized, but a Load followed by Save is not atomic.
// Two stores can overwrite each other even in the same process. Share a
// single Store across windows to serialize writes to a key.
func NewMemory() db.Backend {
	return &memory{data: make(map[string][]byte), watchers: make(map[string]map[*func()]struct{})}
}
func (m *memory) Load(ctx context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return bytes.Clone(m.data[key]), ctx.Err()
}
func (m *memory) Save(ctx context.Context, key string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	if data == nil {
		delete(m.data, key)
	} else {
		m.data[key] = bytes.Clone(data)
	}
	var send []func()
	for fn := range m.watchers[key] {
		send = append(send, *fn)
	}
	m.mu.Unlock()
	for _, fn := range send {
		fn()
	}
	return nil
}
func (m *memory) Delete(ctx context.Context, key string) error { return m.Save(ctx, key, nil) }
func (m *memory) Watch(key string, changed func()) (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.watchers[key] == nil {
		m.watchers[key] = make(map[*func()]struct{})
	}
	m.watchers[key][&changed] = struct{}{}
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.watchers[key], &changed)
		if len(m.watchers[key]) == 0 {
			delete(m.watchers, key)
		}
	}, nil
}
