package pace

import (
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// ThrottleEdge selects which edges of a throttle interval invoke the callback.
// Its zero value is ThrottleLeadingTrailing.
type ThrottleEdge uint8

const (
	// ThrottleLeadingTrailing invokes immediately when idle and schedules a trailing
	// invocation with the latest value if triggered again during Interval.
	ThrottleLeadingTrailing ThrottleEdge = iota
	// ThrottleLeading invokes immediately when idle and ignores triggers during Interval.
	ThrottleLeading
	// ThrottleTrailing defers invocation until Interval elapses, using the latest value.
	ThrottleTrailing
)

// ThrottleOptions configures a Throttler.
type ThrottleOptions struct {
	Interval time.Duration
	Edge     ThrottleEdge
	Clock    Clock // Defaults to RealClock() when nil.
}

type throttlePhase uint8

const (
	throttleIdle throttlePhase = iota
	throttleCooling
	throttleCoolingTrailing
)

// Throttler limits callback invocations to at most once per Interval using an
// explicit phase state machine.
type Throttler[T any] struct {
	mu       sync.Mutex
	fn       func(T)
	interval time.Duration
	edge     ThrottleEdge
	clock    Clock

	phase       throttlePhase
	latest      T
	nextAllowed time.Time
	timerStop   func() bool
	timerFn     func()

	pendingSig *ui.Signal[bool]
}

// NewThrottler creates a Throttler that invokes fn according to opts.
// It panics if fn is nil.
func NewThrottler[T any](fn func(T), opts ThrottleOptions) *Throttler[T] {
	if fn == nil {
		panic("pace.NewThrottler: nil callback")
	}
	t := &Throttler[T]{
		fn:       fn,
		interval: max(opts.Interval, 0),
		edge:     opts.Edge,
		clock:    defaultClock(opts.Clock),
	}
	t.timerFn = t.onTimer
	return t
}

// Trigger feeds v into the throttler.
func (t *Throttler[T]) Trigger(v T) {
	t.mu.Lock()
	now := t.clock.Now()

	switch t.phase {
	case throttleIdle:
		if t.interval == 0 {
			t.mu.Unlock()
			t.fn(v)
			return
		}
		if t.edge == ThrottleTrailing {
			t.phase = throttleCoolingTrailing
			t.latest = v
			t.scheduleLocked(now)
			sig := t.pendingSig
			t.mu.Unlock()
			if sig != nil {
				sig.Set(true)
			}
			return
		}
		// ThrottleLeading or ThrottleLeadingTrailing
		t.phase = throttleCooling
		t.scheduleLocked(now)
		t.mu.Unlock()
		t.fn(v)
		return

	case throttleCooling:
		if t.edge == ThrottleLeading {
			t.mu.Unlock()
			return
		}
		t.latest = v
		t.phase = throttleCoolingTrailing
		sig := t.pendingSig
		t.mu.Unlock()
		if sig != nil {
			sig.Set(true)
		}
		return

	case throttleCoolingTrailing:
		t.latest = v
		t.mu.Unlock()
		return
	}
}

// Flush immediately invokes any pending trailing value, clears the active
// cooldown timer, and returns whether an invocation occurred.
func (t *Throttler[T]) Flush() bool {
	t.mu.Lock()
	if t.phase != throttleCoolingTrailing {
		t.mu.Unlock()
		return false
	}
	val := t.latest
	t.resetLocked()
	sig := t.pendingSig
	t.mu.Unlock()
	if sig != nil {
		sig.Set(false)
	}
	t.fn(val)
	return true
}

// Cancel stops any active cooldown timer, drops any pending trailing value,
// and returns whether the throttler was active.
func (t *Throttler[T]) Cancel() bool {
	t.mu.Lock()
	if t.phase == throttleIdle {
		t.mu.Unlock()
		return false
	}
	wasPending := t.phase == throttleCoolingTrailing
	t.resetLocked()
	sig := t.pendingSig
	t.mu.Unlock()
	if wasPending && sig != nil {
		sig.Set(false)
	}
	return true
}

// Pending reports whether a trailing invocation is queued.
// When backed by ContextClock (or after PendingSignal is requested on a
// ManualClock), it subscribes any active reactive computation; under RealClock
// or concurrent headless use it returns PeekPending safely without touching UI signals.
func (t *Throttler[T]) Pending() bool {
	t.mu.Lock()
	if t.pendingSig != nil {
		sig := t.pendingSig
		t.mu.Unlock()
		return sig.Get()
	}
	if isContextClock(t.clock) {
		sig := ui.NewSignal(t.phase == throttleCoolingTrailing)
		t.pendingSig = sig
		t.mu.Unlock()
		return sig.Get()
	}
	pending := t.phase == throttleCoolingTrailing
	t.mu.Unlock()
	return pending
}

// PeekPending reports whether a trailing invocation is queued without creating
// or subscribing to reactive state.
func (t *Throttler[T]) PeekPending() bool {
	t.mu.Lock()
	pending := t.phase == throttleCoolingTrailing
	t.mu.Unlock()
	return pending
}

// PendingSignal returns a UI-thread reactive reader that tracks Pending().
// It panics when the throttler uses RealClock because background timer
// goroutines cannot safely mutate MyGo's single-threaded reactive graph.
func (t *Throttler[T]) PendingSignal() ui.Reader[bool] {
	if isRealClock(t.clock) {
		panic("pace.Throttler.PendingSignal: requires ContextClock or ManualClock (RealClock fires on background goroutines)")
	}
	t.mu.Lock()
	if t.pendingSig == nil {
		t.pendingSig = ui.NewSignal(t.phase == throttleCoolingTrailing)
	}
	sig := t.pendingSig
	t.mu.Unlock()
	return sig
}

// NextAllowedAt returns when the current cooldown ends, or Clock.Now() if idle.
func (t *Throttler[T]) NextAllowedAt() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.phase == throttleIdle {
		return t.clock.Now()
	}
	return t.nextAllowed
}

func (t *Throttler[T]) onTimer() {
	t.mu.Lock()
	if t.phase == throttleIdle {
		t.mu.Unlock()
		return
	}
	now := t.clock.Now()
	if now.Before(t.nextAllowed) {
		t.mu.Unlock()
		return
	}
	if t.phase == throttleCooling {
		t.resetLocked()
		t.mu.Unlock()
		return
	}
	// throttleCoolingTrailing
	val := t.latest
	var zero T
	t.latest = zero
	t.timerStop = nil
	if t.edge == ThrottleLeadingTrailing && t.interval > 0 {
		// Preserve minimum spacing by entering a fresh cooling interval.
		t.phase = throttleCooling
		t.scheduleLocked(now)
	} else {
		t.phase = throttleIdle
		t.nextAllowed = time.Time{}
	}
	sig := t.pendingSig
	t.mu.Unlock()
	if sig != nil {
		sig.Set(false)
	}
	t.fn(val)
}

func (t *Throttler[T]) scheduleLocked(now time.Time) {
	t.nextAllowed = now.Add(t.interval)
	t.timerStop = t.clock.AfterFunc(t.interval, t.timerFn)
}

func (t *Throttler[T]) stopTimerLocked() {
	if t.timerStop != nil {
		t.timerStop()
		t.timerStop = nil
	}
}

func (t *Throttler[T]) resetLocked() {
	t.stopTimerLocked()
	var zero T
	t.latest = zero
	t.phase = throttleIdle
	t.nextAllowed = time.Time{}
}
