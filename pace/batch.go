package pace

import (
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// BatchOptions configures a Batcher.
type BatchOptions struct {
	MaxSize        int           // Flush immediately when buffered count reaches MaxSize; <= 0 disables size trigger.
	MaxWait        time.Duration // Flush after MaxWait since the first item in the batch; <= 0 disables timer trigger.
	FlushOnCleanup bool          // Used by UseBatcher to flush instead of cancelling on owner cleanup.
	Clock          Clock         // Defaults to RealClock() when nil.
}

// Batcher accumulates items and flushes them in batches triggered by size,
// time, or explicit Flush calls.
type Batcher[T any] struct {
	mu      sync.Mutex
	fn      func([]T)
	maxSize int
	maxWait time.Duration
	clock   Clock

	buf       []T
	dueAt     time.Time
	timerStop func() bool
	timerFn   func()

	pendingSig *ui.Signal[int]
}

// NewBatcher creates a Batcher that delivers accumulated items to fn.
// It panics if fn is nil.
func NewBatcher[T any](fn func([]T), opts BatchOptions) *Batcher[T] {
	if fn == nil {
		panic("pace.NewBatcher: nil callback")
	}
	capHint := max(opts.MaxSize, 0)
	b := &Batcher[T]{
		fn:      fn,
		maxSize: opts.MaxSize,
		maxWait: opts.MaxWait,
		clock:   defaultClock(opts.Clock),
		buf:     make([]T, 0, capHint),
	}
	b.timerFn = b.onTimer
	return b
}

// Add appends v to the current batch and flushes immediately if MaxSize is reached.
func (b *Batcher[T]) Add(v T) {
	b.mu.Lock()
	wasEmpty := len(b.buf) == 0
	b.buf = append(b.buf, v)
	n := len(b.buf)

	if b.maxSize > 0 && n >= b.maxSize {
		out := b.drainLocked()
		sig := b.pendingSig
		b.mu.Unlock()
		if sig != nil {
			sig.Set(0)
		}
		b.fn(out)
		return
	}

	if wasEmpty && b.maxWait > 0 {
		now := b.clock.Now()
		b.dueAt = now.Add(b.maxWait)
		b.stopTimerLocked()
		b.timerStop = b.clock.AfterFunc(b.maxWait, b.timerFn)
	}
	sig := b.pendingSig
	b.mu.Unlock()
	if sig != nil {
		sig.Set(n)
	}
}

// Flush immediately delivers all buffered items and returns whether any existed.
func (b *Batcher[T]) Flush() bool {
	b.mu.Lock()
	if len(b.buf) == 0 {
		b.mu.Unlock()
		return false
	}
	out := b.drainLocked()
	sig := b.pendingSig
	b.mu.Unlock()
	if sig != nil {
		sig.Set(0)
	}
	b.fn(out)
	return true
}

// Cancel stops any active batch timer, clears buffered items without invoking fn,
// and returns whether any items were dropped.
func (b *Batcher[T]) Cancel() bool {
	b.mu.Lock()
	if len(b.buf) == 0 {
		b.stopTimerLocked()
		b.dueAt = time.Time{}
		b.mu.Unlock()
		return false
	}
	b.clearLocked()
	sig := b.pendingSig
	b.mu.Unlock()
	if sig != nil {
		sig.Set(0)
	}
	return true
}

// Pending reports the number of currently buffered items.
// When backed by ContextClock (or after PendingSignal is requested on a
// ManualClock), it subscribes any active reactive computation; under RealClock
// or concurrent headless use it returns PeekPending safely without touching UI signals.
func (b *Batcher[T]) Pending() int {
	b.mu.Lock()
	if b.pendingSig != nil {
		sig := b.pendingSig
		b.mu.Unlock()
		return sig.Get()
	}
	if isContextClock(b.clock) {
		sig := ui.NewSignal(len(b.buf))
		b.pendingSig = sig
		b.mu.Unlock()
		return sig.Get()
	}
	n := len(b.buf)
	b.mu.Unlock()
	return n
}

// PeekPending returns the number of currently buffered items without creating
// or subscribing to reactive state.
func (b *Batcher[T]) PeekPending() int {
	b.mu.Lock()
	n := len(b.buf)
	b.mu.Unlock()
	return n
}

// PendingSignal returns a UI-thread reactive reader that tracks Pending().
// It panics when the batcher uses RealClock because background timer
// goroutines cannot safely mutate MyGo's single-threaded reactive graph.
func (b *Batcher[T]) PendingSignal() ui.Reader[int] {
	if isRealClock(b.clock) {
		panic("pace.Batcher.PendingSignal: requires ContextClock or ManualClock (RealClock fires on background goroutines)")
	}
	b.mu.Lock()
	if b.pendingSig == nil {
		b.pendingSig = ui.NewSignal(len(b.buf))
	}
	sig := b.pendingSig
	b.mu.Unlock()
	return sig
}

func (b *Batcher[T]) onTimer() {
	b.mu.Lock()
	if len(b.buf) == 0 {
		b.mu.Unlock()
		return
	}
	if b.clock.Now().Before(b.dueAt) {
		b.mu.Unlock()
		return
	}
	out := b.drainLocked()
	sig := b.pendingSig
	b.mu.Unlock()
	if sig != nil {
		sig.Set(0)
	}
	b.fn(out)
}

func (b *Batcher[T]) drainLocked() []T {
	out := slices.Clone(b.buf)
	b.clearLocked()
	return out
}

func (b *Batcher[T]) clearLocked() {
	b.stopTimerLocked()
	b.dueAt = time.Time{}
	clear(b.buf)
	b.buf = b.buf[:0]
}

func (b *Batcher[T]) stopTimerLocked() {
	if b.timerStop != nil {
		b.timerStop()
		b.timerStop = nil
	}
}
