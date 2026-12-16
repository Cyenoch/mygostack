// FSM oracles verifying Run-to-Completion hook ordering (CancelCtx -> OnExit ->
// Action -> OnEnter -> OnTransition / OnRejected), OnEnter/OnExit pairing when
// Stop() runs inside any hook, Guard reentrancy & MaxQueuedSteps bounds, Can()
// dry-run purity, and synctest generation-fenced After() timers & workers.
//
//	// Stop() inside transition Action(A->B): OnExit(A) ran once; OnEnter(B) and OnExit(B) never run
//	// Send() inside Guard -> ErrReentrantGuard; chained Send() in OnEnter > MaxQueuedSteps -> ErrMaxQueuedSteps
//	// A(gen=1) -> B(gen=2) -> A(gen=3): stale Gen=1 worker / SendIfGen(1, ev) -> (false, nil) dropped
//	// OnInternal("ping") on timed state B: preserves stateCtx, Gen, and remaining After() deadline
package fsm_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/fsm"
	"github.com/Cyenoch/mygostack/internal/oracle"
)

// =============================================================================
// L-FSM-1: Run-to-Completion Hook Ordering, Pairing, Micro-Queue & Can() Purity
// =============================================================================

const fhMaxQueued = 3

var (
	fhStates = [...]string{"Idle", "Loading", "Ready", "Error", "Orphan"}
	fhEvents = [...]string{
		"fetch", "fast", "ok", "fail", "progress",
		"cancel", "refresh", "step", "touch", "reset", "retry",
	}
)

type fhOpKind uint8

const (
	fhSend fhOpKind = iota
	fhSetGuards
	fhStop
)

var fhKindNames = [...]string{"fhSend", "fhSetGuards", "fhStop"}

type fhDirective uint8

const (
	fhDirNone fhDirective = iota
	fhDirGuardReentrantSend
	fhDirStopInOnExit
	fhDirStopInAction
	fhDirStopInOnEnter
	fhDirStopInOnTransition
	fhDirQueueInOnExit
	fhDirQueueInAction
	fhDirQueueInOnEnterChain
)

var fhDirNames = [...]string{
	"fhDirNone", "fhDirGuardReentrantSend",
	"fhDirStopInOnExit", "fhDirStopInAction", "fhDirStopInOnEnter", "fhDirStopInOnTransition",
	"fhDirQueueInOnExit", "fhDirQueueInAction", "fhDirQueueInOnEnterChain",
}

type fhOp struct {
	Kind       fhOpKind
	EvIdx      uint8
	GuardBits  uint8 // bit0=cacheHit, bit1=allowFetch, bit2=allowProgress, bit3=extraGuard
	Directive  fhDirective
	QueueEvIdx uint8
	QueueCount uint8 // 1..4
}

type fhObs struct {
	Cur                 string
	Gen                 uint64
	CanMask             uint16
	CanSideEffectFree   bool
	SelectorsConsistent bool
	CtxCanceledPreExit  bool
	GuardReentrantErrOK bool
	PairingBalanced     bool
	SendErr             string
	StepHooks           []string
}

func eqFHObs(a, b fhObs) bool {
	return a.Cur == b.Cur &&
		a.Gen == b.Gen &&
		a.CanMask == b.CanMask &&
		a.CanSideEffectFree == b.CanSideEffectFree &&
		a.SelectorsConsistent == b.SelectorsConsistent &&
		a.CtxCanceledPreExit == b.CtxCanceledPreExit &&
		a.GuardReentrantErrOK == b.GuardReentrantErrOK &&
		a.PairingBalanced == b.PairingBalanced &&
		a.SendErr == b.SendErr &&
		slices.Equal(a.StepHooks, b.StepHooks)
}

func formatFHOp(op fhOp) string {
	kind := "fhOpKind(0)"
	if int(op.Kind) < len(fhKindNames) {
		kind = fhKindNames[op.Kind]
	}
	dir := "fhDirective(0)"
	if int(op.Directive) < len(fhDirNames) {
		dir = fhDirNames[op.Directive]
	}
	return fmt.Sprintf("fhOp{Kind: %s, EvIdx: %d, GuardBits: 0x%x, Directive: %s, QueueEvIdx: %d, QueueCount: %d}",
		kind, op.EvIdx, op.GuardBits, dir, op.QueueEvIdx, op.QueueCount)
}

func formatFHObs(o fhObs) string {
	return fmt.Sprintf("cur=%s gen=%d can=0x%x pure=%v sel=%v ctxPre=%v grdReent=%v pair=%v err=%q hooks=[%s]",
		o.Cur, o.Gen, o.CanMask, o.CanSideEffectFree, o.SelectorsConsistent,
		o.CtxCanceledPreExit, o.GuardReentrantErrOK, o.PairingBalanced, o.SendErr,
		strings.Join(o.StepHooks, ", "))
}

func decodeFHOps(b *oracle.ByteStream) []fhOp {
	n := b.Len(5, 24)
	ops := make([]fhOp, n)
	for i := range n {
		roll := b.Byte() % 10
		kind := fhSend
		if roll == 7 || roll == 8 {
			kind = fhSetGuards
		} else if roll == 9 {
			kind = fhStop
		}
		dir := fhDirNone
		if dRoll := b.Byte() % 16; int(dRoll) < len(fhDirNames) {
			dir = fhDirective(dRoll)
		}
		ops[i] = fhOp{
			Kind:       kind,
			EvIdx:      b.Byte() % byte(len(fhEvents)),
			GuardBits:  b.Byte() & 0x0f,
			Directive:  dir,
			QueueEvIdx: b.Byte() % byte(len(fhEvents)),
			QueueCount: 1 + (b.Byte() % 4),
		}
	}
	return ops
}

func shrinkFHOp(op fhOp) []fhOp {
	var out []fhOp
	if op.Directive != fhDirNone {
		c := op
		c.Directive = fhDirNone
		out = append(out, c)
	}
	if op.QueueCount > 1 {
		c := op
		c.QueueCount--
		out = append(out, c)
	}
	return out
}

func classifyFSMErr(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, fsm.ErrInvalidTransition):
		return "invalid"
	case errors.Is(err, fsm.ErrGuardRejected):
		return "guard-rejected"
	case errors.Is(err, fsm.ErrStopped):
		return "stopped"
	case errors.Is(err, fsm.ErrReentrantGuard):
		return "reentrant-guard"
	case errors.Is(err, fsm.ErrMaxQueuedSteps):
		return "max-queued"
	default:
		return err.Error()
	}
}

