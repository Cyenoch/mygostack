package pace

import (
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// Clock abstracts wall time and timer scheduling.
// RealClock and ManualClock are safe for concurrent use across goroutines;
// ContextClock runs on the UI main thread and is driven by ui.Tester.Advance in tests.
// Implementations of AfterFunc must schedule fn asynchronously and must not
// invoke fn synchronously before AfterFunc returns.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, fn func()) (stop func() bool)
}

type realClock struct{}

// RealClock returns a Clock backed by the Go runtime's standard time package.
func RealClock() Clock { return realClock{} }

func (realClock) Now() time.Time { return time.Now() }

func (realClock) AfterFunc(d time.Duration, fn func()) func() bool {
	if fn == nil {
		fn = noop
	}
	return time.AfterFunc(d, fn).Stop
}

func noop() {}

type contextClock struct {
	c *ui.Context
}

// ContextClock returns a Clock backed by c.Now and c.After on the UI main thread.
// It panics immediately if c is nil.
func ContextClock(c *ui.Context) Clock {
	if c == nil {
		panic("pace.ContextClock: nil *ui.Context")
	}
	return contextClock{c: c}
}

func (c contextClock) Now() time.Time {
	return c.c.Now()
}

func (c contextClock) AfterFunc(d time.Duration, fn func()) func() bool {
	var done bool
	cancel := c.c.After(d, func() {
		if done {
			return
		}
		done = true
		if fn != nil {
			fn()
		}
	})
	return func() bool {
		if done {
			return false
		}
		done = true
		cancel()
		return true
	}
}

type manualTimer struct {
	at      time.Time
	fn      func()
	stopped bool
	fired   bool
}

// ManualClock is a thread-safe virtual clock for deterministic headless tests.
type ManualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*manualTimer
}

// NewManualClock creates a ManualClock initialized at start.
func NewManualClock(start time.Time) *ManualClock {
	return &ManualClock{now: start}
}

// Now returns the current virtual time.
func (m *ManualClock) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now
}

// AfterFunc schedules fn to run after d on the virtual clock.
func (m *ManualClock) AfterFunc(d time.Duration, fn func()) func() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	mt := &manualTimer{at: m.now.Add(max(d, 0)), fn: fn}
	m.timers = append(m.timers, mt)
	return func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if mt.stopped || mt.fired {
			return false
		}
		mt.stopped = true
		if i := slices.Index(m.timers, mt); i >= 0 {
			m.timers = slices.Delete(m.timers, i, i+1)
		}
		return true
	}
}

// Pending returns the number of active scheduled timers.
func (m *ManualClock) Pending() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, t := range m.timers {
		if !t.stopped && !t.fired {
			n++
		}
	}
	return n
}

// Advance moves virtual time forward by d (clamped at 0) and executes all due
// timers in chronological order.
func (m *ManualClock) Advance(d time.Duration) {
	m.mu.Lock()
	end := m.now.Add(max(d, 0))
	for {
		earliestIdx := -1
		for i, t := range m.timers {
			if t.stopped || t.fired || t.at.After(end) {
				continue
			}
			if earliestIdx < 0 || t.at.Before(m.timers[earliestIdx].at) {
				earliestIdx = i
			}
		}
		if earliestIdx < 0 {
			break
		}
		earliest := m.timers[earliestIdx]
		earliest.fired = true
		m.timers = slices.Delete(m.timers, earliestIdx, earliestIdx+1)
		if earliest.at.After(m.now) {
			m.now = earliest.at
		}
		fn := earliest.fn
		m.mu.Unlock()
		if fn != nil {
			fn()
		}
		m.mu.Lock()
	}
	if m.now.Before(end) {
		m.now = end
	}
	m.mu.Unlock()
}

func defaultClock(c Clock) Clock {
	if c != nil {
		return c
	}
	return RealClock()
}

func isRealClock(c Clock) bool {
	_, ok := c.(realClock)
	return ok
}

func isContextClock(c Clock) bool {
	_, ok := c.(contextClock)
	return ok
}
