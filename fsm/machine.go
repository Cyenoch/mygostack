package fsm

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
)

const defaultMaxQueuedSteps = 64

type execPhase uint8

const (
	phaseIdle execPhase = iota
	phaseTransitioning
)

type machineReader[S, E comparable] struct {
	m *Machine[S, E]
}

func (r machineReader[S, E]) Get() S  { return r.m.Current() }
func (r machineReader[S, E]) Peek() S { return r.m.Peek() }

// MachineOptions configures a live Machine instance.
type MachineOptions[S, E comparable] struct {
	// ParentContext optionally bounds the lifetime of the machine and all state contexts.
	ParentContext context.Context
	// UIContext drives PostSend and After(). UseMachine sets this automatically from ui.Current().
	UIContext *ui.Context
	// Clock optionally overrides the timer backend for deterministic headless After() tests.
	Clock Clock
	// MaxQueuedSteps bounds synchronous reentrant Send() calls per Run-to-Completion cycle (default 64).
	MaxQueuedSteps int
	// OnTransition is invoked after each accepted transition completes.
	OnTransition func(Transition[S, E])
	// OnRejected is invoked whenever Send rejects an event due to ErrInvalidTransition,
	// ErrGuardRejected, or ErrStopped.
	OnRejected func(TransitionError[S, E])
}

// Machine is a running finite state machine instance with reactive UI state and
// state-scoped context cancellation.
type Machine[S, E comparable] struct {
	def            *Def[S, E]
	stateSig       *ui.Signal[S]
	stoppedSig     *ui.Signal[bool] // non-nil only when uiCtx != nil; drives reactive Can() on Stop()
	reader         ui.Reader[S]
	selector       *ui.Selector[S]
	uiCtx          *ui.Context
	clock          Clock
	parentCtx      context.Context
	maxQueuedSteps int
	onTransition   func(Transition[S, E])
	onRejected     func(TransitionError[S, E])

	gen     atomic.Uint64
	stopped atomic.Bool

	opMu            sync.Mutex
	cond            *sync.Cond
	phase           execPhase
	guardDepth      int
	stateEntered    bool
	cur             S
	stateCtx        context.Context // nil during exit, parent until the first scoped task
	stateCancel     context.CancelFunc
	afterStopVoid   func()
	afterStopBool   func() bool
	stopParentWatch func() bool
	queuedCount     int
	queueLimitHit   bool
	queue           []E
}

func machineOptions[S, E comparable](opts []MachineOptions[S, E]) MachineOptions[S, E] {
	if len(opts) > 1 {
		panic("fsm: expected at most one MachineOptions")
	}
	if len(opts) == 0 {
		return MachineOptions[S, E]{}
	}
	return opts[0]
}

// Start creates and starts a new Machine instance from def.
// It panics if more than one MachineOptions value is provided.
// Entering the initial state creates its state context (when OnEnter hooks exist),
// starts any After() timer, and runs its OnEnter hooks.
// When UIContext is nil (headless mode), reactive signals/selectors are not created
// eagerly so concurrent headless timers never touch MyGo's single-threaded reactive graph.
func Start[S, E comparable](def *Def[S, E], opts ...MachineOptions[S, E]) *Machine[S, E] {
	return startMachine(def, machineOptions(opts))
}

