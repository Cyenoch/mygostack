package fsm_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Cyenoch/mygostack/fsm"
	"github.com/egoist/mygo/ui"
)

type testState int

const (
	stIdle testState = iota
	stLoading
	stReady
	stError
	stTimedOut
	stDone
	stOrphan
)

func (s testState) String() string {
	switch s {
	case stIdle:
		return "Idle"
	case stLoading:
		return "Loading"
	case stReady:
		return "Ready"
	case stError:
		return "Error"
	case stTimedOut:
		return "TimedOut"
	case stDone:
		return "Done"
	case stOrphan:
		return "Orphan"
	default:
		return "Unknown"
	}
}

type testEvent int

const (
	evStart testEvent = iota
	evSuccess
	evFail
	evTimeout
	evReset
	evPing
	evFinish
)

func (e testEvent) String() string {
	switch e {
	case evStart:
		return "Start"
	case evSuccess:
		return "Success"
	case evFail:
		return "Fail"
	case evTimeout:
		return "Timeout"
	case evReset:
		return "Reset"
	case evPing:
		return "Ping"
	case evFinish:
		return "Finish"
	default:
		return "Unknown"
	}
}

func assertTesterClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", got)
	}
}

func TestBuilderValidationAndInspection(t *testing.T) {
	t.Run("undeclared target fails Build and panics MustBuild", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).On(evStart, stLoading)
		if _, err := b.Build(); err == nil {
			t.Fatal("expected error for undeclared target state")
		}
		defer func() {
			if recover() == nil {
				t.Fatal("expected MustBuild to panic on invalid definition")
			}
		}()
		b.MustBuild()
	})

	t.Run("duplicate unguarded edges rejected", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).
			On(evStart, stReady)
		b.State(stLoading)
		b.State(stReady)
		if _, err := b.Build(); err == nil {
			t.Fatal("expected error for duplicate unguarded edges")
		}
	})

	t.Run("unguarded edge followed by guarded edge rejected", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).
			On(evStart, stReady).Guard(func() bool { return true })
		b.State(stLoading)
		b.State(stReady)
		if _, err := b.Build(); err == nil {
			t.Fatal("expected error for shadowed guarded edge")
		}
	})

	t.Run("duplicate or negative After rejected", func(t *testing.T) {
		dup := fsm.New[testState, testEvent](stIdle)
		dup.State(stIdle).
			After(time.Second, evTimeout).
			After(2*time.Second, evReset)
		if _, err := dup.Build(); err == nil {
			t.Fatal("expected error for duplicate After")
		}

		neg := fsm.New[testState, testEvent](stIdle)
		neg.State(stIdle).After(-time.Millisecond, evTimeout)
		if _, err := neg.Build(); err == nil {
			t.Fatal("expected error for negative After duration")
		}
	})

	t.Run("def is immutable if builder is mutated after Build", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stIdle)
		start := b.State(stIdle).On(evStart, stLoading)
		b.State(stLoading)
		def := b.MustBuild()

		// Mutate builder after Build.
		start.Guard(func() bool { return false })
		b.State(stOrphan)
		b.State(stLoading).On(evReset, stIdle)
		if got := def.UnreachableStates(); len(got) != 0 {
			t.Fatalf("expected no unreachable states in built Def, got %v", got)
		}
		m := fsm.Start(def)
		if err := m.Send(evStart); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if err := m.Send(evReset); !errors.Is(err, fsm.ErrInvalidTransition) {
			t.Fatalf("builder mutation leaked into built Def: %v", err)
		}
	})

	t.Run("UnreachableStates and Mermaid", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).
			OnInternal(evPing)
		b.State(stLoading).
			On(evSuccess, stReady).
			On(evFail, stError)
		b.State(stReady)
		b.State(stError).On(evReset, stIdle)
		b.State(stOrphan)
		b.State(stDone).On(evFinish, stOrphan)
		def := b.MustBuild()

		got := def.UnreachableStates()
		want := []testState{stOrphan, stDone}
		if !slices.Equal(got, want) {
			t.Fatalf("UnreachableStates() = %v, want %v", got, want)
		}

		diagram := def.Mermaid(testState.String, testEvent.String)
		for _, sub := range []string{
			"stateDiagram-v2",
			"[*] --> Idle",
			"Idle --> Loading: Start",
			"Idle --> Idle: Ping (internal)",
			"Loading --> Ready: Success",
			"Error --> Idle: Reset",
			"Done --> Orphan: Finish",
		} {
			if !strings.Contains(diagram, sub) {
				t.Fatalf("Mermaid diagram missing %q:\n%s", sub, diagram)
			}
		}

		// Isolated unreachable state still rendered.
		iso := fsm.New[testState, testEvent](stIdle)
		iso.State(stIdle)
		iso.State(stOrphan)
		isolated := iso.MustBuild().Mermaid(nil, nil)
		if !strings.Contains(isolated, "stateDiagram-v2") {
			t.Fatalf("unexpected Mermaid output: %s", isolated)
		}
	})
}

func TestFluentEdgeSurvivesGrowth(t *testing.T) {
	type transition = fsm.Transition[testState, testEvent]
	clk := fsm.NewManualClock(time.Time{})
	var trace []string
	enter := func(context.Context, transition) { trace = append(trace, "enter") }
	timeout := func(transition) { trace = append(trace, "timeout") }
	pingAction := func(transition) { trace = append(trace, "ping") }
	enabled, ready := false, false
	isReady := func() bool { return ready }
	b := fsm.New[testState, testEvent](stLoading)
	ping := b.State(stLoading).OnEnter(enter).After(time.Second, evTimeout).
		On(evTimeout, stTimedOut).Guard(isReady).Action(timeout).
		OnInternal(evPing).Guard(func() bool { return enabled }).Action(pingAction)
	b.State(stTimedOut)
	for i := range 128 {
		ping.OnInternal(evFinish + testEvent(i))
	}
	ping.Guard(func() bool {
		if !enabled {
			t.Fatal("second guard ran after first rejected ping")
		}
		return ready
	}).Action(func(transition) { trace = append(trace, "second") })
	m := fsm.Start(b.MustBuild(), fsm.MachineOptions[testState, testEvent]{Clock: clk})
	defer m.Stop()
	if err := m.Send(evPing); !errors.Is(err, fsm.ErrGuardRejected) {
		t.Fatalf("first guard should reject ping, got %v", err)
	}
	enabled = true
	if err := m.Send(evPing); !errors.Is(err, fsm.ErrGuardRejected) {
		t.Fatalf("second guard should reject ping, got %v", err)
	}
	ready = true
	if err := m.Send(evPing); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if m.Peek() != stTimedOut || !slices.Equal(trace, []string{"enter", "ping", "second", "timeout"}) {
		t.Fatalf("state=%v trace=%v", m.Peek(), trace)
	}
}

