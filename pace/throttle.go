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

// Throttler limits callbacks from Trigger to at most once per Interval.
// Only a pending trailing invocation needs a timer.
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
	if t.phase == throttleCoolingTrailing {
		t.latest = v
		t.mu.Unlock()
		return
	}
	now := t.clock.Now()
	if t.coolingLocked(now) {
		if t.edge == ThrottleLeading {
			t.mu.Unlock()
			return
		}
	} else if t.edge == ThrottleTrailing && t.interval > 0 {
		t.nextAllowed = now.Add(t.interval)
	} else {
		t.coolLocked(now)
		t.mu.Unlock()
		t.fn(v)
		return
	}
	t.latest = v
	t.phase = throttleCoolingTrailing
	t.timerStop = t.clock.AfterFunc(t.nextAllowed.Sub(now), t.timerFn)
	sig := t.pendingSig
	t.mu.Unlock()
	if sig != nil {
		sig.Set(true)
	}
}

// TriggerNow discards any pending value and calls fn(v) synchronously on the
// caller's thread, regardless of Edge. It starts a fresh, timer-free cooldown.
func (t *Throttler[T]) TriggerNow(v T) {
	t.mu.Lock()
	wasPending := t.phase == throttleCoolingTrailing
	t.resetLocked()
	t.coolLocked(t.clock.Now())
	sig := t.pendingSig
	t.mu.Unlock()
	if wasPending && sig != nil {
		sig.Set(false)
	}
	t.fn(v)
}

// Flush immediately invokes any pending trailing value and ends its cooldown.
// It returns false and leaves the cooldown intact if no value is pending.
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

// Cancel ends the cooldown, drops any pending trailing value,
// and returns whether the throttler was active.
func (t *Throttler[T]) Cancel() bool {
	t.mu.Lock()
	wasPending := t.phase == throttleCoolingTrailing
	active := wasPending || t.coolingLocked(t.clock.Now())
	t.resetLocked()
	sig := t.pendingSig
	t.mu.Unlock()
	if wasPending && sig != nil {
		sig.Set(false)
	}
	return active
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
	now := t.clock.Now()
	if t.phase == throttleCoolingTrailing || t.coolingLocked(now) {
		return t.nextAllowed
	}
	return now
}

func (t *Throttler[T]) onTimer() {
	t.mu.Lock()
	if t.phase != throttleCoolingTrailing {
		t.mu.Unlock()
		return
	}
	now := t.clock.Now()
	if now.Before(t.nextAllowed) {
		t.mu.Unlock()
		return
	}
	val := t.latest
	t.resetLocked()
	if t.edge == ThrottleLeadingTrailing {
		t.coolLocked(now)
	}
	sig := t.pendingSig
	t.mu.Unlock()
	if sig != nil {
		sig.Set(false)
	}
	t.fn(val)
}

func (t *Throttler[T]) coolLocked(now time.Time) {
	t.phase = throttleCooling
	t.nextAllowed = now.Add(t.interval)
}

func (t *Throttler[T]) coolingLocked(now time.Time) bool {
	return t.phase == throttleCooling && now.Before(t.nextAllowed)
}

func (t *Throttler[T]) resetLocked() {
	if t.timerStop != nil {
		t.timerStop()
		t.timerStop = nil
	}
	var zero T
	t.latest = zero
	t.phase = throttleIdle
	t.nextAllowed = time.Time{}
}