func startMachine[S, E comparable](def *Def[S, E], opt MachineOptions[S, E]) *Machine[S, E] {
	if def == nil {
		panic("fsm: Start requires a non-nil *Def")
	}

	parentCtx := opt.ParentContext
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	maxSteps := opt.MaxQueuedSteps
	if maxSteps <= 0 {
		maxSteps = defaultMaxQueuedSteps
	}

	alreadyCanceled := opt.ParentContext != nil && opt.ParentContext.Err() != nil

	var sig *ui.Signal[S]
	var stoppedSig *ui.Signal[bool]
	var sel *ui.Selector[S]
	if opt.UIContext != nil {
		sig = ui.NewSignal(def.initial)
		stoppedSig = ui.NewSignal(alreadyCanceled).OwnedWrite()
		sel = ui.NewSelector[S](sig)
	}

	m := &Machine[S, E]{
		def:            def,
		stateSig:       sig,
		stoppedSig:     stoppedSig,
		selector:       sel,
		uiCtx:          opt.UIContext,
		clock:          opt.Clock,
		parentCtx:      parentCtx,
		maxQueuedSteps: maxSteps,
		onTransition:   opt.OnTransition,
		onRejected:     opt.OnRejected,
		cur:            def.initial,
	}
	m.reader = machineReader[S, E]{m: m}
	m.cond = sync.NewCond(&m.opMu)
	m.gen.Store(1)

	if alreadyCanceled {
		m.stopped.Store(true)
		return m
	}

	initSpec := def.states[def.initial]
	initCtx := parentCtx
	var initCancel context.CancelFunc
	if len(initSpec.onEnter) > 0 {
		initCtx, initCancel = context.WithCancel(parentCtx)
	}

	m.opMu.Lock()
	m.phase = phaseTransitioning
	m.stateCtx = initCtx
	m.stateCancel = initCancel
	m.opMu.Unlock()

	if opt.ParentContext != nil {
		stopWatch := context.AfterFunc(opt.ParentContext, func() {
			if m.uiCtx != nil {
				m.cancelStateContext()
				m.uiCtx.Post(m.Stop)
			} else {
				m.Stop()
			}
		})
		m.opMu.Lock()
		if m.stopped.Load() {
			m.opMu.Unlock()
			stopWatch()
		} else {
			m.stopParentWatch = stopWatch
			m.opMu.Unlock()
		}
	}

	defer m.finishTurn()

	if initSpec.hasAfter && !m.checkStoppedOrCancelParent() {
		m.startAfter(1, initSpec.afterDelay, initSpec.afterEvent)
		if m.checkStoppedOrCancelParent() {
			return m
		}
	}

	m.opMu.Lock()
	if m.stopped.Load() || m.parentCtx.Err() != nil {
		parentCanceled := !m.stopped.Load() && m.parentCtx.Err() != nil
		m.opMu.Unlock()
		if parentCanceled {
			m.Stop()
		}
		return m
	}
	m.stateEntered = true
	m.opMu.Unlock()

	if len(initSpec.onEnter) > 0 {
		enterT := Transition[S, E]{
			From:    def.initial,
			To:      def.initial,
			Gen:     1,
			machine: m,
		}
		if m.uiCtx != nil {
			ui.Untrack(func() struct{} {
				for i, fn := range initSpec.onEnter {
					if i > 0 && m.checkStoppedOrCancelParent() {
						break
					}
					fn(initCtx, enterT)
				}
				m.drainQueue()
				return struct{}{}
			})
		} else {
			for i, fn := range initSpec.onEnter {
				if i > 0 && m.checkStoppedOrCancelParent() {
					break
				}
				fn(initCtx, enterT)
			}
			m.drainQueue()
		}
	} else {
		m.drainQueue()
	}

	return m
}

// UseMachine starts a Machine bound to the current MyGo component owner,
// automatically wiring UIContext from ui.Current() and calling Stop() on ui.OnCleanup.
// It panics if more than one MachineOptions value is provided.
func UseMachine[S, E comparable](def *Def[S, E], opts ...MachineOptions[S, E]) *Machine[S, E] {
	opt := machineOptions(opts)
	c := ui.Current()
	if opt.UIContext == nil {
		opt.UIContext = c
	}
	m := startMachine(def, opt)
	ui.OnCleanup(m.Stop)
	return m
}

// Run starts work in a goroutine for the current state entry. Capture plain
// values before calling Run. Work shares the OnEnter context, canceled on exit
// or Stop. Its returned event is sent only for that entry, via the UI thread
// when bound. Use OnRejected to observe rejected events.
func (m *Machine[S, E]) Run(work func(context.Context) E) {
	m.run(m.Gen(), work)
}

func (m *Machine[S, E]) run(gen uint64, work func(context.Context) E) {
	if work == nil {
		return
	}
	m.opMu.Lock()
	if m.stateCtx == nil || m.stopped.Load() || m.gen.Load() != gen || m.parentCtx.Err() != nil {
		m.opMu.Unlock()
		return
	}
	if m.stateCancel == nil {
		m.stateCtx, m.stateCancel = context.WithCancel(m.parentCtx)
	}
	ctx := m.stateCtx
	m.opMu.Unlock()
	go func() {
		ev := work(ctx)
		if ctx.Err() != nil {
			return
		}
		if m.uiCtx != nil {
			m.postSendIfGen(gen, ev)
		} else {
			_, _ = m.SendIfGen(gen, ev)
		}
	}()
}