func TestRepeatedStateMergesHooksAndEdges(t *testing.T) {
	type transition = fsm.Transition[testState, testEvent]
	var trace []string
	b := fsm.New[testState, testEvent](stIdle)
	b.State(stIdle).OnEnter(func(context.Context, transition) { trace = append(trace, "first") }).
		OnInternal(evPing).Action(func(transition) { trace = append(trace, "ping") })
	b.State(stIdle).OnEnter(func(context.Context, transition) { trace = append(trace, "second") }).
		OnExit(func(transition) { trace = append(trace, "exit") }).On(evStart, stLoading)
	b.State(stLoading)
	m := fsm.Start(b.MustBuild())
	defer m.Stop()
	if err := m.Send(evPing); err != nil {
		t.Fatal(err)
	}
	if err := m.Send(evStart); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(trace, []string{"first", "second", "ping", "exit"}) {
		t.Fatalf("merged state callbacks = %v", trace)
	}
}

func TestExtraMachineOptionsRejectedBeforeStartup(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(*fsm.Def[testState, testEvent], ...fsm.MachineOptions[testState, testEvent]) *fsm.Machine[testState, testEvent]
	}{
		{"Start", fsm.Start[testState, testEvent]},
		{"UseMachine", fsm.UseMachine[testState, testEvent]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clk := fsm.NewManualClock(time.Time{})
			entered := false
			b := fsm.New[testState, testEvent](stIdle)
			b.State(stIdle).
				After(time.Second, evTimeout).
				OnEnter(func(context.Context, fsm.Transition[testState, testEvent]) { entered = true })
			def := b.MustBuild()
			opt := fsm.MachineOptions[testState, testEvent]{Clock: clk}
			defer func() {
				if got := recover(); got != "fsm: expected at most one MachineOptions" {
					t.Errorf("unexpected panic: %v", got)
				}
				if entered || clk.Pending() != 0 {
					t.Errorf("started with invalid options: entered=%v timers=%d", entered, clk.Pending())
				}
			}()
			tc.start(def, opt, opt)
		})
	}
}

func TestAtomicLifecycleOrderAndGuards(t *testing.T) {
	var trace []string
	allow := false
	var idleCtx, loadingCtx context.Context
	var idleCtxErrAtExit error
	var stateAtExit testState
	var stateAtAction testState
	var ctxErrAtAction error

	var m *fsm.Machine[testState, testEvent]
	b := fsm.New[testState, testEvent](stIdle)
	b.State(stIdle).
		OnEnter(func(ctx context.Context, t fsm.Transition[testState, testEvent]) {
			idleCtx = ctx
			trace = append(trace, "enter:Idle")
		}).
		OnExit(func(t fsm.Transition[testState, testEvent]) {
			idleCtxErrAtExit = idleCtx.Err()
			stateAtExit = m.Peek()
			trace = append(trace, "exit:Idle")
		}).
		On(evStart, stLoading).
		Guard(func() bool {
			trace = append(trace, "guard:guarded")
			return allow
		}).
		Action(func(t fsm.Transition[testState, testEvent]) {
			stateAtAction = m.Peek()
			ctxErrAtAction = idleCtx.Err()
			trace = append(trace, "action:Loading")
		}).
		On(evStart, stError).
		Guard(func() bool {
			trace = append(trace, "guard:fallback")
			return false
		})
	b.State(stLoading).
		OnEnter(func(ctx context.Context, t fsm.Transition[testState, testEvent]) {
			loadingCtx = ctx
			trace = append(trace, "enter:Loading")
		})
	b.State(stError)
	def := b.MustBuild()

	var transitions []fsm.Transition[testState, testEvent]
	var rejected []fsm.TransitionError[testState, testEvent]
	m = fsm.Start(def, fsm.MachineOptions[testState, testEvent]{
		OnTransition: func(tr fsm.Transition[testState, testEvent]) {
			transitions = append(transitions, tr)
			trace = append(trace, "onTransition")
		},
		OnRejected: func(te fsm.TransitionError[testState, testEvent]) {
			rejected = append(rejected, te)
		},
	})

	if m.Gen() != 1 || m.Peek() != stIdle {
		t.Fatalf("initial state/gen = (%v, %d), want (Idle, 1)", m.Peek(), m.Gen())
	}

	// Guard rejected.
	err := m.Send(evStart)
	if !errors.Is(err, fsm.ErrGuardRejected) {
		t.Fatalf("expected ErrGuardRejected, got %v", err)
	}
	var te *fsm.TransitionError[testState, testEvent]
	if !errors.As(err, &te) || te.From != stIdle || te.Event != evStart {
		t.Fatalf("unexpected TransitionError: %#v", te)
	}
	if len(rejected) != 1 || !errors.Is(rejected[0].Cause, fsm.ErrGuardRejected) {
		t.Fatalf("unexpected OnRejected calls: %+v", rejected)
	}
	if idleCtx.Err() != nil || m.Gen() != 1 {
		t.Fatal("rejected transition altered context or generation")
	}

	// Invalid transition.
	err = m.Send(evSuccess)
	if !errors.Is(err, fsm.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition, got %v", err)
	}
	if len(rejected) != 2 || !errors.Is(rejected[1].Cause, fsm.ErrInvalidTransition) {
		t.Fatalf("unexpected OnRejected calls: %+v", rejected)
	}

	// Accepted transition.
	trace = nil
	allow = true
	if err := m.Send(evStart); err != nil {
		t.Fatalf("unexpected Send error: %v", err)
	}

	wantTrace := []string{
		"guard:guarded",
		"exit:Idle",
		"action:Loading",
		"enter:Loading",
		"onTransition",
	}
	if !slices.Equal(trace, wantTrace) {
		t.Fatalf("lifecycle trace = %v, want %v", trace, wantTrace)
	}
	if !errors.Is(idleCtxErrAtExit, context.Canceled) {
		t.Fatalf("prevStateCtx was not canceled before OnExit: %v", idleCtxErrAtExit)
	}
	if stateAtExit != stIdle {
		t.Fatalf("state during OnExit = %v, want Idle", stateAtExit)
	}
	if stateAtAction != stLoading || !errors.Is(ctxErrAtAction, context.Canceled) {
		t.Fatalf("stateAtAction=%v, ctxErrAtAction=%v", stateAtAction, ctxErrAtAction)
	}
	if loadingCtx == nil || loadingCtx.Err() != nil || m.Gen() != 2 {
		t.Fatalf("new stateCtx/gen invalid: err=%v gen=%d", loadingCtx.Err(), m.Gen())
	}
	if len(transitions) != 1 || transitions[0].From != stIdle || transitions[0].To != stLoading || transitions[0].Gen != 2 {
		t.Fatalf("unexpected OnTransition record: %+v", transitions)
	}
}