// Pure reference transition table & RTC micro-queue model for L-FSM-1.
type refFHEdge struct {
	to         string
	internal   bool
	guardFn    func(bits uint8) bool
	twoActs    bool
	guardEvals int // number of guard functions evaluated on match/reject
}

func lookupRefEdges(from, ev string, bits uint8) (hasEdges bool, matched *refFHEdge, guardRan bool) {
	cacheHit := (bits & 1) != 0
	allowFetch := (bits & 2) != 0
	allowProgress := (bits & 4) != 0
	extraGuard := (bits & 8) != 0

	switch from {
	case "Idle":
		switch ev {
		case "fetch":
			guardRan = true
			if cacheHit {
				return true, &refFHEdge{to: "Ready"}, true
			}
			if allowFetch {
				return true, &refFHEdge{to: "Loading"}, true
			}
			return true, nil, true
		case "fast":
			guardRan = true
			if allowFetch && extraGuard {
				return true, &refFHEdge{to: "Ready", twoActs: true}, true
			}
			return true, nil, true
		}
	case "Loading":
		switch ev {
		case "ok":
			return true, &refFHEdge{to: "Ready"}, false
		case "fail":
			return true, &refFHEdge{to: "Error"}, false
		case "progress":
			guardRan = true
			if allowProgress {
				return true, &refFHEdge{to: "Loading", internal: true}, true
			}
			return true, nil, true
		case "cancel":
			return true, &refFHEdge{to: "Idle"}, false
		}
	case "Ready":
		switch ev {
		case "refresh":
			return true, &refFHEdge{to: "Loading"}, false
		case "step":
			return true, &refFHEdge{to: "Ready"}, false
		case "touch":
			return true, &refFHEdge{to: "Ready", internal: true}, false
		case "reset":
			return true, &refFHEdge{to: "Idle"}, false
		}
	case "Error":
		switch ev {
		case "retry":
			guardRan = true
			if allowFetch {
				return true, &refFHEdge{to: "Loading"}, true
			}
			return true, nil, true
		case "reset":
			return true, &refFHEdge{to: "Idle"}, false
		}
	}
	return false, nil, false
}

type refFHModel struct {
	cur          string
	gen          uint64
	guardBits    uint8
	stopped      bool
	stateEntered bool
}

func initRefFH() refFHModel {
	return refFHModel{
		cur:          "Idle",
		gen:          1,
		guardBits:    0x02, // allowFetch=true initially
		stateEntered: true,
	}
}

func (m refFHModel) canMask() uint16 {
	if m.stopped {
		return 0
	}
	var mask uint16
	for i, ev := range fhEvents {
		_, matched, _ := lookupRefEdges(m.cur, ev, m.guardBits)
		if matched != nil {
			mask |= 1 << uint(i)
		}
	}
	return mask
}

func stepRefFH(st refFHModel, op fhOp) (refFHModel, fhObs) {
	m := st
	var hooks []string
	sendErr := ""

	switch op.Kind {
	case fhSetGuards:
		m.guardBits = op.GuardBits

	case fhStop:
		if !m.stopped {
			m.stopped = true
			if m.stateEntered {
				m.stateEntered = false
				hooks = append(hooks, fmt.Sprintf("exit:%s(%s->%s)#%d", m.cur, m.cur, m.cur, m.gen))
			}
		}

	case fhSend:
		ev := fhEvents[int(op.EvIdx)%len(fhEvents)]
		qEv := fhEvents[int(op.QueueEvIdx)%len(fhEvents)]
		qCnt := int(op.QueueCount)
		if qCnt <= 0 {
			qCnt = 1
		}

		if m.stopped {
			hooks = append(hooks, fmt.Sprintf("rej:%s(%s):stopped", m.cur, ev))
			sendErr = "stopped"
			break
		}

		dir := op.Directive
		dirUsed := false
		chainRem := 0
		if dir == fhDirQueueInOnEnterChain {
			chainRem = qCnt
		}

		var queue []string
		queuedCount := 0
		limitHit := false

		enqueue := func(e string) {
			if m.stopped {
				hooks = append(hooks, fmt.Sprintf("rej:%s(%s):stopped", m.cur, e))
				return
			}
			if queuedCount >= fhMaxQueued {
				limitHit = true
				return
			}
			queuedCount++
			queue = append(queue, e)
		}

		runOneStep := func(stepEv string) string {
			if m.stopped {
				hooks = append(hooks, fmt.Sprintf("rej:%s(%s):stopped", m.cur, stepEv))
				return "stopped"
			}
			hasEdges, matched, _ := lookupRefEdges(m.cur, stepEv, m.guardBits)
			if !hasEdges {
				hooks = append(hooks, fmt.Sprintf("rej:%s(%s):invalid", m.cur, stepEv))
				return "invalid"
			}
			if matched == nil {
				hooks = append(hooks, fmt.Sprintf("rej:%s(%s):guard-rejected", m.cur, stepEv))
				return "guard-rejected"
			}

			if matched.internal {
				hooks = append(hooks, fmt.Sprintf("act1:%s->%s(%s,int=true)#%d", m.cur, m.cur, stepEv, m.gen))
				if !dirUsed && dir == fhDirStopInAction {
					dirUsed = true
					m.stopped = true
				} else if !dirUsed && dir == fhDirQueueInAction {
					dirUsed = true
					for range qCnt {
						enqueue(qEv)
					}
				}
				if !m.stopped {
					hooks = append(hooks, fmt.Sprintf("trans:%s->%s(%s,int=true)#%d", m.cur, m.cur, stepEv, m.gen))
					if !dirUsed && dir == fhDirStopInOnTransition {
						dirUsed = true
						m.stopped = true
					}
				}
				return ""
			}

			from := m.cur
			to := matched.to
			prevGen := m.gen
			m.stateEntered = false

			hooks = append(hooks, fmt.Sprintf("exit:%s(%s->%s)#%d", from, from, to, prevGen))
			if !dirUsed && dir == fhDirStopInOnExit {
				dirUsed = true
				m.stopped = true
			} else if !dirUsed && dir == fhDirQueueInOnExit {
				dirUsed = true
				for range qCnt {
					enqueue(qEv)
				}
			}
			if m.stopped {
				return ""
			}

			m.gen++
			nextGen := m.gen
			m.cur = to

			hooks = append(hooks, fmt.Sprintf("act1:%s->%s(%s,int=false)#%d", from, to, stepEv, nextGen))
			if !dirUsed && dir == fhDirStopInAction {
				dirUsed = true
				m.stopped = true
			} else if !dirUsed && dir == fhDirQueueInAction {
				dirUsed = true
				for range qCnt {
					enqueue(qEv)
				}
			}
			if matched.twoActs {
				hooks = append(hooks, fmt.Sprintf("act2:%s->%s(%s)#%d", from, to, stepEv, nextGen))
			}
			if m.stopped {
				return ""
			}

			m.stateEntered = true
			hooks = append(hooks, fmt.Sprintf("enter0:%s#%d", to, nextGen))
			if !dirUsed && dir == fhDirStopInOnEnter {
				dirUsed = true
				m.stopped = true
			} else if dir == fhDirQueueInOnEnterChain && chainRem > 0 {
				chainRem--
				enqueue(qEv)
			}
			if !m.stopped {
				hooks = append(hooks, fmt.Sprintf("enter1:%s#%d", to, nextGen))
			}
			if !m.stopped {
				hooks = append(hooks, fmt.Sprintf("trans:%s->%s(%s,int=false)#%d", from, to, stepEv, nextGen))
				if !dirUsed && dir == fhDirStopInOnTransition {
					dirUsed = true
					m.stopped = true
				}
			}
			return ""
		}

		firstErr := runOneStep(ev)
		for head := 0; !m.stopped && !limitHit && head < len(queue); head++ {
			_ = runOneStep(queue[head])
		}
		if m.stopped && m.stateEntered {
			m.stateEntered = false
			hooks = append(hooks, fmt.Sprintf("exit:%s(%s->%s)#%d", m.cur, m.cur, m.cur, m.gen))
		}
		if firstErr != "" {
			sendErr = firstErr
		} else if limitHit {
			sendErr = "max-queued"
		}
	}

	return m, fhObs{
		Cur:                 m.cur,
		Gen:                 m.gen,
		CanMask:             m.canMask(),
		CanSideEffectFree:   true,
		SelectorsConsistent: true,
		CtxCanceledPreExit:  true,
		GuardReentrantErrOK: true,
		PairingBalanced:     true,
		SendErr:             sendErr,
		StepHooks:           hooks,
	}
}

