package query

import (
	"slices"
	"sync"
	"time"
)

// Clock abstracts time and client-level timers (GCTime, Retry backoff) so production
// timers survive individual window closes while tests can drive time deterministically.
// Implementations MUST be safe for concurrent use by background fetch goroutines.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, fn func()) (stop func() bool)
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) AfterFunc(d time.Duration, fn func()) func() bool {
	t := time.AfterFunc(d, fn)
	return t.Stop
}

// ManualClock is a thread-safe virtual clock for headless unit tests without a window.
type ManualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*manualTimer
}

type manualTimer struct {
	at      time.Time
	fn      func()
	stopped bool
	fired   bool
}

// NewManualClock creates a virtual clock initialized at start.
func NewManualClock(start time.Time) *ManualClock {
	return &ManualClock{now: start}
}

// Now returns the current virtual time.
func (m *ManualClock) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now
}

// AfterFunc schedules fn after d on the virtual clock.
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
		return true
	}
}

// Pending returns the number of active un-fired, un-stopped timers.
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

// Advance moves virtual time forward by d and fires all due timers in chronological order.
func (m *ManualClock) Advance(d time.Duration) {
	m.mu.Lock()
	end := m.now.Add(max(d, 0))
	for {
		var earliest *manualTimer
		for _, t := range m.timers {
			if t.stopped || t.fired || t.at.After(end) {
				continue
			}
			if earliest == nil || t.at.Before(earliest.at) {
				earliest = t
			}
		}
		if earliest == nil {
			break
		}
		earliest.fired = true
		m.now = earliest.at
		fn := earliest.fn
		m.mu.Unlock()
		fn()
		m.mu.Lock()
	}
	if m.now.Before(end) {
		m.now = end
	}
	m.timers = slices.DeleteFunc(m.timers, func(t *manualTimer) bool {
		return t.stopped || t.fired
	})
	m.mu.Unlock()
}