func TestOnInternalPreservesContextGenAndTimer(t *testing.T) {
	clk := fsm.NewManualClock(time.Unix(0, 0))
	var enterCount, exitCount, actionCount int
	var activeCtx context.Context

	b := fsm.New[testState, testEvent](stLoading)
	b.State(stLoading).
		OnEnter(func(ctx context.Context, _ fsm.Transition[testState, testEvent]) {
			enterCount++
			activeCtx = ctx
		}).
		OnExit(func(_ fsm.Transition[testState, testEvent]) {
			exitCount++
		}).
		After(100*time.Millisecond, evTimeout).
		OnInternal(evPing).Action(func(tr fsm.Transition[testState, testEvent]) {
		actionCount++
		if !tr.Internal || tr.From != stLoading || tr.To != stLoading || tr.Gen != 1 {
			t.Fatalf("unexpected internal transition: %+v", tr)
		}
	}).
		On(evTimeout, stTimedOut)
	b.State(stTimedOut)
	def := b.MustBuild()

	m := fsm.Start(def, fsm.MachineOptions[testState, testEvent]{Clock: clk})
	defer m.Stop()

	clk.Advance(60 * time.Millisecond)
	if err := m.Send(evPing); err != nil {
		t.Fatalf("internal send failed: %v", err)
	}
	if enterCount != 1 || exitCount != 0 || actionCount != 1 {
		t.Fatalf("counts = (enter=%d, exit=%d, action=%d), want (1, 0, 1)", enterCount, exitCount, actionCount)
	}
	if activeCtx.Err() != nil || m.Gen() != 1 || m.Peek() != stLoading {
		t.Fatalf("OnInternal disturbed ctx/gen/state: err=%v gen=%d state=%v", activeCtx.Err(), m.Gen(), m.Peek())
	}

	// Remaining 40ms should still trigger the original After timer (not reset by OnInternal).
	clk.Advance(40 * time.Millisecond)
	if m.Peek() != stTimedOut || activeCtx.Err() == nil {
		t.Fatalf("expected timeout after 100ms total; state=%v ctxErr=%v", m.Peek(), activeCtx.Err())
	}
}

func TestExternalSelfTransitionRestartsContextGenAndTimer(t *testing.T) {
	clk := fsm.NewManualClock(time.Unix(0, 0))
	var enters, exits int
	var ctx1, ctx2 context.Context

	b := fsm.New[testState, testEvent](stLoading)
	b.State(stLoading).
		OnEnter(func(ctx context.Context, tr fsm.Transition[testState, testEvent]) {
			enters++
			if tr.Gen == 1 {
				ctx1 = ctx
			} else {
				ctx2 = ctx
			}
		}).
		OnExit(func(_ fsm.Transition[testState, testEvent]) {
			exits++
		}).
		After(100*time.Millisecond, evTimeout).
		On(evReset, stLoading).
		On(evTimeout, stTimedOut)
	b.State(stTimedOut)
	def := b.MustBuild()

	m := fsm.Start(def, fsm.MachineOptions[testState, testEvent]{Clock: clk})
	defer m.Stop()

	clk.Advance(70 * time.Millisecond)
	if err := m.Send(evReset); err != nil {
		t.Fatalf("external self-transition failed: %v", err)
	}
	if enters != 2 || exits != 1 || m.Gen() != 2 {
		t.Fatalf("enters=%d exits=%d gen=%d, want (2, 1, 2)", enters, exits, m.Gen())
	}
	if ctx1.Err() == nil || ctx2.Err() != nil {
		t.Fatalf("ctx1.Err=%v ctx2.Err=%v", ctx1.Err(), ctx2.Err())
	}

	// Old 100ms timer was canceled and restarted: at +50ms (120ms total) still in Loading.
	clk.Advance(50 * time.Millisecond)
	if m.Peek() != stLoading {
		t.Fatalf("expected timer reset to keep Loading at +50ms, got %v", m.Peek())
	}
	clk.Advance(50 * time.Millisecond)
	if m.Peek() != stTimedOut {
		t.Fatalf("expected TimedOut at +100ms after reset, got %v", m.Peek())
	}
}

func TestLeavingStateCancelsGoroutineAndStopIsIdempotent(t *testing.T) {
	workerCanceled := make(chan struct{})
	workerStarted := make(chan struct{})
	var exitCount int

	b := fsm.New[testState, testEvent](stLoading)
	b.State(stLoading).
		OnEnter(func(ctx context.Context, _ fsm.Transition[testState, testEvent]) {
			close(workerStarted)
			go func() {
				<-ctx.Done()
				close(workerCanceled)
			}()
		}).
		OnExit(func(_ fsm.Transition[testState, testEvent]) {
			exitCount++
		}).
		On(evSuccess, stReady)
	b.State(stReady)
	def := b.MustBuild()

	m := fsm.Start(def)
	<-workerStarted
	if err := m.Send(evSuccess); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	<-workerCanceled

	if exitCount != 1 {
		t.Fatalf("exitCount = %d, want 1", exitCount)
	}

	// Calling Stop multiple times only runs current state's OnExit once.
	m.Stop()
	m.Stop()
	if err := m.Send(evSuccess); !errors.Is(err, fsm.ErrStopped) {
		t.Fatalf("expected ErrStopped after Stop, got %v", err)
	}
}

func TestParentContextCancellation(t *testing.T) {
	parentCtx, cancel := context.WithCancel(t.Context())
	var stateCtx context.Context
	exitedCh := make(chan struct{})

	b := fsm.New[testState, testEvent](stIdle)
	b.State(stIdle).
		OnEnter(func(ctx context.Context, _ fsm.Transition[testState, testEvent]) {
			stateCtx = ctx
		}).
		OnExit(func(_ fsm.Transition[testState, testEvent]) {
			close(exitedCh)
		})
	def := b.MustBuild()

	m := fsm.Start(def, fsm.MachineOptions[testState, testEvent]{
		ParentContext: parentCtx,
	})

	cancel()
	if stateCtx.Err() == nil {
		t.Fatal("expected stateCtx to be canceled when ParentContext cancels")
	}
	<-exitedCh
	if err := m.Send(evStart); !errors.Is(err, fsm.ErrStopped) {
		t.Fatalf("expected ErrStopped after parent cancellation, got %v", err)
	}

	// Already-canceled parent at Start.
	enteredAfterCancel := false
	b2 := fsm.New[testState, testEvent](stIdle)
	b2.State(stIdle).
		OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
			enteredAfterCancel = true
		})
	def2 := b2.MustBuild()
	m2 := fsm.Start(def2, fsm.MachineOptions[testState, testEvent]{ParentContext: parentCtx})
	if enteredAfterCancel {
		t.Fatal("OnEnter should not run when ParentContext is already canceled")
	}
	if err := m2.Send(evStart); !errors.Is(err, fsm.ErrStopped) {
		t.Fatalf("expected ErrStopped on already-canceled parent, got %v", err)
	}
}