func driveFSMHookOrdering(_ *oracle.Env, ops []fhOp, observe func(int, string, fhObs), bogusExitOnActionStopMutant bool) {
	var (
		m              *fsm.Machine[string, string]
		guardBits      uint8 = 0x02
		hookLog        []string
		recording      bool
		activeDir      fhDirective
		dirUsed        bool
		chainRem       int
		qEv            string
		qCnt           int
		guardReentOK   = true
		ctxPreExitOK   = true
		machineStopped = false
		stateCtxs      = make(map[string]context.Context, 4)
		enterCounts    = make(map[string]int, 4)
		exitCounts     = make(map[string]int, 4)
	)

	appendHook := func(entry string) {
		if recording {
			hookLog = append(hookLog, entry)
		}
	}

	tryGuardReent := func() {
		if recording && !dirUsed && activeDir == fhDirGuardReentrantSend {
			dirUsed = true
			rErr := m.Send("reset")
			if !errors.Is(rErr, fsm.ErrReentrantGuard) {
				guardReentOK = false
			}
		}
	}

	runAction1 := func(t fsm.Transition[string, string]) {
		appendHook(fmt.Sprintf("act1:%s->%s(%s,int=%v)#%d", t.From, t.To, t.Event, t.Internal, t.Gen))
		if !recording || dirUsed {
			return
		}
		switch activeDir {
		case fhDirStopInAction:
			dirUsed = true
			machineStopped = true
			m.Stop()
			if bogusExitOnActionStopMutant && !t.Internal {
				// Calibration mutant: emit an unpaired OnExit(to) when Stop() ran inside Action before OnEnter(to).
				exitCounts[t.To]++
				appendHook(fmt.Sprintf("exit:%s(%s->%s)#%d", t.To, t.To, t.To, t.Gen))
			}
		case fhDirQueueInAction:
			dirUsed = true
			for range qCnt {
				_ = m.Send(qEv)
			}
		}
	}

	b := fsm.New[string, string]("Idle")
	b.State("Orphan")

	for _, stName := range []string{"Idle", "Loading", "Ready", "Error"} {
		sName := stName
		sb := b.State(sName)
		sb.OnEnter(func(ctx context.Context, t fsm.Transition[string, string]) {
			stateCtxs[sName] = ctx
			enterCounts[sName]++
			appendHook(fmt.Sprintf("enter0:%s#%d", sName, t.Gen))
			if !recording {
				return
			}
			if !dirUsed && activeDir == fhDirStopInOnEnter {
				dirUsed = true
				machineStopped = true
				m.Stop()
			} else if activeDir == fhDirQueueInOnEnterChain && chainRem > 0 {
				chainRem--
				_ = m.Send(qEv)
			}
		})
		sb.OnEnter(func(_ context.Context, t fsm.Transition[string, string]) {
			appendHook(fmt.Sprintf("enter1:%s#%d", sName, t.Gen))
		})
		sb.OnExit(func(t fsm.Transition[string, string]) {
			if prevCtx := stateCtxs[sName]; prevCtx == nil || prevCtx.Err() == nil {
				ctxPreExitOK = false
			}
			exitCounts[sName]++
			appendHook(fmt.Sprintf("exit:%s(%s->%s)#%d", sName, t.From, t.To, t.Gen))
			if !recording || dirUsed {
				return
			}
			switch activeDir {
			case fhDirStopInOnExit:
				dirUsed = true
				machineStopped = true
				m.Stop()
			case fhDirQueueInOnExit:
				dirUsed = true
				for range qCnt {
					_ = m.Send(qEv)
				}
			}
		})
	}

	b.State("Idle").
		On("fetch", "Ready").Guard(func() bool {
		tryGuardReent()
		return (guardBits & 1) != 0
	}).Action(runAction1).
		On("fetch", "Loading").Guard(func() bool {
		tryGuardReent()
		return (guardBits & 2) != 0
	}).Action(runAction1).
		On("fast", "Ready").
		Guard(func() bool {
			tryGuardReent()
			return (guardBits & 2) != 0
		}).
		Guard(func() bool {
			return (guardBits & 8) != 0
		}).
		Action(runAction1).
		Action(func(t fsm.Transition[string, string]) {
			appendHook(fmt.Sprintf("act2:%s->%s(%s)#%d", t.From, t.To, t.Event, t.Gen))
		})

	b.State("Loading").
		On("ok", "Ready").Action(runAction1).
		On("fail", "Error").Action(runAction1).
		OnInternal("progress").Guard(func() bool {
		tryGuardReent()
		return (guardBits & 4) != 0
	}).Action(runAction1).
		On("cancel", "Idle").Action(runAction1)

	b.State("Ready").
		On("refresh", "Loading").Action(runAction1).
		On("step", "Ready").Action(runAction1).
		OnInternal("touch").Action(runAction1).
		On("reset", "Idle").Action(runAction1)

	b.State("Error").
		On("retry", "Loading").Guard(func() bool {
		tryGuardReent()
		return (guardBits & 2) != 0
	}).Action(runAction1).
		On("reset", "Idle").Action(runAction1)

	def := b.MustBuild()
	unreach := def.UnreachableStates()
	unreachOK := slices.Equal(unreach, []string{"Orphan"})

	m = fsm.Start(def, fsm.MachineOptions[string, string]{
		MaxQueuedSteps: fhMaxQueued,
		OnTransition: func(t fsm.Transition[string, string]) {
			appendHook(fmt.Sprintf("trans:%s->%s(%s,int=%v)#%d", t.From, t.To, t.Event, t.Internal, t.Gen))
			if recording && !dirUsed && activeDir == fhDirStopInOnTransition {
				dirUsed = true
				machineStopped = true
				m.Stop()
			}
		},
		OnRejected: func(te fsm.TransitionError[string, string]) {
			appendHook(fmt.Sprintf("rej:%s(%s):%s", te.From, te.Event, classifyFSMErr(te.Cause)))
		},
	})
	recording = true

	for step, op := range ops {
		hookLog = nil
		activeDir = fhDirNone
		dirUsed = false
		chainRem = 0
		sendErr := ""

		switch op.Kind {
		case fhSetGuards:
			guardBits = op.GuardBits
		case fhStop:
			machineStopped = true
			m.Stop()
		case fhSend:
			activeDir = op.Directive
			qEv = fhEvents[int(op.QueueEvIdx)%len(fhEvents)]
			qCnt = max(int(op.QueueCount), 1)
			if activeDir == fhDirQueueInOnEnterChain {
				chainRem = qCnt
			}
			ev := fhEvents[int(op.EvIdx)%len(fhEvents)]
			sendErr = classifyFSMErr(m.Send(ev))
		}

		// Verify Can(ev) dry-run purity across all events without mutating state, gen, or hook log.
		activeDir = fhDirNone
		snapHooksLen := len(hookLog)
		snapCur := m.Peek()
		snapGen := m.Gen()
		var mask uint16
		for i, ev := range fhEvents {
			if m.Can(ev) {
				mask |= 1 << uint(i)
			}
		}
		canPure := len(hookLog) == snapHooksLen && m.Peek() == snapCur && m.Gen() == snapGen

		selOK := unreachOK &&
			m.Current() == snapCur &&
			m.State().Get() == snapCur &&
			m.State().Peek() == snapCur
		for _, sName := range fhStates {
			if m.Is(sName) != (sName == snapCur) {
				selOK = false
			}
		}

		// Verify OnEnter / OnExit pairing invariant across all states.
		pairOK := true
		for _, sName := range []string{"Idle", "Loading", "Ready", "Error"} {
			diff := enterCounts[sName] - exitCounts[sName]
			if machineStopped {
				if diff != 0 {
					pairOK = false
				}
			} else if sName == snapCur {
				if diff != 1 {
					pairOK = false
				}
			} else if diff != 0 {
				pairOK = false
			}
		}

		observe(step, "step", fhObs{
			Cur:                 snapCur,
			Gen:                 snapGen,
			CanMask:             mask,
			CanSideEffectFree:   canPure,
			SelectorsConsistent: selOK,
			CtxCanceledPreExit:  ctxPreExitOK,
			GuardReentrantErrOK: guardReentOK,
			PairingBalanced:     pairOK,
			SendErr:             sendErr,
			StepHooks:           slices.Clone(hookLog),
		})
	}
}