func (m *Machine[S, E]) postSendIfGen(gen uint64, ev E) {
	if m.stopped.Load() || m.gen.Load() != gen || m.uiCtx == nil {
		return
	}
	m.uiCtx.Post(func() {
		_, _ = m.SendIfGen(gen, ev)
	})
}

// PostSend marshals ev onto the UI thread via UIContext.Post. Safe to call from any goroutine.
// It is a no-op when the machine is stopped or has no UIContext configured.
func (m *Machine[S, E]) PostSend(ev E) {
	if m.stopped.Load() || m.uiCtx == nil {
		return
	}
	m.uiCtx.Post(func() {
		if m.stopped.Load() {
			return
		}
		_ = m.Send(ev)
	})
}

// SendIfGen dispatches ev only if the machine is active and currently at generation gen.
// Returns (false, nil) silently when gen is stale or the machine is already stopped.
// Concurrent calls from multiple goroutines serialize cleanly on active transitions and guards.
// Do not call SendIfGen synchronously from inside Guard/OnEnter/OnExit/Action; use Send instead.
func (m *Machine[S, E]) SendIfGen(gen uint64, ev E) (bool, error) {
	if gen == 0 || m.stopped.Load() || m.gen.Load() != gen {
		return false, nil
	}

	m.opMu.Lock()
	for (m.phase != phaseIdle || m.guardDepth > 0) && !m.stopped.Load() && m.gen.Load() == gen {
		m.cond.Wait()
	}
	if m.stopped.Load() || m.gen.Load() != gen {
		m.opMu.Unlock()
		return false, nil
	}
	if m.parentCtx.Err() != nil {
		m.opMu.Unlock()
		m.Stop()
		return false, nil
	}
	m.phase = phaseTransitioning
	m.opMu.Unlock()

	if err := m.runTurn(ev); err != nil {
		return false, err
	}
	return true, nil
}

// Send synchronously triggers a transition for ev.
// If called from inside a Guard, Send returns ErrReentrantGuard.
// If called synchronously from Action, OnEnter, or OnExit, ev is appended to a bounded
// FIFO micro-queue and processed after the active transition completes.
// Send must be called from the owning UI/caller thread; concurrent goroutines should
// use PostSend (UI) or SendIfGen (headless).
func (m *Machine[S, E]) Send(ev E) error {
	m.opMu.Lock()
	if m.guardDepth > 0 {
		m.opMu.Unlock()
		return ErrReentrantGuard
	}
	if m.stopped.Load() || m.parentCtx.Err() != nil {
		cur := m.cur
		parentCanceled := !m.stopped.Load() && m.parentCtx.Err() != nil
		m.opMu.Unlock()
		if parentCanceled {
			m.Stop()
		}
		return m.reject(cur, ev, ErrStopped)
	}
	if m.phase == phaseTransitioning {
		if m.queuedCount >= m.maxQueuedSteps {
			m.queueLimitHit = true
			m.opMu.Unlock()
			return ErrMaxQueuedSteps
		}
		m.queuedCount++
		m.queue = append(m.queue, ev)
		m.opMu.Unlock()
		return nil
	}

	m.phase = phaseTransitioning
	m.opMu.Unlock()

	return m.runTurn(ev)
}

func (m *Machine[S, E]) runTurn(ev E) error {
	defer m.finishTurn()

	err := m.step(ev)
	m.drainQueue()
	if err != nil {
		return err
	}
	m.opMu.Lock()
	limitHit := m.queueLimitHit
	m.opMu.Unlock()
	if limitHit {
		return ErrMaxQueuedSteps
	}
	return nil
}

func (m *Machine[S, E]) drainQueue() {
	for head := 0; ; head++ {
		m.opMu.Lock()
		if m.stopped.Load() || m.queueLimitHit || head >= len(m.queue) {
			m.opMu.Unlock()
			return
		}
		ev := m.queue[head]
		m.opMu.Unlock()

		_ = m.step(ev)
	}
}

func (m *Machine[S, E]) finishTurn() {
	done := false
	defer func() {
		if !done {
			m.opMu.Lock()
			m.phase = phaseIdle
			m.queuedCount = 0
			m.queueLimitHit = false
			clear(m.queue)
			m.queue = m.queue[:0]
			m.cond.Broadcast()
			m.opMu.Unlock()
		}
	}()

	for {
		m.opMu.Lock()
		if m.stopped.Load() && m.stateEntered {
			m.stateEntered = false
			cur := m.cur
			curGen := m.gen.Load()
			m.opMu.Unlock()
			m.runExitHooks(cur, cur, curGen)
			continue
		}
		m.phase = phaseIdle
		m.queuedCount = 0
		m.queueLimitHit = false
		clear(m.queue)
		m.queue = m.queue[:0]
		m.cond.Broadcast()
		done = true
		m.opMu.Unlock()
		return
	}
}