func TestReentrancyGuardAndMicroQueue(t *testing.T) {
	t.Run("Send inside Guard returns ErrReentrantGuard", func(t *testing.T) {
		var m *fsm.Machine[testState, testEvent]
		var guardErr error

		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).Guard(func() bool {
			guardErr = m.Send(evReset)
			return true
		})
		b.State(stLoading)
		def := b.MustBuild()

		m = fsm.Start(def)
		if !m.Can(evStart) {
			t.Fatal("expected Can(evStart) to return true")
		}
		if !errors.Is(guardErr, fsm.ErrReentrantGuard) {
			t.Fatalf("Can guardErr = %v, want ErrReentrantGuard", guardErr)
		}
		guardErr = nil
		if err := m.Send(evStart); err != nil {
			t.Fatalf("outer Send failed: %v", err)
		}
		if !errors.Is(guardErr, fsm.ErrReentrantGuard) {
			t.Fatalf("Send guardErr = %v, want ErrReentrantGuard", guardErr)
		}
	})

	t.Run("OnEnter and Action synchronous Send uses FIFO micro-queue", func(t *testing.T) {
		var order []string
		var m *fsm.Machine[testState, testEvent]

		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).Action(func(_ fsm.Transition[testState, testEvent]) {
			order = append(order, "action:start")
			if err := m.Send(evSuccess); err != nil {
				t.Fatalf("Action Send failed: %v", err)
			}
			order = append(order, "action:afterSend")
		})
		b.State(stLoading).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				order = append(order, "enter:Loading:beforeSend")
				if err := m.Send(evFinish); err != nil {
					t.Fatalf("OnEnter Send failed: %v", err)
				}
				order = append(order, "enter:Loading:afterSend")
			}).
			On(evSuccess, stReady)
		b.State(stReady).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				order = append(order, "enter:Ready")
			}).
			On(evFinish, stDone)
		b.State(stDone).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				order = append(order, "enter:Done")
			})
		def := b.MustBuild()

		m = fsm.Start(def)
		if err := m.Send(evStart); err != nil {
			t.Fatalf("Send failed: %v", err)
		}

		want := []string{
			"action:start",
			"action:afterSend",
			"enter:Loading:beforeSend",
			"enter:Loading:afterSend",
			"enter:Ready",
			"enter:Done",
		}
		if !slices.Equal(order, want) {
			t.Fatalf("execution order = %v, want %v", order, want)
		}
		if m.Peek() != stDone {
			t.Fatalf("final state = %v, want Done", m.Peek())
		}
	})

	t.Run("infinite OnEnter loop returns ErrMaxQueuedSteps", func(t *testing.T) {
		var m *fsm.Machine[testState, testEvent]
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				if m != nil {
					_ = m.Send(evStart)
				}
			})
		b.State(stLoading).
			On(evReset, stIdle).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				_ = m.Send(evReset)
			})
		def := b.MustBuild()

		m = fsm.Start(def, fsm.MachineOptions[testState, testEvent]{MaxQueuedSteps: 10})
		err := m.Send(evStart)
		if !errors.Is(err, fsm.ErrMaxQueuedSteps) {
			t.Fatalf("expected ErrMaxQueuedSteps, got %v", err)
		}
	})
}

func TestRunNilAsyncWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).On(evStart, stLoading).Action(func(tr fsm.Transition[testState, testEvent]) {
			tr.Run(nil)
		})
		b.State(stLoading)
		m := fsm.Start(b.MustBuild())
		defer m.Stop()
		m.Run(nil)
		synctest.Wait()
		if err := m.Send(evStart); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if m.Peek() != stLoading {
			t.Fatal(m.Peek())
		}
	})
}

func TestWizardRunCancelsAndDropsStaleResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan context.Context, 2)
		release := make(chan struct{})
		verify := func(ctx context.Context) testEvent {
			started <- ctx
			<-release
			return evSuccess
		}
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).On(evStart, stLoading).Action(func(tr fsm.Transition[testState, testEvent]) {
			tr.Run(verify)
		})
		b.State(stLoading).On(evReset, stIdle).On(evSuccess, stReady)
		b.State(stReady)
		tt := ui.NewTester(func() {
			m := fsm.UseMachine(b.MustBuild())
			ui.Button("Next").OnClick(func() { _ = m.Send(evStart) })
			ui.Button("Back").OnClick(func() { _ = m.Send(evReset) })
			ui.Text(func() string { return m.Current().String() })
		}, 300, 200)
		click := func(label string) {
			t.Helper()
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
		}
		click("Next")
		old := <-started
		click("Back")
		click("Next")
		fresh := <-started
		if old.Err() == nil || fresh.Err() != nil {
			t.Fatal(old.Err(), fresh.Err())
		}
		tt.Close()
		close(release)
		synctest.Wait()
		if fresh.Err() == nil {
			t.Fatal("unmount left verification running")
		}
	})
}

func TestRunDropsAlreadyPostedWizardEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var entered context.Context
		b := fsm.New[testState, testEvent](stLoading)
		b.State(stLoading).OnEnter(func(ctx context.Context, _ fsm.Transition[testState, testEvent]) {
			entered = ctx
		}).On(evReset, stLoading).On(evSuccess, stReady)
		b.State(stReady)
		var machine *fsm.Machine[testState, testEvent]
		tt := ui.NewTester(func() { machine = fsm.UseMachine(b.MustBuild()) }, 300, 200)
		defer tt.Close()
		work := func(ctx context.Context) testEvent {
			if ctx != entered {
				t.Error("worker lost entry context")
			}
			return evSuccess
		}
		machine.Run(work)
		synctest.Wait()
		if err := machine.Send(evReset); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if machine.Peek() != stLoading {
			t.Fatal("posted event advanced the next entry")
		}
		machine.Run(work)
		synctest.Wait()
		tt.Frame()
		if machine.Peek() != stReady {
			t.Fatal("current event did not advance wizard")
		}
	})
}