func propFSMHookOrdering() oracle.Property[fhOp, fhObs, fhObs] {
	const lawID = "L-FSM-1"
	return oracle.Property[fhOp, fhObs, fhObs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Across Send, OnInternal, multi-Guard/multi-Action edges, reentrant Send inside Guard (ErrReentrantGuard) " +
				"or inside OnExit/Action/OnEnter (FIFO micro-queue bounded by MaxQueuedSteps), and Stop() invoked from any hook or caller: " +
				"hook execution follows exact Run-to-Completion causal order (CancelCtx -> OnExit -> Action -> OnEnter -> OnTransition/OnRejected), " +
				"OnExit(S) fires at most once per completed OnEnter(S) (Stop() inside Action skips OnEnter(to) and OnExit(to)), and Can(ev) is side-effect free.",
			Authority: "fsm/machine.go + fsm/def.go GoDoc & RFC Section 4.2.7 (L-FSM-1)",
			Limits:    "Asynchronous After() timers and concurrent Machine.Run / Transition.Run goroutines are owned by L-FSM-2.",
		},
		Owns:       []string{"New", "Builder.State", "Builder.Build", "Def.UnreachableStates", "Start", "Machine.Send", "Machine.Stop", "Machine.Can", "Machine.Is", "Machine.Current", "Machine.Peek"},
		Decode:     decodeFHOps,
		ShrinkOp:   shrinkFHOp,
		FormatOp:   formatFHOp,
		DigestObs:  formatFHObs,
		FixedSeeds: []uint64{0xf5b1_1001, 0xf5b1_1002, 0xf5b1_1003, 0xf5b1_1004, 0xf5b1_1005},
		States: []string{
			"stop-inside-transition-action-skips-onexit",
			"reentrant-send-in-onenter-hits-max-queued",
			"reentrant-send-in-guard-rejected",
			"internal-transition-preserves-gen-and-skips-enter-exit",
		},
		Constructed: []oracle.Constructed[fhOp]{
			{
				Name:   "stop-inside-action-skips-enter-and-exit",
				Enters: []string{"reentrant-send-in-guard-rejected", "stop-inside-transition-action-skips-onexit"},
				Build: func(base []fhOp) []fhOp {
					prefix := []fhOp{
						{Kind: fhSetGuards, GuardBits: 0x02},                         // allowFetch = true
						{Kind: fhSend, EvIdx: 0, Directive: fhDirGuardReentrantSend}, // Idle --fetch--> Loading (guard tries reentrant Send)
						{Kind: fhSend, EvIdx: 2, Directive: fhDirStopInAction},       // Loading --ok--> Ready (Stop() inside Action!)
						{Kind: fhSend, EvIdx: 9},                                     // Send after Stop -> ErrStopped
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
			{
				Name: "onenter-chain-hits-max-queued-after-internal",
				Enters: []string{
					"internal-transition-preserves-gen-and-skips-enter-exit",
					"reentrant-send-in-onenter-hits-max-queued",
				},
				Build: func(base []fhOp) []fhOp {
					prefix := []fhOp{
						{Kind: fhSetGuards, GuardBits: 0x06}, // allowFetch | allowProgress
						{Kind: fhSend, EvIdx: 0},             // Idle --fetch--> Loading
						{Kind: fhSend, EvIdx: 4},             // Loading --progress(internal)--> Loading
						{Kind: fhSend, EvIdx: 2, Directive: fhDirQueueInOnEnterChain, QueueEvIdx: 7, QueueCount: 4}, // Loading->Ready then 4 chained "step" > MaxQueuedSteps(3)
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: oracle.FoldModel(initRefFH, stepRefFH),
		Reached: func(ops []fhOp, trace []oracle.Record[fhObs], _ []fhObs) []string {
			var out []string
			sawActionStop, sawMaxQueued, sawGuardReent, sawInternal := false, false, false, false
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if op.Kind == fhSend && op.Directive == fhDirStopInAction && len(v.StepHooks) >= 2 &&
					strings.HasPrefix(v.StepHooks[0], "exit:") &&
					strings.Contains(v.StepHooks[1], "int=false") &&
					!strings.HasPrefix(v.StepHooks[len(v.StepHooks)-1], "exit:") &&
					!sawActionStop {
					sawActionStop = true
					out = append(out, "stop-inside-transition-action-skips-onexit")
				}
				if op.Kind == fhSend && op.Directive == fhDirQueueInOnEnterChain && v.SendErr == "max-queued" && !sawMaxQueued {
					sawMaxQueued = true
					out = append(out, "reentrant-send-in-onenter-hits-max-queued")
				}
				if op.Kind == fhSend && op.Directive == fhDirGuardReentrantSend && v.SendErr == "" && v.GuardReentrantErrOK && !sawGuardReent {
					sawGuardReent = true
					out = append(out, "reentrant-send-in-guard-rejected")
				}
				if i > 0 && op.Kind == fhSend && v.Gen == trace[i-1].Value.Gen && len(v.StepHooks) == 2 &&
					strings.Contains(v.StepHooks[0], "int=true") && strings.HasPrefix(v.StepHooks[1], "trans:") && !sawInternal {
					sawInternal = true
					out = append(out, "internal-transition-preserves-gen-and-skips-enter-exit")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []fhOp, observe func(int, string, fhObs)) {
			driveFSMHookOrdering(env, ops, observe, false)
		},
		Check: func(_ []fhOp, trace []oracle.Record[fhObs], expected []fhObs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.CtxCanceledPreExit {
					return oracle.Violate(rec.Step, "ctx-cancel-before-onexit", lawID,
						"state context was not canceled before OnExit ran: "+formatFHObs(got))
				}
				if !got.GuardReentrantErrOK {
					return oracle.Violate(rec.Step, "guard-reentrancy", lawID,
						"reentrant Send inside Guard did not return ErrReentrantGuard: "+formatFHObs(got))
				}
				if !got.PairingBalanced {
					return oracle.Violate(rec.Step, "enter-exit-pairing", lawID,
						"OnEnter/OnExit count pairing invariant violated: "+formatFHObs(got))
				}
				if !got.CanSideEffectFree || !got.SelectorsConsistent {
					return oracle.Violate(rec.Step, "can-and-selector-purity", lawID,
						"Can() or Is()/Current() tore from Peek(): "+formatFHObs(got))
				}
				if v := oracle.DiffersSlice(rec.Step, "hook-causal-log", lawID, got.StepHooks, want.StepHooks, func(xs []string) string {
					return "[" + strings.Join(xs, ", ") + "]"
				}); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "rtc-equivalence", lawID, got, want, eqFHObs, formatFHObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[fhOp, fhObs]{
			{
				Name:            "emit-unpaired-onexit-when-stop-fires-inside-action",
				LawID:           lawID,
				ConstructedName: "stop-inside-action-skips-enter-and-exit",
				MutantDriver: func(env *oracle.Env, ops []fhOp, observe func(int, string, fhObs)) {
					driveFSMHookOrdering(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleFSMHookOrdering(t *testing.T) {
	prop := propFSMHookOrdering()
	prop.RunTest(t)
}

func FuzzOracleFSMHookOrdering(f *testing.F) {
	prop := propFSMHookOrdering()
	prop.RunFuzz(f)
}

// =============================================================================
// L-FSM-2: Generation-Fenced After() Timers & Async Workers (synctest + GatePool)
// =============================================================================

const fwAfterDelayMs = 100

var (
	fwEvents = [...]string{"toB", "selfA", "backA", "selfB", "ping", "toA", "toD", "workDone"}
	fwDeltas = [...]int{25, 40, 60, 105}
)

type fwOpKind uint8

const (
	fwSend fwOpKind = iota
	fwSpawnCoopWorker
	fwSpawnStaleProbe
	fwReleaseGate
	fwAdvanceMs
	fwCancelParent
	fwStop
)

var fwKindNames = [...]string{
	"fwSend", "fwSpawnCoopWorker", "fwSpawnStaleProbe",
	"fwReleaseGate", "fwAdvanceMs", "fwCancelParent", "fwStop",
}

type fwOp struct {
	Kind          fwOpKind
	EvIdx         uint8
	SpawnInAction bool
	ViaSendIfGen  bool
	Choice        uint8
	DeltaIdx      uint8
}

type fwObs struct {
	Cur                string
	Gen                uint64
	Stopped            bool
	PendingGates       int
	CtxCanceledPreExit bool
	StaleDrops         int
}

func formatFWOp(op fwOp) string {
	kind := "fwOpKind(0)"
	if int(op.Kind) < len(fwKindNames) {
		kind = fwKindNames[op.Kind]
	}
	return fmt.Sprintf("fwOp{Kind: %s, EvIdx: %d, SpawnInAction: %v, ViaSendIfGen: %v, Choice: %d, DeltaIdx: %d}",
		kind, op.EvIdx, op.SpawnInAction, op.ViaSendIfGen, op.Choice, op.DeltaIdx)
}

func formatFWObs(o fwObs) string {
	return fmt.Sprintf("cur=%s gen=%d stop=%v gates=%d ctxPre=%v staleDrops=%d",
		o.Cur, o.Gen, o.Stopped, o.PendingGates, o.CtxCanceledPreExit, o.StaleDrops)
}

func decodeFWOps(b *oracle.ByteStream) []fwOp {
	n := b.Len(5, 22)
	ops := make([]fwOp, n)
	for i := range n {
		roll := b.Byte() % 14
		var kind fwOpKind
		switch {
		case roll < 4:
			kind = fwSend
		case roll < 6:
			kind = fwSpawnCoopWorker
		case roll < 8:
			kind = fwSpawnStaleProbe
		case roll < 10:
			kind = fwReleaseGate
		case roll < 12:
			kind = fwAdvanceMs
		case roll == 12:
			kind = fwCancelParent
		default:
			kind = fwStop
		}
		ops[i] = fwOp{
			Kind:          kind,
			EvIdx:         b.Byte() % byte(len(fwEvents)),
			SpawnInAction: b.Bool(),
			ViaSendIfGen:  b.Bool(),
			Choice:        b.Byte() % 8,
			DeltaIdx:      b.Byte() % byte(len(fwDeltas)),
		}
	}
	return ops
}

func shrinkFWOp(op fwOp) []fwOp {
	var out []fwOp
	if op.SpawnInAction {
		c := op
		c.SpawnInAction = false
		out = append(out, c)
	}
	if op.Choice > 0 {
		c := op
		c.Choice = 0
		out = append(out, c)
	}
	if op.ViaSendIfGen {
		c := op
		c.ViaSendIfGen = false
		out = append(out, c)
	}
	return out
}

// Pure virtual-time + gate-pool reference model for L-FSM-2.
type refFWGate struct {
	id           int
	gen          uint64
	coop         bool
	viaSendIfGen bool
}

type refFWModel struct {
	cur        string
	gen        uint64
	stopped    bool
	nowMs      int
	bTimerDue  int // -1 when inactive
	nextGateID int
	gates      []refFWGate
	staleDrops int
}

func initRefFW() refFWModel {
	return refFWModel{
		cur:       "A",
		gen:       1,
		bTimerDue: -1,
	}
}

func (m refFWModel) clone() refFWModel {
	m.gates = slices.Clone(m.gates)
	return m
}

func lookupFWTarget(from, ev string) (to string, internal, ok bool) {
	switch from {
	case "A":
		switch ev {
		case "toB":
			return "B", false, true
		case "selfA":
			return "A", false, true
		case "workDone":
			return "C", false, true
		}
	case "B":
		switch ev {
		case "timeout":
			return "C", false, true
		case "backA":
			return "A", false, true
		case "selfB":
			return "B", false, true
		case "ping":
			return "B", true, true
		case "workDone":
			return "D", false, true
		}
	case "C":
		switch ev {
		case "toA":
			return "A", false, true
		case "toD":
			return "D", false, true
		}
	case "D":
		switch ev {
		case "toA", "workDone":
			return "A", false, true
		}
	}
	return "", false, false
}

func (m *refFWModel) cancelCoopForGen(exitedGen uint64) {
	m.gates = slices.DeleteFunc(m.gates, func(g refFWGate) bool {
		return g.coop && g.gen == exitedGen
	})
}

func (m *refFWModel) stopMachine() {
	if m.stopped {
		return
	}
	m.stopped = true
	m.bTimerDue = -1
	m.cancelCoopForGen(m.gen)
}

func (m *refFWModel) applyEvent(ev string, spawnInAction bool) {
	if m.stopped {
		return
	}
	to, internal, ok := lookupFWTarget(m.cur, ev)
	if !ok || internal {
		return
	}
	prevGen := m.gen
	m.bTimerDue = -1
	m.cancelCoopForGen(prevGen)

	m.gen++
	m.cur = to
	if to == "B" {
		m.bTimerDue = m.nowMs + fwAfterDelayMs
	}
	if spawnInAction && ev == "toB" && to == "B" {
		m.nextGateID++
		m.gates = append(m.gates, refFWGate{
			id:   m.nextGateID,
			gen:  m.gen,
			coop: true,
		})
	}
}

func stepRefFW(st refFWModel, op fwOp) (refFWModel, fwObs) {
	m := st.clone()

	switch op.Kind {
	case fwSend:
		ev := fwEvents[int(op.EvIdx)%len(fwEvents)]
		m.applyEvent(ev, op.SpawnInAction)

	case fwSpawnCoopWorker:
		if !m.stopped {
			m.nextGateID++
			m.gates = append(m.gates, refFWGate{
				id:   m.nextGateID,
				gen:  m.gen,
				coop: true,
			})
		}

	case fwSpawnStaleProbe:
		if op.ViaSendIfGen || !m.stopped {
			m.nextGateID++
			m.gates = append(m.gates, refFWGate{
				id:           m.nextGateID,
				gen:          m.gen,
				coop:         false,
				viaSendIfGen: op.ViaSendIfGen,
			})
		}

	case fwReleaseGate:
		if len(m.gates) > 0 {
			idx := int(op.Choice) % len(m.gates)
			g := m.gates[idx]
			m.gates = slices.Delete(m.gates, idx, idx+1)
			if m.stopped || g.gen != m.gen {
				if g.viaSendIfGen {
					m.staleDrops++
				}
			} else {
				m.applyEvent("workDone", false)
			}
		}

	case fwAdvanceMs:
		delta := fwDeltas[int(op.DeltaIdx)%len(fwDeltas)]
		target := m.nowMs + delta
		if !m.stopped && m.cur == "B" && m.bTimerDue >= 0 && target >= m.bTimerDue {
			m.nowMs = m.bTimerDue
			m.applyEvent("timeout", false)
		}
		m.nowMs = target

	case fwCancelParent, fwStop:
		m.stopMachine()
	}

	return m, fwObs{
		Cur:                m.cur,
		Gen:                m.gen,
		Stopped:            m.stopped,
		PendingGates:       len(m.gates),
		CtxCanceledPreExit: true,
		StaleDrops:         m.staleDrops,
	}
}

func driveFSMTimersAndWorkers(env *oracle.Env, ops []fwOp, observe func(int, string, fwObs), deliverStaleGenMutant bool) {
	gp := env.NewGatePool()
	parentCtx, parentCancel := context.WithCancel(context.Background())
	trialCtx, trialCancel := context.WithCancel(context.Background())
	env.Defer(func() {
		trialCancel()
		parentCancel()
	})

	var (
		mu                sync.Mutex
		ctxPreExitOK      = true
		staleDrops        int
		spawnInToBAction  bool
		nextGateID        int
		enteredCtx        = make(map[string]context.Context, 4)
		lazyWorkerCtxForD context.Context
	)

	allocLabel := func() string {
		mu.Lock()
		nextGateID++
		id := nextGateID
		mu.Unlock()
		return fmt.Sprintf("w%03d", id)
	}

	b := fsm.New[string, string]("A")

	for _, stName := range []string{"A", "B", "C"} {
		sName := stName
		b.State(sName).
			OnEnter(func(ctx context.Context, _ fsm.Transition[string, string]) {
				mu.Lock()
				enteredCtx[sName] = ctx
				mu.Unlock()
			}).
			OnExit(func(_ fsm.Transition[string, string]) {
				mu.Lock()
				c := enteredCtx[sName]
				if c == nil || c.Err() == nil {
					ctxPreExitOK = false
				}
				mu.Unlock()
			})
	}

	// State "D" deliberately omits OnEnter to verify lazy stateCtx creation in Machine.Run.
	b.State("D").OnExit(func(_ fsm.Transition[string, string]) {
		mu.Lock()
		if lazyWorkerCtxForD != nil && lazyWorkerCtxForD.Err() == nil {
			ctxPreExitOK = false
		}
		lazyWorkerCtxForD = nil
		mu.Unlock()
	})

	b.State("A").
		On("toB", "B").Action(func(t fsm.Transition[string, string]) {
		mu.Lock()
		doSpawn := spawnInToBAction
		mu.Unlock()
		if doSpawn {
			lbl := allocLabel()
			t.Run(func(ctx context.Context) string {
				if !gp.Await(ctx, lbl) {
					return ""
				}
				return "workDone"
			})
		}
	}).
		On("selfA", "A").
		On("workDone", "C")

	b.State("B").
		After(fwAfterDelayMs*time.Millisecond, "timeout").
		On("timeout", "C").
		On("backA", "A").
		On("selfB", "B").
		OnInternal("ping").
		On("workDone", "D")

	b.State("C").
		On("toA", "A").
		On("toD", "D")

	b.State("D").
		On("toA", "A").
		On("workDone", "A")

	def := b.MustBuild()
	m := fsm.Start(def, fsm.MachineOptions[string, string]{
		ParentContext: parentCtx,
	})
	env.Defer(func() {
		m.Stop()
		trialCancel()
		env.Settle()
	})
	env.Settle()

	isStopped := func() bool {
		return !m.Can("toB") && !m.Can("backA") && !m.Can("toA")
	}

	for step, op := range ops {
		switch op.Kind {
		case fwSend:
			mu.Lock()
			spawnInToBAction = op.SpawnInAction
			mu.Unlock()
			ev := fwEvents[int(op.EvIdx)%len(fwEvents)]
			_ = m.Send(ev)
			mu.Lock()
			spawnInToBAction = false
			mu.Unlock()
			env.Settle()

		case fwSpawnCoopWorker:
			if !isStopped() {
				lbl := allocLabel()
				curAtSpawn := m.Peek()
				m.Run(func(ctx context.Context) string {
					if curAtSpawn == "D" {
						mu.Lock()
						lazyWorkerCtxForD = ctx
						mu.Unlock()
					}
					if !gp.Await(ctx, lbl) {
						return ""
					}
					return "workDone"
				})
				env.Settle()
			}

		case fwSpawnStaleProbe:
			if op.ViaSendIfGen {
				capturedGen := m.Gen()
				lbl := allocLabel()
				go func() {
					if !gp.Await(trialCtx, lbl) {
						return
					}
					if deliverStaleGenMutant && !isStopped() {
						// Calibration mutant: bypass Gen fence and dispatch onto current state after A->B->A!
						_ = m.Send("workDone")
						return
					}
					sent, err := m.SendIfGen(capturedGen, "workDone")
					if !sent && err == nil {
						mu.Lock()
						staleDrops++
						mu.Unlock()
					}
				}()
				env.Settle()
			} else if !isStopped() {
				lbl := allocLabel()
				m.Run(func(_ context.Context) string {
					if !gp.Await(trialCtx, lbl) {
						return ""
					}
					return "workDone"
				})
				env.Settle()
			}

		case fwReleaseGate:
			gp.ReleaseOne(int(op.Choice))
			env.Settle()

		case fwAdvanceMs:
			delta := fwDeltas[int(op.DeltaIdx)%len(fwDeltas)]
			env.Advance(time.Duration(delta) * time.Millisecond)
			env.Settle()

		case fwCancelParent:
			parentCancel()
			env.Settle()

		case fwStop:
			m.Stop()
			env.Settle()
		}

		pending := gp.PendingCount()
		mu.Lock()
		preOK := ctxPreExitOK
		drops := staleDrops
		mu.Unlock()

		observe(step, "step", fwObs{
			Cur:                m.Peek(),
			Gen:                m.Gen(),
			Stopped:            isStopped(),
			PendingGates:       pending,
			CtxCanceledPreExit: preOK,
			StaleDrops:         drops,
		})
	}

	// Ensure Stop() cancels all FSM-owned cooperative workers and timers before trial cleanup.
	m.Stop()
	env.Settle()
	trialCancel()
	env.Settle()
}

func propFSMTimersAndWorkers() oracle.Property[fwOp, fwObs, fwObs] {
	const lawID = "L-FSM-2"
	return oracle.Property[fwOp, fwObs, fwObs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Inside synctest, state context.Context cancels strictly before OnExit begins (including lazy state contexts " +
				"created by Machine.Run); OnInternal preserves After() timers, state contexts, and Gen; After(d, ev) timers and " +
				"Transition.Run / Machine.Run / SendIfGen workers completing on a superseded Gen (such as rapid A -> B -> A cycles) " +
				"or stopped machine are silently dropped, and Stop() / ParentContext cancellation leaks zero goroutines or timers.",
			Authority: "fsm/machine.go (After, Run, SendIfGen, Stop) GoDoc & RFC Section 4.2.7 (L-FSM-2)",
			Limits:    "Synchronous hook ordering and MaxQueuedSteps micro-queue bounds are owned by L-FSM-1.",
		},
		Owns:       []string{"StateBuilder.After", "Transition.Run", "Machine.Run", "Machine.SendIfGen", "MachineOptions.ParentContext", "Machine.Stop"},
		SyncTest:   true,
		Decode:     decodeFWOps,
		ShrinkOp:   shrinkFWOp,
		FormatOp:   formatFWOp,
		DigestObs:  formatFWObs,
		FixedSeeds: []uint64{0xf5b2_2001, 0xf5b2_2002, 0xf5b2_2003, 0xf5b2_2004, 0xf5b2_2005},
		States: []string{
			"after-timer-races-manual-transition",
			"stale-gen-worker-dropped-after-aba-cycle",
			"internal-transition-preserves-after-timer-and-worker",
			"lazy-statectx-cancels-worker-on-exit",
		},
		Constructed: []oracle.Constructed[fwOp]{
			{
				Name:   "aba-cycle-drops-stale-gen-and-manual-cancels-after",
				Enters: []string{"after-timer-races-manual-transition", "stale-gen-worker-dropped-after-aba-cycle"},
				Build: func(base []fwOp) []fwOp {
					prefix := []fwOp{
						{Kind: fwSpawnStaleProbe, ViaSendIfGen: true}, // Gen=1 in A
						{Kind: fwSend, EvIdx: 0},                      // A --toB--> B (Gen=2, starts 100ms After)
						{Kind: fwAdvanceMs, DeltaIdx: 2},              // +60ms (< 100ms)
						{Kind: fwSend, EvIdx: 2},                      // B --backA--> A (Gen=3, cancels B's After!)
						{Kind: fwAdvanceMs, DeltaIdx: 2},              // +60ms (120ms total; cancelled B timer must not fire!)
						{Kind: fwReleaseGate, Choice: 0},              // Release Gen=1 probe while back in A(Gen=3) -> dropped!
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
			{
				Name: "internal-ping-preserves-after-and-lazy-d-ctx-cancels",
				Enters: []string{
					"internal-transition-preserves-after-timer-and-worker",
					"lazy-statectx-cancels-worker-on-exit",
				},
				Build: func(base []fwOp) []fwOp {
					prefix := []fwOp{
						{Kind: fwSend, EvIdx: 0, SpawnInAction: true}, // A --toB--> B (spawns coop worker in Action)
						{Kind: fwAdvanceMs, DeltaIdx: 2},              // +60ms in B
						{Kind: fwSend, EvIdx: 4},                      // B --ping(internal)--> B (preserves worker + 40ms remaining timer)
						{Kind: fwAdvanceMs, DeltaIdx: 2},              // +60ms -> fires 100ms After B->C & cancels B worker
						{Kind: fwSend, EvIdx: 6},                      // C --toD--> D (state without OnEnter)
						{Kind: fwSpawnCoopWorker},                     // lazy stateCtx created by m.Run in D
						{Kind: fwSend, EvIdx: 5},                      // D --toA--> A (cancels lazy D worker before OnExit)
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: oracle.FoldModel(initRefFW, stepRefFW),
		Reached: func(ops []fwOp, trace []oracle.Record[fwObs], _ []fwObs) []string {
			var out []string
			sawAfterRace, sawStaleABA, sawInternalTimer, sawLazyD := false, false, false, false
			inBAfterAdvance := false
			pingedInBWithWorker := false
			visitedB := false
			workerInD := false

			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				prevCur := "A"
				var prevGen uint64 = 1
				prevDrops := 0
				if i > 0 {
					prevCur = trace[i-1].Value.Cur
					prevGen = trace[i-1].Value.Gen
					prevDrops = trace[i-1].Value.StaleDrops
				}
				if v.Cur == "B" {
					visitedB = true
				}
				if prevCur == "B" && op.Kind == fwAdvanceMs && v.Cur == "B" {
					inBAfterAdvance = true
				}
				if inBAfterAdvance && op.Kind == fwSend && v.Cur == "A" {
					// Left B manually after partial timer advance; wait for next advance while still in A.
					inBAfterAdvance = true
				} else if inBAfterAdvance && prevCur == "A" && op.Kind == fwAdvanceMs && v.Cur == "A" && !sawAfterRace {
					sawAfterRace = true
					out = append(out, "after-timer-races-manual-transition")
				}
				if visitedB && v.Cur == "A" && v.Gen >= 3 && v.StaleDrops > prevDrops && v.Gen == prevGen && !sawStaleABA {
					sawStaleABA = true
					out = append(out, "stale-gen-worker-dropped-after-aba-cycle")
				}
				if prevCur == "B" && op.Kind == fwSend && fwEvents[int(op.EvIdx)%len(fwEvents)] == "ping" &&
					v.Cur == "B" && v.PendingGates > 0 {
					pingedInBWithWorker = true
				}
				if pingedInBWithWorker && prevCur == "B" && op.Kind == fwAdvanceMs && v.Cur == "C" && !sawInternalTimer {
					sawInternalTimer = true
					out = append(out, "internal-transition-preserves-after-timer-and-worker")
				}
				if prevCur == "D" && op.Kind == fwSpawnCoopWorker && v.PendingGates > 0 {
					workerInD = true
				}
				if workerInD && prevCur == "D" && op.Kind == fwSend && v.Cur == "A" && v.CtxCanceledPreExit && !sawLazyD {
					sawLazyD = true
					out = append(out, "lazy-statectx-cancels-worker-on-exit")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []fwOp, observe func(int, string, fwObs)) {
			driveFSMTimersAndWorkers(env, ops, observe, false)
		},
		Check: func(_ []fwOp, trace []oracle.Record[fwObs], expected []fwObs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.CtxCanceledPreExit {
					return oracle.Violate(rec.Step, "ctx-cancel-before-onexit", lawID,
						"state context (eager or lazy) was not canceled before OnExit ran: "+formatFWObs(got))
				}
				if v := oracle.Differs(rec.Step, "fsm-async-state", lawID, got, want, formatFWObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[fwOp, fwObs]{
			{
				Name:            "deliver-stale-gen-worker-event-after-aba-cycle",
				LawID:           lawID,
				ConstructedName: "aba-cycle-drops-stale-gen-and-manual-cancels-after",
				MutantDriver: func(env *oracle.Env, ops []fwOp, observe func(int, string, fwObs)) {
					driveFSMTimersAndWorkers(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleFSMTimersAndWorkers(t *testing.T) {
	prop := propFSMTimersAndWorkers()
	prop.RunTest(t)
}

func FuzzOracleFSMTimersAndWorkers(f *testing.F) {
	prop := propFSMTimersAndWorkers()
	prop.RunFuzz(f)
}