func (m *Machine[S, E]) reject(from S, ev E, cause error) error {
	te := TransitionError[S, E]{
		From:  from,
		Event: ev,
		Cause: cause,
	}
	if m.onRejected != nil {
		m.onRejected(te)
	}
	return &te
}

func (m *Machine[S, E]) checkStoppedOrCancelParent() bool {
	if m.stopped.Load() {
		return true
	}
	if m.parentCtx.Err() != nil {
		m.Stop()
		return true
	}
	return false
}

func (m *Machine[S, E]) step(ev E) error {
	m.opMu.Lock()
	if m.stopped.Load() || m.parentCtx.Err() != nil {
		cur := m.cur
		parentCanceled := !m.stopped.Load() && m.parentCtx.Err() != nil
		m.opMu.Unlock()
		if parentCanceled {
			m.Stop()
		}
		return m.reject(cur, ev, ErrStopped)
	}
	cur := m.cur
	m.opMu.Unlock()

	edges := m.def.edges[edgeKey[S, E]{from: cur, event: ev}]
	if len(edges) == 0 {
		return m.reject(cur, ev, ErrInvalidTransition)
	}

	matched := m.evalEdges(edges)
	if matched == nil {
		return m.reject(cur, ev, ErrGuardRejected)
	}

	if matched.internal {
		t := Transition[S, E]{
			From:     cur,
			To:       cur,
			Event:    ev,
			Gen:      m.gen.Load(),
			Internal: true,
			machine:  m,
		}
		if matched.action != nil {
			matched.action(t)
		}
		if !m.checkStoppedOrCancelParent() && m.onTransition != nil {
			m.onTransition(t)
		}
		return nil
	}

	to := matched.target
	prevGen := m.gen.Load()

	// Atomic lifecycle order:
	// 1. cancel(prevStateCtx)
	// 2. stop(prevAfterTimer)
	// 3. mark stateEntered=false and run OnExit(from)
	m.opMu.Lock()
	cancel := m.takeStateCancel()
	afterVoid := m.afterStopVoid
	afterBool := m.afterStopBool
	m.afterStopVoid = nil
	m.afterStopBool = nil
	m.stateEntered = false
	m.opMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if afterVoid != nil {
		afterVoid()
	}
	if afterBool != nil {
		afterBool()
	}

	fromSpec := m.def.states[cur]
	if len(fromSpec.onExit) > 0 {
		exitT := Transition[S, E]{
			From:    cur,
			To:      to,
			Event:   ev,
			Gen:     prevGen,
			machine: m,
		}
		for _, fn := range fromSpec.onExit {
			fn(exitT)
		}
	}
	if m.checkStoppedOrCancelParent() {
		return nil
	}

	// 4. new stateCtx (only if target state defines OnEnter hooks) and gen++
	toSpec := m.def.states[to]
	nextCtx := m.parentCtx
	var nextCancel context.CancelFunc
	if len(toSpec.onEnter) > 0 {
		nextCtx, nextCancel = context.WithCancel(m.parentCtx)
	}

	m.opMu.Lock()
	if m.stopped.Load() || m.parentCtx.Err() != nil {
		parentCanceled := !m.stopped.Load() && m.parentCtx.Err() != nil
		m.opMu.Unlock()
		if nextCancel != nil {
			nextCancel()
		}
		if parentCanceled {
			m.Stop()
		}
		return nil
	}
	nextGen := m.gen.Add(1)
	m.stateCtx = nextCtx
	m.stateCancel = nextCancel
	m.cur = to
	sig := m.stateSig
	m.opMu.Unlock()

	// 5. stateSig.Set(to) (only if reactive signal is initialized)
	if sig != nil {
		sig.Set(to)
		if m.checkStoppedOrCancelParent() {
			return nil
		}
	}

	// 6. start nextAfterTimer
	if toSpec.hasAfter {
		m.startAfter(nextGen, toSpec.afterDelay, toSpec.afterEvent)
		if m.checkStoppedOrCancelParent() {
			return nil
		}
	}

	// 7. Action (before stateEntered=true so Stop inside Action does not run OnExit without OnEnter)
	enterT := Transition[S, E]{
		From:    cur,
		To:      to,
		Event:   ev,
		Gen:     nextGen,
		machine: m,
	}
	if matched.action != nil {
		matched.action(enterT)
		if m.checkStoppedOrCancelParent() {
			return nil
		}
	}

	// 8. OnEnter(ctx, t)
	m.opMu.Lock()
	if m.stopped.Load() || m.parentCtx.Err() != nil {
		parentCanceled := !m.stopped.Load() && m.parentCtx.Err() != nil
		m.opMu.Unlock()
		if parentCanceled {
			m.Stop()
		}
		return nil
	}
	m.stateEntered = true
	m.opMu.Unlock()

	for i, fn := range toSpec.onEnter {
		if i > 0 && m.checkStoppedOrCancelParent() {
			return nil
		}
		fn(nextCtx, enterT)
	}
	if !m.checkStoppedOrCancelParent() && m.onTransition != nil {
		m.onTransition(enterT)
	}
	return nil
}