func TestRunContextHeadlessReentry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := fsm.New[testState, testEvent](stLoading)
		b.State(stLoading).On(evReset, stLoading).On(evSuccess, stReady)
		b.State(stReady)
		m := fsm.Start(b.MustBuild())
		defer m.Stop()
		for range 20 {
			m.Run(func(ctx context.Context) testEvent {
				<-ctx.Done()
				return evSuccess
			})
			if err := m.Send(evReset); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if m.Peek() != stLoading {
			t.Fatal("stale worker advanced wizard")
		}
		m.Run(func(context.Context) testEvent { return evSuccess })
		synctest.Wait()
		if m.Peek() != stReady {
			t.Fatal("current worker result missing")
		}
	})
}

func TestPostSendStaleGenerationAndAfterInTester(t *testing.T) {
	t.Run("Transition.PostSend drops stale generation and delivers active generation", func(t *testing.T) {
		var m *fsm.Machine[testState, testEvent]
		var staleT fsm.Transition[testState, testEvent]
		var rejected int

		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).On(evStart, stLoading)
		b.State(stLoading).
			OnEnter(func(_ context.Context, tr fsm.Transition[testState, testEvent]) {
				if tr.Gen == 2 {
					staleT = tr
				}
			}).
			On(evReset, stIdle).
			On(evSuccess, stReady)
		b.State(stReady)
		def := b.MustBuild()

		tt := ui.NewTester(func() {
			m = fsm.UseMachine(def, fsm.MachineOptions[testState, testEvent]{
				OnRejected: func(_ fsm.TransitionError[testState, testEvent]) {
					rejected++
				},
			})
			ui.Text(func() string { return m.Current().String() })
		}, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		if err := m.Send(evStart); err != nil {
			t.Fatalf("Start failed: %v", err)
		}
		if err := m.Send(evReset); err != nil {
			t.Fatalf("Reset failed: %v", err)
		}
		if err := m.Send(evStart); err != nil {
			t.Fatalf("second Start failed: %v", err)
		}

		// Now at Gen 4 in Loading. Firing staleT (Gen 2) from a goroutine must be ignored!
		done := make(chan struct{})
		go func() {
			staleT.PostSend(evSuccess)
			close(done)
		}()
		<-done
		tt.Frame()

		if m.Peek() != stLoading || m.Gen() != 4 || rejected != 0 {
			t.Fatalf("stale PostSend affected machine: state=%v gen=%d rejected=%d", m.Peek(), m.Gen(), rejected)
		}

		// Active generation PostSend succeeds.
		activeGen := m.Gen()
		done2 := make(chan struct{})
		go func() {
			// Verify SendIfGen rejects stale gen directly without OnRejected.
			if ok, err := m.SendIfGen(staleT.Gen, evSuccess); ok || err != nil {
				t.Errorf("SendIfGen(stale) = (%v, %v), want (false, nil)", ok, err)
			}
			m.PostSend(evSuccess)
			close(done2)
		}()
		<-done2
		tt.Frame()

		if m.Peek() != stReady || m.Gen() != activeGen+1 {
			t.Fatalf("active PostSend did not transition: state=%v gen=%d", m.Peek(), m.Gen())
		}
		if !tt.HasExactText("Ready") {
			t.Fatalf("expected UI text Ready, got %v", tt.Texts())
		}
	})

	t.Run("After driven by ui.Tester.Advance and canceled on exit", func(t *testing.T) {
		var m *fsm.Machine[testState, testEvent]
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).On(evStart, stLoading)
		b.State(stLoading).
			After(500*time.Millisecond, evTimeout).
			On(evTimeout, stTimedOut).
			On(evSuccess, stReady)
		b.State(stTimedOut)
		b.State(stReady)
		def := b.MustBuild()

		tt := ui.NewTester(func() {
			m = fsm.UseMachine(def)
			ui.Text(func() string { return m.Current().String() })
		}, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		// Enter Loading -> starts 500ms timer, then leave early at 200ms.
		_ = m.Send(evStart)
		tt.Advance(200 * time.Millisecond)
		if m.Peek() != stLoading {
			t.Fatalf("premature timeout at 200ms: %v", m.Peek())
		}
		_ = m.Send(evSuccess)
		tt.Advance(time.Second)
		if m.Peek() != stReady {
			t.Fatalf("canceled After timer still fired after leaving state: %v", m.Peek())
		}

		// Fresh instance where After actually expires.
		var m2 *fsm.Machine[testState, testEvent]
		tt2 := ui.NewTester(func() {
			m2 = fsm.UseMachine(def)
			ui.Text(func() string { return m2.Current().String() })
		}, 300, 200)
		defer tt2.Close()
		defer assertTesterClean(t, tt2)

		_ = m2.Send(evStart)
		// Tester.Advance ends with Frame(), which adds one 16ms refresh tick.
		tt2.Advance(450 * time.Millisecond)
		if m2.Peek() != stLoading {
			t.Fatalf("expected Loading before 500ms, got %v", m2.Peek())
		}
		tt2.Advance(40 * time.Millisecond)
		if m2.Peek() != stTimedOut || !tt2.HasExactText("TimedOut") {
			t.Fatalf("expected TimedOut at >=500ms, got state=%v texts=%v", m2.Peek(), tt2.Texts())
		}
	})
}

