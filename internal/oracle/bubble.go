package oracle

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Env provides per-trial cleanup and virtual-clock settlement inside synctest bubbles.
type Env struct {
	t        *testing.T
	inBubble bool
	cleanups []func()
}

// T exposes *testing.T for headless UI helpers; drivers must never call Fatal/Error.
func (e *Env) T() *testing.T  { return e.t }
func (e *Env) InBubble() bool { return e.inBubble }

func (e *Env) Defer(fn func()) {
	if fn != nil {
		e.cleanups = append(e.cleanups, fn)
	}
}

func (e *Env) Settle() {
	if e.inBubble {
		synctest.Wait()
	}
}

func (e *Env) Advance(d time.Duration) {
	if e.inBubble && d > 0 {
		synctest.Sleep(d)
	}
}

func (e *Env) runCleanups(sutPanic *any) {
	for i := len(e.cleanups) - 1; i >= 0; i-- {
		fn := e.cleanups[i]
		func() {
			defer func() {
				if r := recover(); r != nil && *sutPanic == nil {
					*sutPanic = r
				}
			}()
			fn()
		}()
	}
	e.cleanups = nil
}

type pendingGate struct {
	label string
	seq   uint64
	ch    chan struct{}
}

// GatePool turns async worker completion order into shrinkable integer choices.
type GatePool struct {
	env     *Env
	mu      sync.Mutex
	nextSeq uint64
	closed  bool
	pending []*pendingGate
}

func (e *Env) NewGatePool() *GatePool {
	gp := &GatePool{env: e}
	e.Defer(gp.ReleaseAll)
	return gp
}

func (gp *GatePool) Await(ctx context.Context, label string) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	gp.mu.Lock()
	if gp.closed {
		gp.mu.Unlock()
		return ctx == nil || ctx.Err() == nil
	}
	gp.nextSeq++
	g := &pendingGate{label: label, seq: gp.nextSeq, ch: make(chan struct{})}
	gp.pending = append(gp.pending, g)
	gp.mu.Unlock()

	if ctx == nil {
		<-g.ch
		return true
	}
	select {
	case <-g.ch:
		return true
	case <-ctx.Done():
		gp.mu.Lock()
		if i := slices.Index(gp.pending, g); i >= 0 {
			gp.pending = slices.Delete(gp.pending, i, i+1)
		}
		gp.mu.Unlock()
		return false
	}
}

func (gp *GatePool) PendingCount() int {
	gp.env.Settle()
	gp.mu.Lock()
	defer gp.mu.Unlock()
	return len(gp.pending)
}

// ReleaseOne settles the bubble and sorts parked workers by (label, seq) so
// choice selection stays deterministic across Go scheduler arrival orders.
func (gp *GatePool) ReleaseOne(choice int) (string, bool) {
	gp.env.Settle()
	gp.mu.Lock()
	if len(gp.pending) == 0 {
		gp.mu.Unlock()
		return "", false
	}
	slices.SortFunc(gp.pending, func(a, b *pendingGate) int {
		return cmp.Or(cmp.Compare(a.label, b.label), cmp.Compare(a.seq, b.seq))
	})
	if choice < 0 {
		choice = -choice
	}
	idx := choice % len(gp.pending)
	g := gp.pending[idx]
	gp.pending = slices.Delete(gp.pending, idx, idx+1)
	gp.mu.Unlock()

	close(g.ch)
	gp.env.Settle()
	return g.label, true
}

// ReleaseLabel settles the bubble and wakes the earliest parked worker matching label.
func (gp *GatePool) ReleaseLabel(label string) bool {
	gp.env.Settle()
	gp.mu.Lock()
	bestIdx := -1
	var bestSeq uint64
	for i, g := range gp.pending {
		if g.label == label && (bestIdx < 0 || g.seq < bestSeq) {
			bestIdx = i
			bestSeq = g.seq
		}
	}
	if bestIdx < 0 {
		gp.mu.Unlock()
		return false
	}
	g := gp.pending[bestIdx]
	gp.pending = slices.Delete(gp.pending, bestIdx, bestIdx+1)
	gp.mu.Unlock()

	close(g.ch)
	gp.env.Settle()
	return true
}

func (gp *GatePool) ReleaseAll() {
	for {
		if _, ok := gp.ReleaseOne(0); !ok {
			break
		}
	}
	gp.mu.Lock()
	gp.closed = true
	gp.mu.Unlock()
}

// runTrial isolates synctest.Test in a child goroutine so bubble deadlocks and
// SUT panics return as pure values without prematurely failing parent *testing.T.
func runTrial(parent *testing.T, useBubble bool, fn func(env *Env)) (sutPanic, bubbleDeadlock any) {
	if !useBubble {
		env := &Env{t: parent}
		defer func() {
			if r := recover(); r != nil {
				sutPanic = r
			}
			env.runCleanups(&sutPanic)
		}()
		fn(env)
		return sutPanic, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		returned := false
		defer func() {
			if r := recover(); r != nil {
				bubbleDeadlock = r
			} else if !returned && sutPanic == nil {
				bubbleDeadlock = "synctest bubble aborted via runtime.Goexit"
			}
		}()
		synctest.Test(parent, func(bt *testing.T) {
			env := &Env{t: bt, inBubble: true}
			defer func() {
				if r := recover(); r != nil {
					sutPanic = r
				}
				env.runCleanups(&sutPanic)
			}()
			fn(env)
		})
		returned = true
	}()
	<-done
	return sutPanic, bubbleDeadlock
}
