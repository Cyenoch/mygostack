package pace

import (
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// Edge selects when Debouncer invokes its callback relative to a burst of triggers.
// Its zero value is EdgeTrailing.
type Edge uint8

const (
	// EdgeTrailing invokes the callback once the quiet period (Wait) elapses after the last trigger.
	EdgeTrailing Edge = iota
	// EdgeLeading invokes the callback immediately on the first trigger and ignores triggers until Wait elapses.
	EdgeLeading
	// EdgeBoth invokes immediately on the first trigger and also on the trailing edge if triggered again during Wait.
	EdgeBoth
)

// DebounceOptions configures a Debouncer.
type DebounceOptions struct {
	Wait    time.Duration
	MaxWait time.Duration // Optional upper bound before a pending trailing call runs; <= 0 disables maxWait.
	Edge    Edge
	Clock   Clock // Defaults to RealClock() when nil.
}

type debouncePhase uint8

const (
	debounceIdle debouncePhase = iota
	debounceCooling
	debouncePending
)

// Debouncer coalesces rapid Trigger calls using an explicit phase state machine.
type Debouncer[T any] struct {
	mu      sync.Mutex
	fn      func(T)
	wait    time.Duration
	maxWait time.Duration
	edge    Edge
	clock   Clock

	phase     debouncePhase
	latest    T
	firstAt   time.Time
	dueAt     time.Time
	timerStop func() bool
	timerFn   func()

	pendingSig *ui.Signal[bool]
}

// NewDebouncer creates a Debouncer that invokes fn according to opts.
// It panics if fn is nil.
func NewDebouncer[T any](fn func(T), opts DebounceOptions) *Debouncer[T] {
	if fn == nil {
		panic("pace.NewDebouncer: nil callback")
	}
	d := &Debouncer[T]{
		fn:      fn,
		wait:    max(opts.Wait, 0),
		maxWait: opts.MaxWait,
		edge:    opts.Edge,
		clock:   defaultClock(opts.Clock),
	}
	d.timerFn = d.onTimer
	return d
}

// Trigger records a new input value v and advances the debounce state machine.
func (d *Debouncer[T]) Trigger(v T) {
	d.mu.Lock()
	now := d.clock.Now()

	switch d.phase {
	case debounceIdle:
		switch d.edge {
		case EdgeLeading:
			d.phase = debounceCooling
			d.stopTimerLocked()
			d.scheduleLocked(now, d.wait)
			d.mu.Unlock()
			d.fn(v)
			return
		case EdgeBoth:
			d.phase = debounceCooling
			d.firstAt = now
			d.stopTimerLocked()
			d.scheduleLocked(now, d.wait)
			d.mu.Unlock()
			d.fn(v)
			return
		default: // EdgeTrailing
			d.phase = debouncePending
			d.latest = v
			d.firstAt = now
			d.stopTimerLocked()
			d.scheduleLocked(now, d.nextTrailingDelayLocked(now))
			sig := d.pendingSig
			d.mu.Unlock()
			if sig != nil {
				sig.Set(true)
			}
			return
		}

	case debounceCooling:
		if d.edge == EdgeLeading {
			d.stopTimerLocked()
			d.scheduleLocked(now, d.wait)
			d.mu.Unlock()
			return
		}
		// EdgeBoth: first follow-up trigger transitions cooling -> pending.
		delay, immediate := d.trailingDelayOrImmediateLocked(now)
		if immediate {
			d.resetLocked()
			d.mu.Unlock()
			d.fn(v)
			return
		}
		d.phase = debouncePending
		d.latest = v
		d.stopTimerLocked()
		d.scheduleLocked(now, delay)
		sig := d.pendingSig
		d.mu.Unlock()
		if sig != nil {
			sig.Set(true)
		}
		return

	case debouncePending:
		delay, immediate := d.trailingDelayOrImmediateLocked(now)
		if immediate {
			d.resetLocked()
			sig := d.pendingSig
			d.mu.Unlock()
			if sig != nil {
				sig.Set(false)
			}
			d.fn(v)
			return
		}
		d.latest = v
		d.stopTimerLocked()
		d.scheduleLocked(now, delay)
		d.mu.Unlock()
		return
	}
}

// Flush immediately invokes any pending trailing value and returns whether one ran.
func (d *Debouncer[T]) Flush() bool {
	d.mu.Lock()
	if d.phase != debouncePending {
		d.mu.Unlock()
		return false
	}
	val := d.latest
	d.resetLocked()
	sig := d.pendingSig
	d.mu.Unlock()
	if sig != nil {
		sig.Set(false)
	}
	d.fn(val)
	return true
}

// Cancel stops any active debounce timer and drops any buffered value.
// It returns true if the debouncer was cooling or pending.
func (d *Debouncer[T]) Cancel() bool {
	d.mu.Lock()
	if d.phase == debounceIdle {
		d.mu.Unlock()
		return false
	}
	wasPending := d.phase == debouncePending
	d.resetLocked()
	sig := d.pendingSig
	d.mu.Unlock()
	if wasPending && sig != nil {
		sig.Set(false)
	}
	return true
}

// Pending reports whether a trailing invocation is currently buffered.
// When backed by ContextClock (or after PendingSignal is requested on a
// ManualClock), it subscribes any active reactive computation; under RealClock
// or concurrent headless use it returns PeekPending safely without touching UI signals.
func (d *Debouncer[T]) Pending() bool {
	d.mu.Lock()
	if d.pendingSig != nil {
		sig := d.pendingSig
		d.mu.Unlock()
		return sig.Get()
	}
	if isContextClock(d.clock) {
		sig := ui.NewSignal(d.phase == debouncePending)
		d.pendingSig = sig
		d.mu.Unlock()
		return sig.Get()
	}
	pending := d.phase == debouncePending
	d.mu.Unlock()
	return pending
}

// PeekPending reports whether a trailing invocation is currently buffered
// without creating or subscribing to reactive state.
func (d *Debouncer[T]) PeekPending() bool {
	d.mu.Lock()
	pending := d.phase == debouncePending
	d.mu.Unlock()
	return pending
}

// PendingSignal returns a UI-thread reactive reader that tracks Pending().
// It panics when the debouncer uses RealClock because background timer
// goroutines cannot safely mutate MyGo's single-threaded reactive graph.
func (d *Debouncer[T]) PendingSignal() ui.Reader[bool] {
	if isRealClock(d.clock) {
		panic("pace.Debouncer.PendingSignal: requires ContextClock or ManualClock (RealClock fires on background goroutines)")
	}
	d.mu.Lock()
	if d.pendingSig == nil {
		d.pendingSig = ui.NewSignal(d.phase == debouncePending)
	}
	sig := d.pendingSig
	d.mu.Unlock()
	return sig
}

func (d *Debouncer[T]) onTimer() {
	d.mu.Lock()
	if d.phase == debounceIdle {
		d.mu.Unlock()
		return
	}
	now := d.clock.Now()
	if now.Before(d.dueAt) {
		// Stale timer callback from an earlier Trigger before rescheduling.
		d.mu.Unlock()
		return
	}
	if d.phase == debounceCooling {
		d.resetLocked()
		d.mu.Unlock()
		return
	}
	// debouncePending
	val := d.latest
	d.resetLocked()
	sig := d.pendingSig
	d.mu.Unlock()
	if sig != nil {
		sig.Set(false)
	}
	d.fn(val)
}

func (d *Debouncer[T]) nextTrailingDelayLocked(now time.Time) time.Duration {
	delay := d.wait
	if d.maxWait > 0 {
		remainingMax := d.firstAt.Add(d.maxWait).Sub(now)
		if remainingMax < delay {
			delay = max(remainingMax, 0)
		}
	}
	return delay
}

func (d *Debouncer[T]) trailingDelayOrImmediateLocked(now time.Time) (time.Duration, bool) {
	if d.maxWait > 0 {
		remainingMax := d.firstAt.Add(d.maxWait).Sub(now)
		if remainingMax <= 0 {
			return 0, true
		}
		if remainingMax < d.wait {
			return remainingMax, false
		}
	}
	return d.wait, false
}

func (d *Debouncer[T]) scheduleLocked(now time.Time, delay time.Duration) {
	d.dueAt = now.Add(delay)
	d.timerStop = d.clock.AfterFunc(delay, d.timerFn)
}

func (d *Debouncer[T]) stopTimerLocked() {
	if d.timerStop != nil {
		d.timerStop()
		d.timerStop = nil
	}
}

func (d *Debouncer[T]) resetLocked() {
	d.stopTimerLocked()
	var zero T
	d.latest = zero
	d.phase = debounceIdle
	d.firstAt = time.Time{}
	d.dueAt = time.Time{}
}