func TestReactiveDriversAndUseMachineCleanup(t *testing.T) {
	var mounted *ui.Signal[bool]
	var guardSig *ui.Signal[bool]
	var m *fsm.Machine[testState, testEvent]
	var exitCount int
	var ctxAfterUnmount context.Context
	var idleDraws, loadingDraws int

	b := fsm.New[testState, testEvent](stIdle)
	b.State(stIdle).
		OnEnter(func(ctx context.Context, _ fsm.Transition[testState, testEvent]) {
			ctxAfterUnmount = ctx
		}).
		OnExit(func(_ fsm.Transition[testState, testEvent]) {
			exitCount++
		}).
		After(time.Second, evTimeout).
		On(evTimeout, stTimedOut).
		On(evStart, stLoading).Guard(func() bool {
		return guardSig.Get()
	})
	b.State(stLoading).On(evTimeout, stTimedOut)
	b.State(stTimedOut)
	def := b.MustBuild()

	tt := ui.NewTester(func() {
		mounted = ui.NewSignal(true)
		guardSig = ui.NewSignal(false)
		ui.Show(mounted, func() {
			m = fsm.UseMachine(def)

			// Verify State() is strictly read-only ui.Reader[S] (not mutable *ui.Signal[S]).
			if _, ok := any(m.State()).(*ui.Signal[testState]); ok {
				t.Fatal("State() leaked mutable *ui.Signal")
			}

			ui.Text(func() string {
				idleDraws++
				if m.Is(stIdle) {
					return "is:idle"
				}
				return "not:idle"
			})
			ui.Text(func() string {
				loadingDraws++
				if m.Is(stLoading) {
					return "is:loading"
				}
				return "not:loading"
			})
			ui.Button("Submit").
				Disabled(func() bool { return !m.Can(evStart) }).
				OnClick(func() { _ = m.Send(evStart) })
		})
	}, 300, 200)
	defer tt.Close()
	defer assertTesterClean(t, tt)

	tt.Frame()
	if !tt.HasExactText("is:idle") || !tt.HasExactText("not:loading") {
		t.Fatalf("unexpected initial texts: %v", tt.Texts())
	}
	if idleDraws != 1 || loadingDraws != 1 {
		t.Fatalf("initial draws = (%d, %d), want (1, 1)", idleDraws, loadingDraws)
	}

	// Clicking disabled Submit button should do nothing while guardSig is false.
	_ = tt.Click("Submit")
	tt.Frame()
	if m.Peek() != stIdle {
		t.Fatalf("expected Idle while guard is false, got %v", m.Peek())
	}

	// Flip guardSig -> Can(evStart) reactively enables button!
	guardSig.Set(true)
	tt.Frame()
	if err := tt.Click("Submit"); err != nil {
		t.Fatalf("Click failed: %v", err)
	}
	tt.Frame()
	if m.Peek() != stLoading || !tt.HasExactText("not:idle") || !tt.HasExactText("is:loading") {
		t.Fatalf("expected Loading after click, state=%v texts=%v", m.Peek(), tt.Texts())
	}
	if idleDraws != 2 || loadingDraws != 2 {
		t.Fatalf("draws after Idle->Loading = (%d, %d), want (2, 2)", idleDraws, loadingDraws)
	}

	// Transition Loading -> TimedOut must NOT wake Is(stIdle)!
	if err := m.Send(evTimeout); err != nil {
		t.Fatalf("Send(evTimeout) failed: %v", err)
	}
	tt.Frame()
	if idleDraws != 2 || loadingDraws != 3 {
		t.Fatalf("Selector woke unrelated Is(stIdle): draws = (%d, %d), want (2, 3)", idleDraws, loadingDraws)
	}

	// Unmount via Show(false) stops machine & cancels ctx + timer.
	mounted.Set(false)
	tt.Frame()
	if exitCount != 1 {
		t.Fatalf("expected OnExit on unmount, exitCount=%d", exitCount)
	}
	if ctxAfterUnmount.Err() == nil {
		t.Fatal("expected stateCtx canceled on UseMachine unmount")
	}
	if tt.Timers() != 0 {
		t.Fatalf("expected 0 active timers after unmount, got %d", tt.Timers())
	}
	if err := m.Send(evStart); !errors.Is(err, fsm.ErrStopped) {
		t.Fatalf("expected ErrStopped after unmount, got %v", err)
	}
}

func TestSharedDefConcurrentInstances(t *testing.T) {
	b := fsm.New[testState, testEvent](stIdle)
	b.State(stIdle).On(evStart, stLoading)
	b.State(stLoading).
		OnInternal(evPing).
		On(evSuccess, stReady)
	b.State(stReady)
	def := b.MustBuild()

	// Multiple machines sharing the same immutable Def remain isolated.
	m1 := fsm.Start(def)
	m2 := fsm.Start(def)
	defer m1.Stop()
	defer m2.Stop()

	if err := m1.Send(evStart); err != nil {
		t.Fatalf("m1 Send failed: %v", err)
	}
	if m1.Peek() != stLoading || m2.Peek() != stIdle {
		t.Fatalf("shared Def leaked state between instances: m1=%v m2=%v", m1.Peek(), m2.Peek())
	}

	// Concurrent read-only Def inspection and concurrent PostSend from workers.
	var pings atomic.Int32
	var mUI *fsm.Machine[testState, testEvent]
	tt := ui.NewTester(func() {
		mUI = fsm.UseMachine(def, fsm.MachineOptions[testState, testEvent]{
			OnTransition: func(tr fsm.Transition[testState, testEvent]) {
				if tr.Internal && tr.Event == evPing {
					pings.Add(1)
				}
			},
		})
	}, 200, 100)
	defer tt.Close()
	defer assertTesterClean(t, tt)

	_ = mUI.Send(evStart)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if got := def.UnreachableStates(); len(got) != 0 {
				t.Errorf("unexpected unreachable states: %v", got)
			}
			if !strings.Contains(def.Mermaid(testState.String, testEvent.String), "Idle --> Loading: Start") {
				t.Error("unexpected Mermaid output")
			}
			mUI.PostSend(evPing)
		})
	}
	wg.Wait()
	tt.Frame()

	if pings.Load() != 16 {
		t.Fatalf("pings = %d, want 16", pings.Load())
	}
}

func TestRegressionRealClockAndConcurrentSendIfGen(t *testing.T) {
	t.Run("realClock After races safely with Send and Stop", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stLoading)
		b.State(stLoading).
			After(time.Millisecond, evTimeout).
			On(evTimeout, stTimedOut).
			On(evSuccess, stReady)
		b.State(stTimedOut)
		b.State(stReady)
		def := b.MustBuild()

		for i := range 20 {
			m := fsm.Start(def)
			if i%2 == 0 {
				_ = m.Send(evSuccess)
			} else {
				m.Stop()
			}
			m.Stop()
		}
	})

	t.Run("concurrent SendIfGen on active generation serializes without race", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).On(evStart, stLoading)
		b.State(stLoading)
		def := b.MustBuild()

		for range 20 {
			m := fsm.Start(def)
			gen := m.Gen()
			var wins atomic.Int32
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					ok, err := m.SendIfGen(gen, evStart)
					if err != nil {
						t.Errorf("unexpected error: %v", err)
					}
					if ok {
						wins.Add(1)
					}
				})
			}
			wg.Wait()
			if wins.Load() != 1 || m.Peek() != stLoading || m.Gen() != 2 {
				t.Fatalf("wins=%d state=%v gen=%d, want (1, Loading, 2)", wins.Load(), m.Peek(), m.Gen())
			}
			m.Stop()
		}
	})

	t.Run("synchronous immediate After clock does not overwrite successor timer", func(t *testing.T) {
		syncClk := immediateClock{}
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			After(0, evStart).
			On(evStart, stLoading)
		b.State(stLoading)
		def := b.MustBuild()

		m := fsm.Start(def, fsm.MachineOptions[testState, testEvent]{Clock: syncClk})
		defer m.Stop()
		if m.Peek() != stLoading {
			t.Fatalf("expected immediate After(0) to reach Loading, got %v", m.Peek())
		}
	})

	t.Run("concurrent ParentContext cancel with Start and Send", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			After(10*time.Millisecond, evTimeout).
			On(evTimeout, stTimedOut).
			On(evStart, stLoading)
		b.State(stLoading)
		b.State(stTimedOut)
		def := b.MustBuild()

		for range 20 {
			parentCtx, cancel := context.WithCancel(t.Context())
			m := fsm.Start(def, fsm.MachineOptions[testState, testEvent]{ParentContext: parentCtx})
			var wg sync.WaitGroup
			wg.Go(cancel)
			wg.Go(func() { _ = m.Send(evStart) })
			wg.Wait()
			m.Stop()
		}
	})
}