// Stop halts the machine, stops any active After timer, cancels the current state's
// context, and runs OnExit hooks if the current state has been entered.
// Calling Stop multiple times is a no-op.
func (m *Machine[S, E]) Stop() {
	if !m.stopped.CompareAndSwap(false, true) {
		return
	}

	m.opMu.Lock()
	stopParent := m.stopParentWatch
	m.stopParentWatch = nil
	afterVoid := m.afterStopVoid
	afterBool := m.afterStopBool
	m.afterStopVoid = nil
	m.afterStopBool = nil
	cancel := m.takeStateCancel()

	runExitNow := false
	var cur S
	var curGen uint64
	if m.phase == phaseIdle && m.stateEntered {
		m.stateEntered = false
		runExitNow = true
		cur = m.cur
		curGen = m.gen.Load()
	}
	m.cond.Broadcast()
	m.opMu.Unlock()

	if stopParent != nil {
		stopParent()
	}
	if afterVoid != nil {
		afterVoid()
	}
	if afterBool != nil {
		afterBool()
	}
	if cancel != nil {
		cancel()
	}
	if m.stoppedSig != nil {
		m.stoppedSig.Set(true)
	}

	if runExitNow {
		m.runExitHooks(cur, cur, curGen)
	}
}

func (m *Machine[S, E]) runExitHooks(from, to S, gen uint64) {
	spec := m.def.states[from]
	if len(spec.onExit) == 0 {
		return
	}
	exitT := Transition[S, E]{
		From:    from,
		To:      to,
		Gen:     gen,
		machine: m,
	}
	for _, fn := range spec.onExit {
		fn(exitT)
	}
}

// Called with opMu held. Cancel outside the lock.
func (m *Machine[S, E]) takeStateCancel() context.CancelFunc {
	cancel := m.stateCancel
	m.stateCtx = nil
	m.stateCancel = nil
	return cancel
}

func (m *Machine[S, E]) cancelStateContext() {
	m.opMu.Lock()
	cancel := m.takeStateCancel()
	m.opMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Machine[S, E]) enqueueIfGen(gen uint64, ev E) {
	m.opMu.Lock()
	if m.stopped.Load() || m.gen.Load() != gen {
		m.opMu.Unlock()
		return
	}
	if m.phase == phaseTransitioning {
		if m.queuedCount >= m.maxQueuedSteps {
			m.queueLimitHit = true
		} else {
			m.queuedCount++
			m.queue = append(m.queue, ev)
		}
		m.opMu.Unlock()
		return
	}
	m.opMu.Unlock()
	_, _ = m.SendIfGen(gen, ev)
}