type immediateClock struct{}

func (immediateClock) Now() time.Time { return time.Unix(0, 0) }
func (immediateClock) AfterFunc(_ time.Duration, fn func()) func() bool {
	fn()
	return func() bool { return false }
}

func TestRegressionParentCancelImmediateConsistency(t *testing.T) {
	parentCtx, cancel := context.WithCancel(t.Context())
	var exitCount atomic.Int32

	b := fsm.New[testState, testEvent](stIdle)
	b.State(stIdle).
		On(evStart, stLoading).
		OnExit(func(_ fsm.Transition[testState, testEvent]) {
			exitCount.Add(1)
		})
	b.State(stLoading)
	def := b.MustBuild()

	m := fsm.Start(def, fsm.MachineOptions[testState, testEvent]{ParentContext: parentCtx})
	cancel()

	// Immediately after cancel(), before any async AfterFunc goroutine runs:
	if m.Can(evStart) {
		t.Fatal("Can(evStart) must immediately return false after ParentContext cancel")
	}
	if err := m.Send(evStart); !errors.Is(err, fsm.ErrStopped) {
		t.Fatalf("expected immediate ErrStopped after ParentContext cancel, got %v", err)
	}
	if exitCount.Load() != 1 {
		t.Fatalf("expected OnExit once, got %d", exitCount.Load())
	}
}

func TestRegressionStopDuringStateSetAndActionAndOnEnter(t *testing.T) {
	t.Run("Stop during stateSig.Set aborts After, Action, OnEnter, OnExit and leaks 0 timers", func(t *testing.T) {
		var m *fsm.Machine[testState, testEvent]
		var actionRan, enterRan, exitRan bool

		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).Action(func(_ fsm.Transition[testState, testEvent]) {
			actionRan = true
		})
		b.State(stLoading).
			After(time.Second, evTimeout).
			On(evTimeout, stTimedOut).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				enterRan = true
			}).
			OnExit(func(_ fsm.Transition[testState, testEvent]) {
				exitRan = true
			})
		b.State(stTimedOut)
		def := b.MustBuild()

		tt := ui.NewTester(func() {
			m = fsm.UseMachine(def)
			ui.Watch(m.Current, func(v, _ testState) {
				if v == stLoading {
					m.Stop()
				}
			})
		}, 200, 100)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		tt.Frame()
		if err := m.Send(evStart); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		tt.Frame()

		if actionRan || enterRan || exitRan {
			t.Fatalf("unexpected callbacks after Stop in stateSig.Set: action=%v enter=%v exit=%v", actionRan, enterRan, exitRan)
		}
		if tt.Timers() != 0 {
			t.Fatalf("leaked %d timers after Stop in stateSig.Set", tt.Timers())
		}
	})

	t.Run("Stop inside Action stops timer and never runs OnEnter or OnExit", func(t *testing.T) {
		clk := fsm.NewManualClock(time.Unix(0, 0))
		var m *fsm.Machine[testState, testEvent]
		var enterRan, exitRan bool

		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).Action(func(_ fsm.Transition[testState, testEvent]) {
			m.Stop()
		})
		b.State(stLoading).
			After(time.Second, evTimeout).
			On(evTimeout, stTimedOut).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				enterRan = true
			}).
			OnExit(func(_ fsm.Transition[testState, testEvent]) {
				exitRan = true
			})
		b.State(stTimedOut)
		def := b.MustBuild()

		m = fsm.Start(def, fsm.MachineOptions[testState, testEvent]{Clock: clk})
		if err := m.Send(evStart); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if enterRan || exitRan {
			t.Fatalf("OnEnter/OnExit ran despite Stop in Action: enter=%v exit=%v", enterRan, exitRan)
		}
		if clk.Pending() != 0 {
			t.Fatalf("expected 0 pending timers, got %d", clk.Pending())
		}
	})

	t.Run("Stop inside OnEnter runs OnExit after OnEnter returns", func(t *testing.T) {
		var m *fsm.Machine[testState, testEvent]
		var trace []string

		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).On(evStart, stLoading)
		b.State(stLoading).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				trace = append(trace, "enter1")
				m.Stop()
				trace = append(trace, "afterStop")
			}).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				trace = append(trace, "enter2")
			}).
			OnExit(func(_ fsm.Transition[testState, testEvent]) {
				trace = append(trace, "exit")
			})
		def := b.MustBuild()

		m = fsm.Start(def)
		if err := m.Send(evStart); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		want := []string{"enter1", "afterStop", "exit"}
		if !slices.Equal(trace, want) {
			t.Fatalf("trace = %v, want %v", trace, want)
		}
	})
}

func TestRegressionOnExitPanicDoesNotStickState(t *testing.T) {
	var exitCount int
	b := fsm.New[testState, testEvent](stIdle)
	b.State(stIdle).
		On(evStart, stLoading).
		OnExit(func(_ fsm.Transition[testState, testEvent]) {
			exitCount++
			panic("boom in OnExit")
		})
	b.State(stLoading)
	def := b.MustBuild()

	m := fsm.Start(def)
	func() {
		defer func() { _ = recover() }()
		_ = m.Send(evStart)
	}()

	// Stop must not re-run the already-invoked OnExit and machine must not be stuck in phaseTransitioning.
	m.Stop()
	if exitCount != 1 {
		t.Fatalf("exitCount = %d, want 1", exitCount)
	}
	if err := m.Send(evStart); !errors.Is(err, fsm.ErrStopped) {
		t.Fatalf("expected ErrStopped after Stop, got %v", err)
	}
}

func TestRegressionUseMachineInitialOnEnterUntrackedAndReactiveCanStop(t *testing.T) {
	var m *fsm.Machine[testState, testEvent]
	var external *ui.Signal[int]
	var observed int

	b := fsm.New[testState, testEvent](stIdle)
	b.State(stIdle).
		OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
			observed = external.Get()
		}).
		On(evStart, stLoading)
	b.State(stLoading)
	def := b.MustBuild()

	tt := ui.NewTester(func() {
		external = ui.NewSignal(42)
		m = fsm.UseMachine(def)
		ui.Text(func() string {
			if m.Can(evStart) {
				return "can:yes"
			}
			return "can:no"
		})
	}, 200, 100)
	defer tt.Close()
	defer assertTesterClean(t, tt)

	tt.Frame()
	if observed != 42 || !tt.HasExactText("can:yes") {
		t.Fatalf("observed=%d texts=%v", observed, tt.Texts())
	}

	// Stopping the machine reactively updates m.Can(evStart) to false in UI bindings.
	m.Stop()
	tt.Frame()
	if !tt.HasExactText("can:no") {
		t.Fatalf("expected Can(evStart) to reactively flip to can:no on Stop, got %v", tt.Texts())
	}
}

func TestRegressionRound2CanDeadlockAndPhaseClobber(t *testing.T) {
	t.Run("Can guard finishing wakes waiting SendIfGen without deadlock", func(t *testing.T) {
		inGuard := make(chan struct{})
		releaseGuard := make(chan struct{})

		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).
			On(evStart, stLoading).Guard(func() bool {
			close(inGuard)
			<-releaseGuard
			return true
		}).
			On(evSuccess, stReady)
		b.State(stLoading)
		b.State(stReady)
		def := b.MustBuild()

		m := fsm.Start(def)
		defer m.Stop()
		gen := m.Gen()

		canDone := make(chan bool, 1)
		go func() {
			canDone <- m.Can(evStart)
		}()

		<-inGuard
		sendDone := make(chan bool, 1)
		go func() {
			ok, err := m.SendIfGen(gen, evSuccess)
			if err != nil {
				t.Errorf("SendIfGen error: %v", err)
			}
			sendDone <- ok
		}()

		// Give SendIfGen a moment to enter cond.Wait while guard is active, then release guard.
		close(releaseGuard)
		if !<-canDone {
			t.Fatal("expected Can(evStart) == true")
		}
		if !<-sendDone {
			t.Fatal("expected SendIfGen to wake and succeed")
		}
		if m.Peek() != stReady {
			t.Fatalf("state = %v, want Ready", m.Peek())
		}
	})

	t.Run("Can guard running concurrently with active transition does not clobber phase", func(t *testing.T) {
		inEnter := make(chan struct{})
		releaseEnter := make(chan struct{})
		inGuard := make(chan struct{})
		releaseGuard := make(chan struct{})
		var guardCalls atomic.Int32

		b := fsm.New[testState, testEvent](stIdle)
		b.State(stIdle).On(evStart, stLoading)
		b.State(stLoading).
			OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
				close(inEnter)
				<-releaseEnter
			}).
			On(evSuccess, stReady).Guard(func() bool {
			if guardCalls.Add(1) == 1 {
				close(inGuard)
				<-releaseGuard
			}
			return true
		})
		b.State(stReady)
		def := b.MustBuild()

		m := fsm.Start(def)
		defer m.Stop()

		turnDone := make(chan error, 1)
		go func() {
			turnDone <- m.Send(evStart)
		}()

		<-inEnter
		canDone := make(chan bool, 1)
		go func() {
			canDone <- m.Can(evSuccess)
		}()

		<-inGuard
		close(releaseGuard)
		if !<-canDone {
			t.Fatal("expected Can(evSuccess) == true")
		}

		// Now SendIfGen must still wait for the active transition turn before proceeding.
		sendDone := make(chan bool, 1)
		go func() {
			ok, err := m.SendIfGen(2, evSuccess)
			if err != nil {
				t.Errorf("SendIfGen error: %v", err)
			}
			sendDone <- ok
		}()

		close(releaseEnter)
		if err := <-turnDone; err != nil {
			t.Fatalf("outer Send failed: %v", err)
		}
		if !<-sendDone || m.Peek() != stReady {
			t.Fatalf("expected Ready after SendIfGen, got state=%v", m.Peek())
		}
	})
}

func TestRegressionRound2HeadlessReactiveIsolationAndStartPairing(t *testing.T) {
	t.Run("headless realClock After and OnInternal never race with concurrent Start", func(t *testing.T) {
		b := fsm.New[testState, testEvent](stLoading)
		b.State(stLoading).
			After(time.Millisecond, evTimeout).
			OnInternal(evPing).
			On(evTimeout, stTimedOut)
		b.State(stTimedOut)
		def := b.MustBuild()

		var wg sync.WaitGroup
		wg.Go(func() {
			for range 10 {
				m := fsm.Start(def)
				_ = m.Send(evPing)
				for m.Peek() != stTimedOut {
					runtime.Gosched()
				}
				m.Stop()
			}
		})
		wg.Go(func() {
			for range 25 {
				m := fsm.Start(def)
				_ = m.Send(evPing)
				_ = m.Can(evTimeout)
				m.Stop()
			}
		})
		wg.Wait()
	})

	t.Run("Start cancellation before OnEnter never calls OnExit without OnEnter", func(t *testing.T) {
		for range 100 {
			parentCtx, cancel := context.WithCancel(t.Context())
			var entered, exited atomic.Int32
			exitCh := make(chan struct{})
			b := fsm.New[testState, testEvent](stIdle)
			b.State(stIdle).
				After(time.Millisecond, evTimeout).
				On(evTimeout, stTimedOut).
				OnEnter(func(_ context.Context, _ fsm.Transition[testState, testEvent]) {
					entered.Add(1)
				}).
				OnExit(func(_ fsm.Transition[testState, testEvent]) {
					if exited.Add(1) == 1 {
						close(exitCh)
					}
				})
			b.State(stTimedOut)
			def := b.MustBuild()

			var wg sync.WaitGroup
			wg.Go(cancel)
			m := fsm.Start(def, fsm.MachineOptions[testState, testEvent]{ParentContext: parentCtx})
			wg.Wait()
			m.Stop()

			if entered.Load() == 0 {
				runtime.Gosched()
				if exited.Load() != 0 {
					t.Fatalf("OnExit called without OnEnter: entered=%d exited=%d", entered.Load(), exited.Load())
				}
				continue
			}
			select {
			case <-exitCh:
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for OnExit after OnEnter: entered=%d exited=%d", entered.Load(), exited.Load())
			}
			if exited.Load() != 1 {
				t.Fatalf("expected exactly 1 OnExit, got %d", exited.Load())
			}
		}
	})
}