func (m *Machine[S, E]) startAfter(gen uint64, d time.Duration, ev E) {
	m.opMu.Lock()
	if m.stopped.Load() || m.gen.Load() != gen {
		m.opMu.Unlock()
		return
	}
	m.opMu.Unlock()

	var registering atomic.Bool
	registering.Store(true)
	fire := func() {
		if registering.Load() {
			m.enqueueIfGen(gen, ev)
			return
		}
		_, _ = m.SendIfGen(gen, ev)
	}

	if m.clock != nil {
		stop := m.clock.AfterFunc(d, fire)
		registering.Store(false)
		m.opMu.Lock()
		if m.stopped.Load() || m.gen.Load() != gen {
			m.opMu.Unlock()
			stop()
			return
		}
		m.afterStopBool = stop
		m.afterStopVoid = nil
		m.opMu.Unlock()
		return
	}
	if m.uiCtx != nil {
		cancel := m.uiCtx.After(d, fire)
		registering.Store(false)
		m.opMu.Lock()
		if m.stopped.Load() || m.gen.Load() != gen {
			m.opMu.Unlock()
			cancel()
			return
		}
		m.afterStopVoid = cancel
		m.afterStopBool = nil
		m.opMu.Unlock()
		return
	}
	stop := (realClock{}).AfterFunc(d, fire)
	registering.Store(false)
	m.opMu.Lock()
	if m.stopped.Load() || m.gen.Load() != gen {
		m.opMu.Unlock()
		stop()
		return
	}
	m.afterStopBool = stop
	m.afterStopVoid = nil
	m.opMu.Unlock()
}

func (m *Machine[S, E]) evalEdges(edges []compiledEdge[S, E]) *compiledEdge[S, E] {
	for i := range edges {
		g := edges[i].guard
		if g == nil {
			return &edges[i]
		}
		if m.evalGuard(g, true) {
			return &edges[i]
		}
	}
	return nil
}

func (m *Machine[S, E]) evalGuard(fn func() bool, untracked bool) bool {
	m.opMu.Lock()
	m.guardDepth++
	hasSig := m.uiCtx != nil || m.stateSig != nil
	m.opMu.Unlock()
	defer func() {
		m.opMu.Lock()
		m.guardDepth--
		if m.guardDepth == 0 && m.phase == phaseIdle {
			m.cond.Broadcast()
		}
		m.opMu.Unlock()
	}()
	if untracked && hasSig {
		return ui.Untrack(fn)
	}
	return fn()
}

func (m *Machine[S, E]) ensureStateSig() *ui.Signal[S] {
	m.opMu.Lock()
	sig := m.stateSig
	if sig == nil {
		sig = ui.NewSignal(m.cur)
		m.stateSig = sig
	}
	m.opMu.Unlock()
	return sig
}

func (m *Machine[S, E]) ensureSelector() *ui.Selector[S] {
	sig := m.ensureStateSig()
	m.opMu.Lock()
	sel := m.selector
	m.opMu.Unlock()
	if sel != nil {
		return sel
	}
	newSel := ui.NewSelector[S](sig)
	m.opMu.Lock()
	if m.selector == nil {
		m.selector = newSel
	}
	sel = m.selector
	m.opMu.Unlock()
	return sel
}

// State returns a read-only reactive reader for the machine's current state.
func (m *Machine[S, E]) State() ui.Reader[S] {
	return m.reader
}

// Current returns the current state and subscribes the active reactive computation.
func (m *Machine[S, E]) Current() S {
	return m.ensureStateSig().Get()
}

// Peek returns the current state without subscribing. Safe to call concurrently in headless mode.
func (m *Machine[S, E]) Peek() S {
	m.opMu.Lock()
	cur := m.cur
	m.opMu.Unlock()
	return cur
}

// Is reactively reports whether the machine is currently in state s using an O(1) ui.Selector.
func (m *Machine[S, E]) Is(s S) bool {
	return m.ensureSelector().Is(s)
}

// Can reactively reports whether ev can currently trigger a transition, subscribing
// to both the current state and any signals read by matching Guard predicates.
// In UI-bound machines (UseMachine / UIContext != nil), Can also reactively tracks Stop().
func (m *Machine[S, E]) Can(ev E) bool {
	if m.stoppedSig != nil && m.stoppedSig.Get() {
		return false
	}
	if m.stopped.Load() || m.parentCtx.Err() != nil {
		return false
	}
	m.opMu.Lock()
	sig := m.stateSig
	cur := m.cur
	m.opMu.Unlock()
	if sig != nil {
		cur = sig.Get()
	}
	edges := m.def.edges[edgeKey[S, E]{from: cur, event: ev}]
	if len(edges) == 0 {
		return false
	}
	for i := range edges {
		g := edges[i].guard
		if g == nil || m.evalGuard(g, false) {
			return true
		}
	}
	return false
}

// Gen returns the monotonic state-entry generation counter.
func (m *Machine[S, E]) Gen() uint64 {
	return m.gen.Load()
}
