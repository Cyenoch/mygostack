// Pace oracles verifying AsyncQueuer concurrency, inter-start Wait spacing,
// FIFO/LIFO & Drop policies, stale sequence / UIContext.Post generation fencing,
// Throttler TriggerNow & Debouncer MaxWait virtual-time timelines, Batcher item
// conservation, and RateLimiter nanosecond-exact RetryAfter() admission under synctest.
//
//	// UIContext.Post queued from task 1, then Enqueue(task 2) under DiscardOlderResults -> task 1 dropped
//	th.Trigger(1); th.Trigger(2); th.TriggerNow(3) // -> cancels trailing 2, Pending()==false, fresh cooldown
//	// Continuous sub-Wait Debouncer triggers with MaxWait > 0 -> fires every MaxWait without starvation
//	ra := rl.RetryAfter(); Sleep(ra - 1ns) -> Allow()==false; Sleep(1ns) -> Allow()==true
package pace_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/Cyenoch/mygostack/pace"
	"github.com/egoist/mygo/ui"
)

var errPaceTask = errors.New("pace: simulated task error")

func fmtIntSlice(xs []int) string {
	if xs == nil {
		return "nil"
	}
	var sb strings.Builder
	sb.WriteString("[]int{")
	for i, v := range xs {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(strconv.Itoa(v))
	}
	sb.WriteByte('}')
	return sb.String()
}

// =============================================================================
// L-PACE-1: AsyncQueuer Concurrency, Wait Spacing, Stale & UIContext.Post Fencing
// =============================================================================

const pqWaitMs = 50

type pqOpKind uint8

const (
	pqEnqueue pqOpKind = iota
	pqCompleteOne
	pqCompleteHoldPost // completes worker goroutine without draining UIContext.Post yet
	pqDrainUI
	pqCancelHandle
	pqPause
	pqResume
	pqClearPending
	pqCancelAll
	pqAdvanceMs
	pqStop
)

var pqKindNames = [...]string{
	"pqEnqueue", "pqCompleteOne", "pqCompleteHoldPost", "pqDrainUI",
	"pqCancelHandle", "pqPause", "pqResume", "pqClearPending",
	"pqCancelAll", "pqAdvanceMs", "pqStop",
}

var pqAdvanceChoices = [...]int{20, 30, 50, 60}

type pqConfig struct {
	Concurrency int              // 1..2
	MaxSize     int              // 0 or 2
	Order       pace.QueueOrder  // FIFO or LIFO
	Drop        pace.DropPolicy  // DropNone, DropOldest, DropNewest
	Stale       pace.StalePolicy // KeepAll, CancelOlderInFlight, DiscardOlderResults
	WaitOn      bool
	UseUI       bool
}

type pqOp struct {
	Cfg      pqConfig // read from ops[0]
	Kind     pqOpKind
	FailTask bool
	Choice   uint8
	DeltaIdx uint8
}

type pqObs struct {
	Accepted         bool
	CancelRet        bool
	Status           pace.QueueStatus
	DeliveredSeqs    []int
	DeliveredErrSeqs []int
	MaxRunningOK     bool
	WaitSpacingOK    bool
	MonotonicStaleOK bool
}

func eqPQObs(a, b pqObs) bool {
	return a.Accepted == b.Accepted &&
		a.CancelRet == b.CancelRet &&
		a.Status == b.Status &&
		slices.Equal(a.DeliveredSeqs, b.DeliveredSeqs) &&
		slices.Equal(a.DeliveredErrSeqs, b.DeliveredErrSeqs) &&
		a.MaxRunningOK == b.MaxRunningOK &&
		a.WaitSpacingOK == b.WaitSpacingOK &&
		a.MonotonicStaleOK == b.MonotonicStaleOK
}

func formatPQOp(op pqOp) string {
	kind := "pqOpKind(0)"
	if int(op.Kind) < len(pqKindNames) {
		kind = pqKindNames[op.Kind]
	}
	return fmt.Sprintf("pqOp{Cfg: pqConfig{Concurrency: %d, MaxSize: %d, Order: %d, Drop: %d, Stale: %d, WaitOn: %v, UseUI: %v}, Kind: %s, FailTask: %v, Choice: %d, DeltaIdx: %d}",
		op.Cfg.Concurrency, op.Cfg.MaxSize, op.Cfg.Order, op.Cfg.Drop, op.Cfg.Stale, op.Cfg.WaitOn, op.Cfg.UseUI,
		kind, op.FailTask, op.Choice, op.DeltaIdx)
}

func formatPQObs(o pqObs) string {
	return fmt.Sprintf("acc=%v cancel=%v st=%+v ok=%v err=%v maxRunOK=%v waitOK=%v monoOK=%v",
		o.Accepted, o.CancelRet, o.Status, o.DeliveredSeqs, o.DeliveredErrSeqs,
		o.MaxRunningOK, o.WaitSpacingOK, o.MonotonicStaleOK)
}

func decodePQOps(b *oracle.ByteStream) []pqOp {
	cfg := pqConfig{
		Concurrency: b.IntRange(1, 2),
		MaxSize:     oracle.Pick(b, 0, 2),
		Order:       pace.QueueOrder(b.Byte() % 2),
		Drop:        pace.DropPolicy(b.Byte() % 3),
		Stale:       pace.StalePolicy(b.Byte() % 3),
		WaitOn:      b.Bool(),
		UseUI:       b.Bool(),
	}
	n := b.Len(6, 22)
	ops := make([]pqOp, n)
	for i := range n {
		roll := b.Byte() % 18
		var kind pqOpKind
		switch {
		case roll < 5:
			kind = pqEnqueue
		case roll < 9:
			kind = pqCompleteOne
		case roll == 9:
			kind = pqCompleteHoldPost
		case roll == 10:
			kind = pqDrainUI
		case roll == 11 || roll == 12:
			kind = pqCancelHandle
		case roll == 13:
			kind = pqPause
		case roll == 14:
			kind = pqResume
		case roll == 15:
			kind = pqClearPending
		case roll == 16:
			kind = pqCancelAll
		default:
			if b.Bool() {
				kind = pqAdvanceMs
			} else {
				kind = pqStop
			}
		}
		ops[i] = pqOp{
			Cfg:      cfg,
			Kind:     kind,
			FailTask: b.Byte()%4 == 0,
			Choice:   b.Byte() % 8,
			DeltaIdx: b.Byte() % byte(len(pqAdvanceChoices)),
		}
	}
	return ops
}

func shrinkPQOp(op pqOp) []pqOp {
	var out []pqOp
	if op.Kind == pqCompleteHoldPost {
		c := op
		c.Kind = pqCompleteOne
		out = append(out, c)
	}
	if op.FailTask {
		c := op
		c.FailTask = false
		out = append(out, c)
	}
	if op.Choice > 0 {
		c := op
		c.Choice = 0
		out = append(out, c)
	}
	return out
}

// Discrete virtual-time & UIContext.Post reference simulator for AsyncQueuer.
type refPQTaskState uint8

const (
	refQueued refPQTaskState = iota
	refRunning
	refDone
	refCancelled
)

type refPQTask struct {
	seq   int
	gen   int
	fail  bool
	state refPQTaskState
}

type refPostedFinish struct {
	seq       int
	gen       int
	fail      bool
	emitAtEnd bool
}

type refPQSim struct {
	cfg          pqConfig
	phase        int // 0=running, 1=paused, 2=stopped
	nowMs        int
	hasStarted   bool
	lastStartMs  int
	waitTimerDue int // -1 when none
	seq          int
	gen          int

	handles     []*refPQTask
	queue       []*refPQTask
	running     []*refPQTask // sorted by seq (matches seq%06d GatePool label order)
	uiPostQueue []refPostedFinish

	deliveredOK  []int
	deliveredErr []int
}

func newRefPQSim(cfg pqConfig) *refPQSim {
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	return &refPQSim{
		cfg:          cfg,
		waitTimerDue: -1,
	}
}

func (s *refPQSim) shouldEmit(t *refPQTask) bool {
	if s.phase == 2 || t.state == refCancelled || t.gen != s.gen {
		return false
	}
	if s.cfg.Stale != pace.KeepAll && t.seq < s.seq {
		return false
	}
	return true
}

func (s *refPQSim) recordDelivery(seq int, fail bool) {
	if fail {
		s.deliveredErr = append(s.deliveredErr, seq)
	} else {
		s.deliveredOK = append(s.deliveredOK, seq)
	}
}

func (s *refPQSim) pump() {
	for s.phase == 0 && len(s.queue) > 0 && len(s.running) < s.cfg.Concurrency {
		if s.cfg.WaitOn && s.hasStarted {
			nextStart := s.lastStartMs + pqWaitMs
			if s.nowMs < nextStart {
				s.waitTimerDue = nextStart
				break
			}
		}
		var t *refPQTask
		if s.cfg.Order == pace.LIFO {
			last := len(s.queue) - 1
			t = s.queue[last]
			s.queue = s.queue[:last]
		} else {
			t = s.queue[0]
			s.queue = s.queue[1:]
		}
		t.state = refRunning
		s.running = append(s.running, t)
		if s.cfg.WaitOn {
			s.hasStarted = true
			s.lastStartMs = s.nowMs
		}
	}
}

func (s *refPQSim) finishWorker(t *refPQTask, completed bool) {
	if idx := slices.Index(s.running, t); idx >= 0 {
		s.running = slices.Delete(s.running, idx, idx+1)
	}
	emit := completed && s.shouldEmit(t)
	if t.state == refRunning {
		t.state = refDone
	}
	if s.cfg.UseUI {
		s.uiPostQueue = append(s.uiPostQueue, refPostedFinish{
			seq:       t.seq,
			gen:       t.gen,
			fail:      t.fail,
			emitAtEnd: emit,
		})
		return
	}
	if s.phase == 0 {
		s.pump()
	}
	if emit {
		s.recordDelivery(t.seq, t.fail)
	}
}

func (s *refPQSim) drainUIPosts() {
	if !s.cfg.UseUI {
		return
	}
	for len(s.uiPostQueue) > 0 {
		item := s.uiPostQueue[0]
		s.uiPostQueue = s.uiPostQueue[1:]
		if s.phase == 2 {
			continue
		}
		emit := item.emitAtEnd
		if emit && (item.gen != s.gen || (s.cfg.Stale != pace.KeepAll && item.seq < s.seq)) {
			emit = false
		}
		if s.phase == 0 {
			s.pump()
		}
		if emit {
			s.recordDelivery(item.seq, item.fail)
		}
	}
}

func modelPaceAsyncQueue(ops []pqOp) []pqObs {
	if len(ops) == 0 {
		return nil
	}
	sim := newRefPQSim(ops[0].Cfg)
	out := make([]pqObs, len(ops))

	for i, op := range ops {
		acc := false
		cancelRet := false
		holdPost := false

		switch op.Kind {
		case pqEnqueue:
			if sim.phase == 2 {
				sim.handles = append(sim.handles, nil)
				break
			}
			if sim.cfg.MaxSize > 0 && len(sim.queue) >= sim.cfg.MaxSize {
				if sim.cfg.Drop == pace.DropOldest {
					evicted := sim.queue[0]
					sim.queue = sim.queue[1:]
					evicted.state = refCancelled
				} else {
					sim.handles = append(sim.handles, nil)
					break
				}
			}
			acc = true
			sim.seq++
			var cancelledInFlight []*refPQTask
			if sim.cfg.Stale == pace.CancelOlderInFlight {
				for _, rt := range sim.running {
					if rt.state == refRunning {
						rt.state = refCancelled
						cancelledInFlight = append(cancelledInFlight, rt)
					}
				}
			}
			nt := &refPQTask{
				seq:   sim.seq,
				gen:   sim.gen,
				fail:  op.FailTask,
				state: refQueued,
			}
			sim.handles = append(sim.handles, nt)
			sim.queue = append(sim.queue, nt)
			sim.pump()
			for _, ct := range cancelledInFlight {
				sim.finishWorker(ct, true)
			}

		case pqCompleteOne, pqCompleteHoldPost:
			holdPost = op.Kind == pqCompleteHoldPost && sim.cfg.UseUI
			if len(sim.running) > 0 {
				slices.SortFunc(sim.running, func(a, b *refPQTask) int {
					return cmp.Compare(a.seq, b.seq)
				})
				idx := int(op.Choice) % len(sim.running)
				target := sim.running[idx]
				sim.finishWorker(target, true)
			}

		case pqDrainUI:
			// Handled by end-of-step drainUIPosts.

		case pqCancelHandle:
			if len(sim.handles) > 0 {
				h := sim.handles[int(op.Choice)%len(sim.handles)]
				if h != nil {
					switch h.state {
					case refQueued:
						h.state = refCancelled
						if idx := slices.Index(sim.queue, h); idx >= 0 {
							sim.queue = slices.Delete(sim.queue, idx, idx+1)
						}
						if len(sim.queue) == 0 {
							sim.waitTimerDue = -1
						}
						cancelRet = true
					case refRunning:
						h.state = refCancelled
						cancelRet = true
						sim.finishWorker(h, true)
					}
				}
			}

		case pqPause:
			if sim.phase == 0 {
				sim.phase = 1
				sim.waitTimerDue = -1
			}

		case pqResume:
			if sim.phase == 1 {
				sim.phase = 0
				sim.pump()
			}

		case pqClearPending:
			for _, qt := range sim.queue {
				qt.state = refCancelled
			}
			sim.queue = nil
			sim.waitTimerDue = -1

		case pqCancelAll:
			sim.gen++
			for _, qt := range sim.queue {
				qt.state = refCancelled
			}
			sim.queue = nil
			sim.waitTimerDue = -1
			inFlight := slices.Clone(sim.running)
			for _, rt := range inFlight {
				rt.state = refCancelled
			}
			for _, rt := range inFlight {
				sim.finishWorker(rt, true)
			}

		case pqAdvanceMs:
			delta := pqAdvanceChoices[int(op.DeltaIdx)%len(pqAdvanceChoices)]
			targetMs := sim.nowMs + delta
			for sim.waitTimerDue >= 0 && sim.waitTimerDue <= targetMs {
				due := sim.waitTimerDue
				sim.nowMs = due
				sim.waitTimerDue = -1
				if sim.phase == 0 {
					sim.pump()
				}
			}
			sim.nowMs = targetMs

		case pqStop:
			if sim.phase != 2 {
				sim.phase = 2
				sim.gen++
				for _, qt := range sim.queue {
					qt.state = refCancelled
				}
				sim.queue = nil
				sim.waitTimerDue = -1
				inFlight := slices.Clone(sim.running)
				for _, rt := range inFlight {
					rt.state = refCancelled
				}
				for _, rt := range inFlight {
					sim.finishWorker(rt, true)
				}
			}
		}

		if !holdPost {
			sim.drainUIPosts()
		}

		out[i] = pqObs{
			Accepted:  acc,
			CancelRet: cancelRet,
			Status: pace.QueueStatus{
				Pending: len(sim.queue),
				Running: len(sim.running),
				Paused:  sim.phase == 1,
			},
			DeliveredSeqs:    slices.Clone(sim.deliveredOK),
			DeliveredErrSeqs: slices.Clone(sim.deliveredErr),
			MaxRunningOK:     true,
			WaitSpacingOK:    true,
			MonotonicStaleOK: true,
		}
	}
	return out
}

type pqTaskIn struct {
	seq  int
	fail bool
}

func drivePaceAsyncQueue(env *oracle.Env, ops []pqOp, observe func(int, string, pqObs), bypassPostStaleCheckMutant bool) {
	if len(ops) == 0 {
		return
	}
	cfg := ops[0].Cfg
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	gp := env.NewGatePool()

	var (
		mu              sync.Mutex
		nextSeq         int
		curRunning      int
		maxRunningOK    = true
		waitSpacingOK   = true
		hasStarted      bool
		lastStartAt     time.Time
		deliveredOK     []int
		deliveredErr    []int
		handles         []pace.TaskHandle
		postedWhenStale []pqTaskIn
	)

	var clk pace.Clock
	var tt *ui.Tester
	var q *pace.AsyncQueuer[pqTaskIn, int]

	waitDur := time.Duration(0)
	if cfg.WaitOn {
		waitDur = pqWaitMs * time.Millisecond
	}

	workerFn := func(ctx context.Context, in pqTaskIn) (int, error) {
		mu.Lock()
		now := clk.Now()
		curRunning++
		if curRunning > cfg.Concurrency {
			maxRunningOK = false
		}
		if cfg.WaitOn && hasStarted && now.Sub(lastStartAt) < waitDur {
			waitSpacingOK = false
		}
		hasStarted = true
		lastStartAt = now
		lbl := fmt.Sprintf("seq%06d", in.seq)
		mu.Unlock()

		ok := gp.Await(ctx, lbl)

		mu.Lock()
		curRunning--
		if ok && bypassPostStaleCheckMutant && cfg.UseUI {
			postedWhenStale = append(postedWhenStale, in)
		}
		mu.Unlock()

		if !ok {
			return 0, ctx.Err()
		}
		if in.fail {
			return 0, fmt.Errorf("%w:%d", errPaceTask, in.seq)
		}
		return in.seq, nil
	}

	qOpts := pace.AsyncQueueOptions[int]{
		Concurrency: cfg.Concurrency,
		MaxSize:     cfg.MaxSize,
		Order:       cfg.Order,
		Drop:        cfg.Drop,
		Stale:       cfg.Stale,
		Wait:        waitDur,
		OnSuccess: func(val int) {
			mu.Lock()
			deliveredOK = append(deliveredOK, val)
			mu.Unlock()
		},
		OnError: func(err error) {
			if err == nil {
				return
			}
			s := err.Error()
			if idx := strings.LastIndexByte(s, ':'); idx >= 0 {
				if v, convErr := strconv.Atoi(s[idx+1:]); convErr == nil {
					mu.Lock()
					deliveredErr = append(deliveredErr, v)
					mu.Unlock()
				}
			}
		},
	}

	var manualClk *pace.ManualClock
	if cfg.UseUI {
		// Initialize ManualClock at zero time.Time{} (same epoch as a fresh ui.Tester)
		// so UI frames drain UIContext.Post without adding 16ms frame jitter to Wait timers.
		manualClk = pace.NewManualClock(time.Time{})
		clk = manualClk
		tt = ui.NewTester(func() {
			opts := qOpts
			opts.Clock = manualClk
			q = pace.UseAsyncQueuer(workerFn, opts)
			st := q.StatusSignal().Get()
			ui.Textf("p:%d r:%d", st.Pending, st.Running)
		}, 240, 120)
		env.Defer(func() {
			q.Stop()
			tt.Close()
			env.Settle()
		})
	} else {
		manualClk = pace.NewManualClock(time.Time{})
		clk = manualClk
		qOpts.Clock = manualClk
		q = pace.NewAsyncQueuer(workerFn, qOpts)
		env.Defer(func() {
			q.Stop()
			env.Settle()
		})
	}
	env.Settle()

	drainUI := func() {
		env.Settle()
		if tt != nil {
			tt.Frame()
			env.Settle()
			tt.Frame()
			env.Settle()
			if bypassPostStaleCheckMutant {
				mu.Lock()
				extra := slices.Clone(postedWhenStale)
				postedWhenStale = nil
				for _, it := range extra {
					if !slices.Contains(deliveredOK, it.seq) && !slices.Contains(deliveredErr, it.seq) {
						if it.fail {
							deliveredErr = append(deliveredErr, it.seq)
						} else {
							deliveredOK = append(deliveredOK, it.seq)
						}
					}
				}
				mu.Unlock()
			}
		}
	}

	for step, op := range ops {
		acc := false
		cancelRet := false
		holdPost := false

		switch op.Kind {
		case pqEnqueue:
			// Predict whether q will accept so input seq matches q.seq (1, 2, ...).
			st := q.PeekStatus()
			willAccept := true
			// Note: PeekStatus does not expose stopped, so check if Enqueue accepts;
			// q increments q.seq iff accepted!
			candSeq := nextSeq + 1
			h, ok := q.Enqueue(pqTaskIn{seq: candSeq, fail: op.FailTask})
			if ok {
				nextSeq = candSeq
				acc = true
				handles = append(handles, h)
			} else {
				_ = st
				_ = willAccept
				handles = append(handles, pace.TaskHandle{})
			}
			env.Settle()

		case pqCompleteOne, pqCompleteHoldPost:
			holdPost = op.Kind == pqCompleteHoldPost && cfg.UseUI
			gp.ReleaseOne(int(op.Choice))
			env.Settle()

		case pqDrainUI:
			// Drained below.

		case pqCancelHandle:
			if len(handles) > 0 {
				h := handles[int(op.Choice)%len(handles)]
				cancelRet = h.Cancel()
			}
			env.Settle()

		case pqPause:
			q.Pause()
			env.Settle()

		case pqResume:
			q.Resume()
			env.Settle()

		case pqClearPending:
			q.ClearPending()
			env.Settle()

		case pqCancelAll:
			q.CancelAll()
			env.Settle()

		case pqAdvanceMs:
			delta := time.Duration(pqAdvanceChoices[int(op.DeltaIdx)%len(pqAdvanceChoices)]) * time.Millisecond
			// Step ManualClock one due timer at a time so UIContext.Post wait-timer callbacks
			// drain on the UI thread at their exact due timestamp when multiple Wait intervals span delta.
			rem := delta
			for rem > 0 {
				stepDur := min(rem, 10*time.Millisecond)
				manualClk.Advance(stepDur)
				rem -= stepDur
				env.Settle()
				if tt != nil && !holdPost {
					tt.Frame()
					env.Settle()
				}
			}

		case pqStop:
			q.Stop()
			env.Settle()
		}

		if !holdPost {
			drainUI()
		}

		mu.Lock()
		dOK := slices.Clone(deliveredOK)
		dErr := slices.Clone(deliveredErr)
		mRunOK := maxRunningOK
		wSpOK := waitSpacingOK
		mu.Unlock()

		monoOK := true
		if cfg.Stale != pace.KeepAll {
			allSeqs := slices.Concat(dOK, dErr)
			// Verify delivered sequence numbers in arrival order too: combine via monotonic check on dOK and dErr individually.
			for k := 1; k < len(dOK); k++ {
				if dOK[k] <= dOK[k-1] {
					monoOK = false
				}
			}
			for k := 1; k < len(dErr); k++ {
				if dErr[k] <= dErr[k-1] {
					monoOK = false
				}
			}
			_ = allSeqs
		}

		observe(step, "step", pqObs{
			Accepted:         acc,
			CancelRet:        cancelRet,
			Status:           q.PeekStatus(),
			DeliveredSeqs:    dOK,
			DeliveredErrSeqs: dErr,
			MaxRunningOK:     mRunOK,
			WaitSpacingOK:    wSpOK,
			MonotonicStaleOK: monoOK,
		})
	}

	q.Stop()
	drainUI()
}

func propPaceAsyncQueue() oracle.Property[pqOp, pqObs, pqObs] {
	const lawID = "L-PACE-1"
	return oracle.Property[pqOp, pqObs, pqObs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Inside synctest across Enqueue, TaskHandle.Cancel, Pause, Resume, ClearPending, CancelAll, Stop, " +
				"FIFO/LIFO, DropNone/DropOldest/DropNewest, KeepAll/CancelOlderInFlight/DiscardOlderResults, and Wait > 0: " +
				"concurrent running tasks never exceed Concurrency, start timestamps satisfy t_k - t_{k-1} >= Wait, " +
				"DiscardOlderResults / CancelOlderInFlight / CancelAll fence stale results even across the UIContext.Post delivery gap, " +
				"and Stop() leaves Status == {0, 0, false} with zero leaked goroutines or timers.",
			Authority: "pace/asyncqueue.go + pace/use.go GoDoc & RFC Section 4.2.11 (L-PACE-1)",
			Limits:    "Throttler and Debouncer are owned by L-PACE-2; Batcher and RateLimiter are owned by L-PACE-3.",
		},
		Owns:       []string{"NewAsyncQueuer", "UseAsyncQueuer", "AsyncQueuer.Enqueue", "TaskHandle.Cancel", "AsyncQueuer.Pause", "AsyncQueuer.Resume", "AsyncQueuer.ClearPending", "AsyncQueuer.CancelAll", "AsyncQueuer.Stop"},
		SyncTest:   true,
		Decode:     decodePQOps,
		ShrinkOp:   shrinkPQOp,
		FormatOp:   formatPQOp,
		DigestObs:  formatPQObs,
		FixedSeeds: []uint64{0x9ace_1001, 0x9ace_1002, 0x9ace_1003, 0x9ace_1004, 0x9ace_1005},
		States: []string{
			"ui-post-queued-then-newer-enqueue-discards-stale",
			"wait-spacing-defers-second-task-until-elapsed",
			"drop-oldest-evicts-queued-head-and-cancels-handle",
		},
		Constructed: []oracle.Constructed[pqOp]{
			{
				Name:   "ui-post-gap-fenced-by-newer-enqueue",
				Enters: []string{"ui-post-queued-then-newer-enqueue-discards-stale"},
				Build: func(base []pqOp) []pqOp {
					cfg := pqConfig{
						Concurrency: 1,
						Order:       pace.FIFO,
						Stale:       pace.DiscardOlderResults,
						UseUI:       true,
					}
					prefix := []pqOp{
						{Cfg: cfg, Kind: pqEnqueue},          // seq=1 starts
						{Cfg: cfg, Kind: pqCompleteHoldPost}, // seq=1 finishes worker & queues UIContext.Post
						{Cfg: cfg, Kind: pqEnqueue},          // seq=2 enqueued BEFORE UI drains Post!
						{Cfg: cfg, Kind: pqDrainUI},          // UI drains seq=1's Post -> dropped!
						{Cfg: cfg, Kind: pqCompleteOne},      // seq=2 finishes -> delivered [2]
					}
					for i := range base {
						base[i].Cfg = cfg
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
			{
				Name: "wait-spacing-and-drop-oldest-eviction",
				Enters: []string{
					"wait-spacing-defers-second-task-until-elapsed",
					"drop-oldest-evicts-queued-head-and-cancels-handle",
				},
				Build: func(base []pqOp) []pqOp {
					cfg := pqConfig{
						Concurrency: 2,
						MaxSize:     2,
						Order:       pace.LIFO,
						Drop:        pace.DropOldest,
						Stale:       pace.KeepAll,
						WaitOn:      true,
					}
					prefix := []pqOp{
						{Cfg: cfg, Kind: pqEnqueue},                 // seq=1 starts at t=0
						{Cfg: cfg, Kind: pqEnqueue},                 // seq=2 queued (Wait=50ms active!)
						{Cfg: cfg, Kind: pqEnqueue},                 // seq=3 queued (queue=[2,3], len==2==MaxSize)
						{Cfg: cfg, Kind: pqEnqueue},                 // seq=4 evicts oldest seq=2! (queue=[3,4])
						{Cfg: cfg, Kind: pqCancelHandle, Choice: 1}, // handle[1] (evicted seq=2) -> Cancel()==false!
						{Cfg: cfg, Kind: pqAdvanceMs, DeltaIdx: 2},  // +50ms -> LIFO pops seq=4 and starts it!
						{Cfg: cfg, Kind: pqCompleteOne, Choice: 0},
						{Cfg: cfg, Kind: pqCompleteOne, Choice: 0},
					}
					for i := range base {
						base[i].Cfg = cfg
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Fixed: []oracle.Fixed[pqOp]{
			{
				Name:   "zero_epoch_clock_enforces_wait_spacing",
				Enters: []string{"wait-spacing-defers-second-task-until-elapsed"},
				Ops: []pqOp{
					{Cfg: pqConfig{Concurrency: 2, MaxSize: 2, Order: 1, Drop: 1, Stale: 0, WaitOn: true, UseUI: false}, Kind: pqEnqueue, FailTask: false, Choice: 0, DeltaIdx: 0},
					{Cfg: pqConfig{Concurrency: 2, MaxSize: 2, Order: 1, Drop: 1, Stale: 0, WaitOn: true, UseUI: false}, Kind: pqEnqueue, FailTask: false, Choice: 0, DeltaIdx: 0},
				},
			},
		},
		Model: modelPaceAsyncQueue,
		Reached: func(ops []pqOp, trace []oracle.Record[pqObs], _ []pqObs) []string {
			var out []string
			sawPostFence, sawWaitDefer, sawDropOldest := false, false, false
			heldPost := false
			enqueuedDuringHold := false
			queuedCountBefore := 0

			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if op.Cfg.UseUI && op.Cfg.Stale != pace.KeepAll && op.Kind == pqCompleteHoldPost {
					heldPost = true
				} else if heldPost && op.Kind == pqEnqueue && v.Accepted {
					enqueuedDuringHold = true
				} else if enqueuedDuringHold && !sawPostFence {
					sawPostFence = true
					out = append(out, "ui-post-queued-then-newer-enqueue-discards-stale")
				}
				if op.Cfg.WaitOn && v.Status.Running < op.Cfg.Concurrency && v.Status.Pending > 0 && !v.Status.Paused && !sawWaitDefer {
					sawWaitDefer = true
					out = append(out, "wait-spacing-defers-second-task-until-elapsed")
				}
				if op.Cfg.MaxSize > 0 && op.Cfg.Drop == pace.DropOldest && op.Kind == pqEnqueue &&
					queuedCountBefore == op.Cfg.MaxSize && v.Accepted && v.Status.Pending == op.Cfg.MaxSize && !sawDropOldest {
					sawDropOldest = true
					out = append(out, "drop-oldest-evicts-queued-head-and-cancels-handle")
				}
				queuedCountBefore = v.Status.Pending
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []pqOp, observe func(int, string, pqObs)) {
			drivePaceAsyncQueue(env, ops, observe, false)
		},
		Check: func(_ []pqOp, trace []oracle.Record[pqObs], expected []pqObs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.MaxRunningOK {
					return oracle.Violate(rec.Step, "concurrency-bound", lawID,
						"running workers exceeded Concurrency: "+formatPQObs(got))
				}
				if !got.WaitSpacingOK {
					return oracle.Violate(rec.Step, "wait-start-spacing", lawID,
						"task started before Wait elapsed since previous task start: "+formatPQObs(got))
				}
				if !got.MonotonicStaleOK {
					return oracle.Violate(rec.Step, "stale-monotonic-seq", lawID,
						"stale policy delivered out-of-order sequence number: "+formatPQObs(got))
				}
				if v := oracle.DiffersSlice(rec.Step, "delivered-seqs", lawID, got.DeliveredSeqs, want.DeliveredSeqs, fmtIntSlice); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "asyncqueue-state", lawID, got, want, eqPQObs, formatPQObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[pqOp, pqObs]{
			{
				Name:            "deliver-stale-uicontext-post-after-newer-enqueue",
				LawID:           lawID,
				ConstructedName: "ui-post-gap-fenced-by-newer-enqueue",
				MutantDriver: func(env *oracle.Env, ops []pqOp, observe func(int, string, pqObs)) {
					drivePaceAsyncQueue(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOraclePaceAsyncQueue(t *testing.T) {
	prop := propPaceAsyncQueue()
	prop.RunTest(t)
}

func FuzzOraclePaceAsyncQueue(f *testing.F) {
	prop := propPaceAsyncQueue()
	prop.RunFuzz(f)
}

// =============================================================================
// L-PACE-2: Throttler TriggerNow & Debouncer MaxWait Virtual-Time Timelines
// =============================================================================

const (
	p2IntervalMs = 100
	p2WaitMs     = 100
	p2MaxWaitMs  = 240
)

type p2OpKind uint8

const (
	p2ThrottleTrigger p2OpKind = iota
	p2ThrottleTriggerNow
	p2ThrottleFlush
	p2ThrottleCancel
	p2DebounceTrigger
	p2DebounceFlush
	p2DebounceCancel
	p2AdvanceMs
)

var p2KindNames = [...]string{
	"p2ThrottleTrigger", "p2ThrottleTriggerNow", "p2ThrottleFlush", "p2ThrottleCancel",
	"p2DebounceTrigger", "p2DebounceFlush", "p2DebounceCancel", "p2AdvanceMs",
}

var p2AdvanceChoices = [...]int{30, 50, 70, 100, 130}

type p2Op struct {
	ThEdge    pace.ThrottleEdge // read from ops[0]
	DbEdge    pace.Edge         // read from ops[0]
	DbMaxWait bool              // read from ops[0]
	Kind      p2OpKind
	Val       int
	DeltaIdx  uint8
}

type p2Obs struct {
	ThPending      bool
	ThNextOffsetMs int
	ThRet          bool
	ThEmitted      []int

	DbPending bool
	DbRet     bool
	DbEmitted []int
}

func eqP2Obs(a, b p2Obs) bool {
	return a.ThPending == b.ThPending &&
		a.ThNextOffsetMs == b.ThNextOffsetMs &&
		a.ThRet == b.ThRet &&
		slices.Equal(a.ThEmitted, b.ThEmitted) &&
		a.DbPending == b.DbPending &&
		a.DbRet == b.DbRet &&
		slices.Equal(a.DbEmitted, b.DbEmitted)
}

func formatP2Op(op p2Op) string {
	kind := "p2OpKind(0)"
	if int(op.Kind) < len(p2KindNames) {
		kind = p2KindNames[op.Kind]
	}
	return fmt.Sprintf("p2Op{ThEdge: %d, DbEdge: %d, DbMaxWait: %v, Kind: %s, Val: %d, DeltaIdx: %d}",
		op.ThEdge, op.DbEdge, op.DbMaxWait, kind, op.Val, op.DeltaIdx)
}

func formatP2Obs(o p2Obs) string {
	return fmt.Sprintf("th{pend=%v next=%dms ret=%v out=%v} db{pend=%v ret=%v out=%v}",
		o.ThPending, o.ThNextOffsetMs, o.ThRet, o.ThEmitted,
		o.DbPending, o.DbRet, o.DbEmitted)
}

func decodeP2Ops(b *oracle.ByteStream) []p2Op {
	thEdge := pace.ThrottleEdge(b.Byte() % 3)
	dbEdge := pace.Edge(b.Byte() % 3)
	dbMax := b.Bool()
	n := b.Len(6, 26)
	ops := make([]p2Op, n)
	for i := range n {
		ops[i] = p2Op{
			ThEdge:    thEdge,
			DbEdge:    dbEdge,
			DbMaxWait: dbMax,
			Kind:      p2OpKind(b.Byte() % byte(len(p2KindNames))),
			Val:       (i + 1) * 10,
			DeltaIdx:  b.Byte() % byte(len(p2AdvanceChoices)),
		}
	}
	return ops
}

func shrinkP2Op(op p2Op) []p2Op {
	var out []p2Op
	if op.DeltaIdx > 0 {
		c := op
		c.DeltaIdx = 0
		out = append(out, c)
	}
	return out
}

// Discrete virtual-time simulator for Throttler + Debouncer.
type refP2Sim struct {
	thEdge pace.ThrottleEdge
	dbEdge pace.Edge
	maxW   int

	nowMs int

	// Throttler state: 0=idle, 1=cooling, 2=coolingTrailing
	thPhase   int
	thLatest  int
	thNextDue int
	thOut     []int

	// Debouncer state: 0=idle, 1=cooling, 2=pending
	dbPhase   int
	dbLatest  int
	dbFirstAt int
	dbDueAt   int
	dbOut     []int
}

func (s *refP2Sim) thCooling() bool {
	return s.thPhase == 1 && s.nowMs < s.thNextDue
}

func (s *refP2Sim) fireThTimer() {
	if s.thPhase != 2 || s.nowMs < s.thNextDue {
		return
	}
	val := s.thLatest
	s.thPhase = 0
	s.thNextDue = 0
	if s.thEdge == pace.ThrottleLeadingTrailing {
		s.thPhase = 1
		s.thNextDue = s.nowMs + p2IntervalMs
	}
	s.thOut = append(s.thOut, val)
}

func (s *refP2Sim) fireDbTimer() {
	if s.dbPhase == 0 || s.nowMs < s.dbDueAt {
		return
	}
	if s.dbPhase == 1 {
		s.dbPhase = 0
		s.dbFirstAt = 0
		s.dbDueAt = 0
		return
	}
	val := s.dbLatest
	s.dbPhase = 0
	s.dbFirstAt = 0
	s.dbDueAt = 0
	s.dbOut = append(s.dbOut, val)
}

func (s *refP2Sim) dbDelayOrImmediate() (delay int, immediate bool) {
	if s.maxW > 0 {
		rem := (s.dbFirstAt + s.maxW) - s.nowMs
		if rem <= 0 {
			return 0, true
		}
		if rem < p2WaitMs {
			return rem, false
		}
	}
	return p2WaitMs, false
}

func modelPaceThrottleDebounce(ops []p2Op) []p2Obs {
	if len(ops) == 0 {
		return nil
	}
	maxW := 0
	if ops[0].DbMaxWait {
		maxW = p2MaxWaitMs
	}
	sim := &refP2Sim{
		thEdge: ops[0].ThEdge,
		dbEdge: ops[0].DbEdge,
		maxW:   maxW,
	}
	out := make([]p2Obs, len(ops))

	for i, op := range ops {
		thRet := false
		dbRet := false

		switch op.Kind {
		case p2ThrottleTrigger:
			if sim.thPhase == 2 {
				sim.thLatest = op.Val
			} else if sim.thCooling() {
				if sim.thEdge != pace.ThrottleLeading {
					sim.thLatest = op.Val
					sim.thPhase = 2
				}
			} else if sim.thEdge == pace.ThrottleTrailing {
				sim.thNextDue = sim.nowMs + p2IntervalMs
				sim.thLatest = op.Val
				sim.thPhase = 2
			} else {
				sim.thPhase = 1
				sim.thNextDue = sim.nowMs + p2IntervalMs
				sim.thOut = append(sim.thOut, op.Val)
			}

		case p2ThrottleTriggerNow:
			sim.thPhase = 1
			sim.thNextDue = sim.nowMs + p2IntervalMs
			sim.thOut = append(sim.thOut, op.Val)

		case p2ThrottleFlush:
			if sim.thPhase == 2 {
				val := sim.thLatest
				sim.thPhase = 0
				sim.thNextDue = 0
				sim.thOut = append(sim.thOut, val)
				thRet = true
			}

		case p2ThrottleCancel:
			thRet = sim.thPhase == 2 || sim.thCooling()
			sim.thPhase = 0
			sim.thNextDue = 0

		case p2DebounceTrigger:
			switch sim.dbPhase {
			case 0:
				switch sim.dbEdge {
				case pace.EdgeLeading:
					sim.dbPhase = 1
					sim.dbDueAt = sim.nowMs + p2WaitMs
					sim.dbOut = append(sim.dbOut, op.Val)
				case pace.EdgeBoth:
					sim.dbPhase = 1
					sim.dbFirstAt = sim.nowMs
					sim.dbDueAt = sim.nowMs + p2WaitMs
					sim.dbOut = append(sim.dbOut, op.Val)
				default:
					sim.dbPhase = 2
					sim.dbLatest = op.Val
					sim.dbFirstAt = sim.nowMs
					delay := p2WaitMs
					if sim.maxW > 0 && sim.maxW < delay {
						delay = sim.maxW
					}
					sim.dbDueAt = sim.nowMs + delay
				}
			case 1:
				if sim.dbEdge == pace.EdgeLeading {
					sim.dbDueAt = sim.nowMs + p2WaitMs
				} else {
					delay, imm := sim.dbDelayOrImmediate()
					if imm {
						sim.dbPhase = 0
						sim.dbFirstAt = 0
						sim.dbDueAt = 0
						sim.dbOut = append(sim.dbOut, op.Val)
					} else {
						sim.dbPhase = 2
						sim.dbLatest = op.Val
						sim.dbDueAt = sim.nowMs + delay
					}
				}
			case 2:
				delay, imm := sim.dbDelayOrImmediate()
				if imm {
					sim.dbPhase = 0
					sim.dbFirstAt = 0
					sim.dbDueAt = 0
					sim.dbOut = append(sim.dbOut, op.Val)
				} else {
					sim.dbLatest = op.Val
					sim.dbDueAt = sim.nowMs + delay
				}
			}

		case p2DebounceFlush:
			if sim.dbPhase == 2 {
				val := sim.dbLatest
				sim.dbPhase = 0
				sim.dbFirstAt = 0
				sim.dbDueAt = 0
				sim.dbOut = append(sim.dbOut, val)
				dbRet = true
			}

		case p2DebounceCancel:
			if sim.dbPhase != 0 {
				sim.dbPhase = 0
				sim.dbFirstAt = 0
				sim.dbDueAt = 0
				dbRet = true
			}

		case p2AdvanceMs:
			target := sim.nowMs + p2AdvanceChoices[int(op.DeltaIdx)%len(p2AdvanceChoices)]
			for {
				nextTh := -1
				if sim.thPhase == 2 && sim.thNextDue <= target {
					nextTh = sim.thNextDue
				}
				nextDb := -1
				if sim.dbPhase != 0 && sim.dbDueAt <= target {
					nextDb = sim.dbDueAt
				}
				if nextTh < 0 && nextDb < 0 {
					break
				}
				if nextTh >= 0 && (nextDb < 0 || nextTh <= nextDb) {
					sim.nowMs = nextTh
					sim.fireThTimer()
				} else {
					sim.nowMs = nextDb
					sim.fireDbTimer()
				}
			}
			sim.nowMs = target
		}

		nextOff := 0
		if sim.thPhase == 2 || sim.thCooling() {
			nextOff = sim.thNextDue - sim.nowMs
		}

		out[i] = p2Obs{
			ThPending:      sim.thPhase == 2,
			ThNextOffsetMs: nextOff,
			ThRet:          thRet,
			ThEmitted:      slices.Clone(sim.thOut),
			DbPending:      sim.dbPhase == 2,
			DbRet:          dbRet,
			DbEmitted:      slices.Clone(sim.dbOut),
		}
	}
	return out
}

func drivePaceThrottleDebounce(env *oracle.Env, ops []p2Op, observe func(int, string, p2Obs), leakTrailingOnTriggerNowMutant bool) {
	if len(ops) == 0 {
		return
	}
	var (
		mu    sync.Mutex
		thOut []int
		dbOut []int
	)
	clk := pace.RealClock()

	th := pace.NewThrottler(func(v int) {
		mu.Lock()
		thOut = append(thOut, v)
		mu.Unlock()
	}, pace.ThrottleOptions{
		Interval: p2IntervalMs * time.Millisecond,
		Edge:     ops[0].ThEdge,
		Clock:    clk,
	})

	maxWait := time.Duration(0)
	if ops[0].DbMaxWait {
		maxWait = p2MaxWaitMs * time.Millisecond
	}
	db := pace.NewDebouncer(func(v int) {
		mu.Lock()
		dbOut = append(dbOut, v)
		mu.Unlock()
	}, pace.DebounceOptions{
		Wait:    p2WaitMs * time.Millisecond,
		MaxWait: maxWait,
		Edge:    ops[0].DbEdge,
		Clock:   clk,
	})

	env.Defer(func() {
		th.Cancel()
		db.Cancel()
		env.Settle()
	})

	var leakedVal int
	var hasLeaked bool

	for step, op := range ops {
		thRet := false
		dbRet := false

		switch op.Kind {
		case p2ThrottleTrigger:
			leakedVal = op.Val
			th.Trigger(op.Val)
		case p2ThrottleTriggerNow:
			wasPend := th.PeekPending()
			th.TriggerNow(op.Val)
			if leakTrailingOnTriggerNowMutant && wasPend {
				hasLeaked = true
			}
		case p2ThrottleFlush:
			thRet = th.Flush()
		case p2ThrottleCancel:
			thRet = th.Cancel()
		case p2DebounceTrigger:
			db.Trigger(op.Val)
		case p2DebounceFlush:
			dbRet = db.Flush()
		case p2DebounceCancel:
			dbRet = db.Cancel()
		case p2AdvanceMs:
			delta := time.Duration(p2AdvanceChoices[int(op.DeltaIdx)%len(p2AdvanceChoices)]) * time.Millisecond
			env.Advance(delta)
			if leakTrailingOnTriggerNowMutant && hasLeaked {
				hasLeaked = false
				mu.Lock()
				thOut = append(thOut, leakedVal)
				mu.Unlock()
			}
		}
		env.Settle()

		now := clk.Now()
		nextOff := int(th.NextAllowedAt().Sub(now) / time.Millisecond)

		mu.Lock()
		tSnap := slices.Clone(thOut)
		dSnap := slices.Clone(dbOut)
		mu.Unlock()

		observe(step, "step", p2Obs{
			ThPending:      th.PeekPending(),
			ThNextOffsetMs: nextOff,
			ThRet:          thRet,
			ThEmitted:      tSnap,
			DbPending:      db.PeekPending(),
			DbRet:          dbRet,
			DbEmitted:      dSnap,
		})
	}

	th.Cancel()
	db.Cancel()
	env.Settle()
}

func propPaceThrottleDebounce() oracle.Property[p2Op, p2Obs, p2Obs] {
	const lawID = "L-PACE-2"
	return oracle.Property[p2Op, p2Obs, p2Obs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Inside synctest, Throttler.Trigger emits at most once per Interval according to ThrottleEdge; " +
				"TriggerNow(v) cancels any queued trailing timer, sets Pending() == false, invokes fn(v) synchronously, " +
				"and enforces a fresh timer-free Interval cooldown; Debouncer with MaxWait > 0 fires at least once every MaxWait " +
				"during continuous sub-Wait bursts and cancels cleanly without leaked timers.",
			Authority: "pace/throttle.go + pace/debounce.go GoDoc & RFC Section 4.2.11 (L-PACE-2)",
			Limits:    "AsyncQueuer is owned by L-PACE-1; Batcher and RateLimiter are owned by L-PACE-3.",
		},
		Owns:       []string{"NewThrottler", "Throttler.Trigger", "Throttler.TriggerNow", "Throttler.Flush", "Throttler.Cancel", "Throttler.NextAllowedAt", "NewDebouncer", "Debouncer.Trigger", "Debouncer.Flush", "Debouncer.Cancel"},
		SyncTest:   true,
		Decode:     decodeP2Ops,
		ShrinkOp:   shrinkP2Op,
		FormatOp:   formatP2Op,
		DigestObs:  formatP2Obs,
		FixedSeeds: []uint64{0x9ace_2001, 0x9ace_2002, 0x9ace_2003, 0x9ace_2004, 0x9ace_2005},
		States: []string{
			"throttler-trailing-pending-overridden-by-triggernow",
			"debouncer-continuous-burst-hits-maxwait",
		},
		Constructed: []oracle.Constructed[p2Op]{
			{
				Name: "triggernow-cancels-trailing-and-continuous-burst-hits-maxwait",
				Enters: []string{
					"throttler-trailing-pending-overridden-by-triggernow",
					"debouncer-continuous-burst-hits-maxwait",
				},
				Build: func(base []p2Op) []p2Op {
					thE := pace.ThrottleLeadingTrailing
					dbE := pace.EdgeTrailing
					prefix := []p2Op{
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2ThrottleTrigger, Val: 10},    // leading 10, cooling
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2ThrottleTrigger, Val: 20},    // trailing 20 pending
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2AdvanceMs, DeltaIdx: 0},      // +30ms
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2ThrottleTriggerNow, Val: 99}, // drops 20, fires 99, fresh 100ms cooldown
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2DebounceTrigger, Val: 101},   // t_db=0, due 100, maxDue 240
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2AdvanceMs, DeltaIdx: 2},      // +70ms (<100ms Wait)
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2DebounceTrigger, Val: 102},   // t_db=70
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2AdvanceMs, DeltaIdx: 2},      // +70ms (t_db=140)
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2DebounceTrigger, Val: 103},   // t_db=140
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2AdvanceMs, DeltaIdx: 2},      // +70ms (t_db=210)
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2DebounceTrigger, Val: 104},   // t_db=210, remainingMax=30ms!
						{ThEdge: thE, DbEdge: dbE, DbMaxWait: true, Kind: p2AdvanceMs, DeltaIdx: 1},      // +50ms -> fires 104 at MaxWait=240ms!
					}
					for i := range base {
						base[i].ThEdge = thE
						base[i].DbEdge = dbE
						base[i].DbMaxWait = true
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: modelPaceThrottleDebounce,
		Reached: func(ops []p2Op, trace []oracle.Record[p2Obs], _ []p2Obs) []string {
			var out []string
			sawTriggerNowOverride, sawMaxWait := false, false
			subWaitBurst := 0
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if i > 0 && trace[i-1].Value.ThPending && op.Kind == p2ThrottleTriggerNow &&
					!v.ThPending && v.ThNextOffsetMs == p2IntervalMs && !sawTriggerNowOverride {
					sawTriggerNowOverride = true
					out = append(out, "throttler-trailing-pending-overridden-by-triggernow")
				}
				if op.DbMaxWait {
					switch op.Kind {
					case p2DebounceTrigger:
						subWaitBurst++
					case p2AdvanceMs:
						d := p2AdvanceChoices[int(op.DeltaIdx)%len(p2AdvanceChoices)]
						if d >= p2WaitMs {
							subWaitBurst = 0
						} else if i > 0 && subWaitBurst >= 3 && len(v.DbEmitted) > len(trace[i-1].Value.DbEmitted) && !sawMaxWait {
							sawMaxWait = true
							out = append(out, "debouncer-continuous-burst-hits-maxwait")
						}
					case p2DebounceCancel, p2DebounceFlush:
						subWaitBurst = 0
					}
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []p2Op, observe func(int, string, p2Obs)) {
			drivePaceThrottleDebounce(env, ops, observe, false)
		},
		Check: func(_ []p2Op, trace []oracle.Record[p2Obs], expected []p2Obs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if v := oracle.DiffersSlice(rec.Step, "throttler-emitted", lawID, got.ThEmitted, want.ThEmitted, fmtIntSlice); !v.Pass {
					return v
				}
				if v := oracle.DiffersSlice(rec.Step, "debouncer-emitted", lawID, got.DbEmitted, want.DbEmitted, fmtIntSlice); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "throttle-debounce-state", lawID, got, want, eqP2Obs, formatP2Obs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[p2Op, p2Obs]{
			{
				Name:            "leak-queued-trailing-value-after-triggernow",
				LawID:           lawID,
				ConstructedName: "triggernow-cancels-trailing-and-continuous-burst-hits-maxwait",
				MutantDriver: func(env *oracle.Env, ops []p2Op, observe func(int, string, p2Obs)) {
					drivePaceThrottleDebounce(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOraclePaceThrottleDebounce(t *testing.T) {
	prop := propPaceThrottleDebounce()
	prop.RunTest(t)
}

func FuzzOraclePaceThrottleDebounce(f *testing.F) {
	prop := propPaceThrottleDebounce()
	prop.RunFuzz(f)
}

// =============================================================================
// L-PACE-3: Batcher Conservation & RateLimiter Exact RetryAfter() Admission
// =============================================================================

const (
	p3BatchMaxSize   = 3
	p3BatchMaxWaitMs = 100
	p3Limit          = 3
	p3Burst          = 7
	p3WindowNs       = int64(120 * time.Millisecond)
)

type p3OpKind uint8

const (
	p3BatchAdd p3OpKind = iota
	p3BatchFlush
	p3BatchCancel
	p3RLAllowN
	p3RLSleepExactRetryAfter
	p3RLReset
	p3AdvanceMs
)

var p3KindNames = [...]string{
	"p3BatchAdd", "p3BatchFlush", "p3BatchCancel",
	"p3RLAllowN", "p3RLSleepExactRetryAfter", "p3RLReset", "p3AdvanceMs",
}

var p3AdvanceChoices = [...]int{25, 45, 100, 125}

type p3Op struct {
	Strategy pace.RateLimitStrategy // read from ops[0]
	Kind     p3OpKind
	N        int // -1..5 for AllowN
	DeltaIdx uint8
}

type p3Obs struct {
	BatchPending        int
	BatchRet            bool
	BatchCount          int
	BatchFlatDelivered  []int
	BatchConservationOK bool

	RLAllowed         bool
	RLRemaining       int
	RLRetryAfterNs    int64
	RLExactBoundaryOK bool
}

func eqP3Obs(a, b p3Obs) bool {
	return a.BatchPending == b.BatchPending &&
		a.BatchRet == b.BatchRet &&
		a.BatchCount == b.BatchCount &&
		slices.Equal(a.BatchFlatDelivered, b.BatchFlatDelivered) &&
		a.BatchConservationOK == b.BatchConservationOK &&
		a.RLAllowed == b.RLAllowed &&
		a.RLRemaining == b.RLRemaining &&
		a.RLRetryAfterNs == b.RLRetryAfterNs &&
		a.RLExactBoundaryOK == b.RLExactBoundaryOK
}

func formatP3Op(op p3Op) string {
	kind := "p3OpKind(0)"
	if int(op.Kind) < len(p3KindNames) {
		kind = p3KindNames[op.Kind]
	}
	return fmt.Sprintf("p3Op{Strategy: %d, Kind: %s, N: %d, DeltaIdx: %d}",
		op.Strategy, kind, op.N, op.DeltaIdx)
}

func formatP3Obs(o p3Obs) string {
	return fmt.Sprintf("batch{pend=%d ret=%v cnt=%d flat=%v consOK=%v} rl{allow=%v rem=%d raNs=%d exactOK=%v}",
		o.BatchPending, o.BatchRet, o.BatchCount, o.BatchFlatDelivered, o.BatchConservationOK,
		o.RLAllowed, o.RLRemaining, o.RLRetryAfterNs, o.RLExactBoundaryOK)
}

func decodeP3Ops(b *oracle.ByteStream) []p3Op {
	strat := pace.RateLimitStrategy(b.Byte() % 2)
	n := b.Len(6, 26)
	ops := make([]p3Op, n)
	for i := range n {
		ops[i] = p3Op{
			Strategy: strat,
			Kind:     p3OpKind(b.Byte() % byte(len(p3KindNames))),
			N:        b.IntRange(-1, 7),
			DeltaIdx: b.Byte() % byte(len(p3AdvanceChoices)),
		}
	}
	return ops
}

func shrinkP3Op(op p3Op) []p3Op {
	var out []p3Op
	if op.N > 1 {
		c := op
		c.N = 1
		out = append(out, c)
	}
	return out
}

// Naive conservation + exact integer sub-token / timestamp-slice simulator for L-PACE-3.
type refP3Sim struct {
	strat pace.RateLimitStrategy
	nowNs int64

	// Batcher
	nextItem      int
	buf           []int
	batchDueNs    int64 // -1 when none
	batchCount    int
	flatDelivered []int

	// RateLimiter (TokenBucket uses sub-units where 1 token == p3WindowNs units; SlidingWindow uses plain timestamp slice)
	tbUnits      int64
	tbLastRefill int64
	swAccepted   []int64
}

func newRefP3Sim(strat pace.RateLimitStrategy) *refP3Sim {
	return &refP3Sim{
		strat:      strat,
		batchDueNs: -1,
		tbUnits:    int64(p3Burst) * p3WindowNs,
	}
}

func (s *refP3Sim) advanceTo(targetNs int64) {
	if s.batchDueNs >= 0 && s.batchDueNs <= targetNs {
		if len(s.buf) > 0 {
			s.flatDelivered = append(s.flatDelivered, s.buf...)
			s.buf = nil
			s.batchCount++
		}
		s.batchDueNs = -1
	}
	s.nowNs = targetNs
}

func (s *refP3Sim) refillOrEvict() {
	if s.strat == pace.SlidingWindow {
		cutoff := s.nowNs - p3WindowNs
		s.swAccepted = slices.DeleteFunc(s.swAccepted, func(ts int64) bool {
			return ts <= cutoff
		})
		return
	}
	if s.nowNs > s.tbLastRefill {
		elapsed := s.nowNs - s.tbLastRefill
		s.tbLastRefill = s.nowNs
		maxUnits := int64(p3Burst) * p3WindowNs
		if s.tbUnits >= maxUnits {
			s.tbUnits = maxUnits
		} else {
			s.tbUnits = min(maxUnits, s.tbUnits+elapsed*int64(p3Limit))
		}
	}
}

func (s *refP3Sim) rlRemaining() int {
	s.refillOrEvict()
	if s.strat == pace.SlidingWindow {
		return p3Limit - len(s.swAccepted)
	}
	return int(s.tbUnits / p3WindowNs)
}

func (s *refP3Sim) rlRetryAfterNs() int64 {
	s.refillOrEvict()
	if s.strat == pace.SlidingWindow {
		if len(s.swAccepted) < p3Limit {
			return 0
		}
		return (s.swAccepted[0] + p3WindowNs) - s.nowNs
	}
	if s.tbUnits >= p3WindowNs {
		return 0
	}
	need := p3WindowNs - s.tbUnits
	return (need + int64(p3Limit) - 1) / int64(p3Limit)
}

func (s *refP3Sim) rlAllowN(n int) bool {
	if n <= 0 {
		return n == 0
	}
	s.refillOrEvict()
	if s.strat == pace.SlidingWindow {
		if n > p3Limit || len(s.swAccepted)+n > p3Limit {
			return false
		}
		for range n {
			s.swAccepted = append(s.swAccepted, s.nowNs)
		}
		return true
	}
	if n > p3Burst || s.tbUnits < int64(n)*p3WindowNs {
		return false
	}
	s.tbUnits -= int64(n) * p3WindowNs
	return true
}

func modelPaceBatchRateLimit(ops []p3Op) []p3Obs {
	if len(ops) == 0 {
		return nil
	}
	sim := newRefP3Sim(ops[0].Strategy)
	out := make([]p3Obs, len(ops))

	for i, op := range ops {
		bRet := false
		rlAllow := false

		switch op.Kind {
		case p3BatchAdd:
			wasEmpty := len(sim.buf) == 0
			sim.nextItem++
			sim.buf = append(sim.buf, sim.nextItem)
			if len(sim.buf) >= p3BatchMaxSize {
				sim.flatDelivered = append(sim.flatDelivered, sim.buf...)
				sim.buf = nil
				sim.batchDueNs = -1
				sim.batchCount++
			} else if wasEmpty {
				sim.batchDueNs = sim.nowNs + int64(p3BatchMaxWaitMs*time.Millisecond)
			}

		case p3BatchFlush:
			if len(sim.buf) > 0 {
				sim.flatDelivered = append(sim.flatDelivered, sim.buf...)
				sim.buf = nil
				sim.batchDueNs = -1
				sim.batchCount++
				bRet = true
			}

		case p3BatchCancel:
			if len(sim.buf) > 0 {
				sim.buf = nil
				sim.batchDueNs = -1
				bRet = true
			} else {
				sim.batchDueNs = -1
			}

		case p3RLAllowN:
			rlAllow = sim.rlAllowN(op.N)

		case p3RLSleepExactRetryAfter:
			ra := sim.rlRetryAfterNs()
			if ra > 0 {
				sim.advanceTo(sim.nowNs + ra)
			}
			rlAllow = sim.rlAllowN(1)

		case p3RLReset:
			if sim.strat == pace.SlidingWindow {
				sim.swAccepted = nil
			} else {
				sim.tbUnits = int64(p3Burst) * p3WindowNs
				sim.tbLastRefill = sim.nowNs
			}

		case p3AdvanceMs:
			deltaNs := int64(time.Duration(p3AdvanceChoices[int(op.DeltaIdx)%len(p3AdvanceChoices)]) * time.Millisecond)
			sim.advanceTo(sim.nowNs + deltaNs)
		}

		out[i] = p3Obs{
			BatchPending:        len(sim.buf),
			BatchRet:            bRet,
			BatchCount:          sim.batchCount,
			BatchFlatDelivered:  slices.Clone(sim.flatDelivered),
			BatchConservationOK: true,
			RLAllowed:           rlAllow,
			RLRemaining:         sim.rlRemaining(),
			RLRetryAfterNs:      sim.rlRetryAfterNs(),
			RLExactBoundaryOK:   true,
		}
	}
	return out
}

func drivePaceBatchRateLimit(env *oracle.Env, ops []p3Op, observe func(int, string, p3Obs), offByOneRetryAfterMutant bool) {
	if len(ops) == 0 {
		return
	}
	var (
		mu              sync.Mutex
		batches         [][]int
		flatDelivered   []int
		cancelledItems  []int
		activeBufMirror []int
		nextItem        int
		batchBoundsOK   = true
	)

	clk := pace.RealClock()
	batcher := pace.NewBatcher(func(items []int) {
		mu.Lock()
		if len(items) < 1 || len(items) > p3BatchMaxSize {
			batchBoundsOK = false
		}
		for k := 1; k < len(items); k++ {
			if items[k] <= items[k-1] {
				batchBoundsOK = false
			}
		}
		batches = append(batches, slices.Clone(items))
		flatDelivered = append(flatDelivered, items...)
		if len(activeBufMirror) >= len(items) {
			activeBufMirror = activeBufMirror[len(items):]
		}
		mu.Unlock()
	}, pace.BatchOptions{
		MaxSize: p3BatchMaxSize,
		MaxWait: p3BatchMaxWaitMs * time.Millisecond,
		Clock:   clk,
	})

	rl := pace.NewRateLimiter(pace.RateLimitOptions{
		Limit:    p3Limit,
		Window:   time.Duration(p3WindowNs),
		Burst:    p3Burst,
		Strategy: ops[0].Strategy,
		Clock:    clk,
	})

	env.Defer(func() {
		batcher.Cancel()
		env.Settle()
	})

	for step, op := range ops {
		bRet := false
		rlAllow := false
		exactOK := true

		switch op.Kind {
		case p3BatchAdd:
			nextItem++
			mu.Lock()
			activeBufMirror = append(activeBufMirror, nextItem)
			mu.Unlock()
			batcher.Add(nextItem)

		case p3BatchFlush:
			bRet = batcher.Flush()

		case p3BatchCancel:
			mu.Lock()
			dropped := slices.Clone(activeBufMirror)
			activeBufMirror = nil
			mu.Unlock()
			bRet = batcher.Cancel()
			if bRet {
				mu.Lock()
				cancelledItems = append(cancelledItems, dropped...)
				mu.Unlock()
			}

		case p3RLAllowN:
			rlAllow = rl.AllowN(op.N)

		case p3RLSleepExactRetryAfter:
			ra := rl.RetryAfter()
			if ra > 0 {
				if offByOneRetryAfterMutant && ra > time.Nanosecond {
					// Calibration mutant: sleep ra - 1ns so Allow() is 1ns too early!
					env.Advance(ra - time.Nanosecond)
					env.Settle()
					rlAllow = rl.Allow()
				} else {
					if ra > time.Nanosecond {
						env.Advance(ra - time.Nanosecond)
						env.Settle()
						// 1 nanosecond before RetryAfter(), Allow() must still reject!
						if rl.Allow() {
							exactOK = false
						}
						env.Advance(time.Nanosecond)
					} else {
						env.Advance(ra)
					}
					env.Settle()
					rlAllow = rl.Allow()
					if !rlAllow {
						exactOK = false
					}
				}
			} else {
				rlAllow = rl.Allow()
			}

		case p3RLReset:
			rl.Reset()

		case p3AdvanceMs:
			delta := time.Duration(p3AdvanceChoices[int(op.DeltaIdx)%len(p3AdvanceChoices)]) * time.Millisecond
			env.Advance(delta)
		}
		env.Settle()

		pend := batcher.PeekPending()
		mu.Lock()
		flat := slices.Clone(flatDelivered)
		canc := slices.Clone(cancelledItems)
		remBuf := slices.Clone(activeBufMirror)
		bCnt := len(batches)
		boundsOK := batchBoundsOK
		mu.Unlock()

		// Verify exact conservation: flatDelivered U cancelledItems U remainingBuf == {1 .. nextItem} disjointly!
		consOK := boundsOK && len(remBuf) == pend
		if consOK {
			all := slices.Concat(flat, canc, remBuf)
			slices.Sort(all)
			if len(all) != nextItem {
				consOK = false
			} else {
				for k := range nextItem {
					if all[k] != k+1 {
						consOK = false
						break
					}
				}
			}
		}

		observe(step, "step", p3Obs{
			BatchPending:        pend,
			BatchRet:            bRet,
			BatchCount:          bCnt,
			BatchFlatDelivered:  flat,
			BatchConservationOK: consOK,
			RLAllowed:           rlAllow,
			RLRemaining:         rl.Remaining(),
			RLRetryAfterNs:      int64(rl.RetryAfter()),
			RLExactBoundaryOK:   exactOK,
		})
	}

	batcher.Cancel()
	env.Settle()
}

func propPaceBatchRateLimit() oracle.Property[p3Op, p3Obs, p3Obs] {
	const lawID = "L-PACE-3"
	return oracle.Property[p3Op, p3Obs, p3Obs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Every accepted Batcher.Add(x) item appears in at most one fn(batch) slice (preserving insertion order " +
				"with 1 <= len(batch) <= MaxSize, flushing on MaxSize, MaxWait, or Flush), and delivered U cancelled U pending " +
				"partitions all accepted items; RateLimiter.Allow/AllowN enforces TokenBucket and SlidingWindow quotas, and " +
				"RetryAfter() is nanosecond-exact (Allow() rejects at RetryAfter()-1ns and succeeds at RetryAfter()).",
			Authority: "pace/batch.go + pace/ratelimit.go GoDoc & RFC Section 4.2.11 (L-PACE-3)",
			Limits:    "AsyncQueuer is owned by L-PACE-1; Throttler and Debouncer are owned by L-PACE-2.",
		},
		Owns:       []string{"NewBatcher", "Batcher.Add", "Batcher.Flush", "Batcher.Cancel", "NewRateLimiter", "RateLimiter.Allow", "RateLimiter.AllowN", "RateLimiter.Remaining", "RateLimiter.RetryAfter", "RateLimiter.Reset"},
		SyncTest:   true,
		Decode:     decodeP3Ops,
		ShrinkOp:   shrinkP3Op,
		FormatOp:   formatP3Op,
		DigestObs:  formatP3Obs,
		FixedSeeds: []uint64{0x9ace_3001, 0x9ace_3002, 0x9ace_3003, 0x9ace_3004, 0x9ace_3005},
		States: []string{
			"ratelimiter-sleep-exact-retryafter",
			"batcher-maxsize-and-maxwait-flushes",
		},
		Constructed: []oracle.Constructed[p3Op]{
			{
				Name:   "tokenbucket-nanosecond-retryafter-and-batcher-flushes",
				Enters: []string{"ratelimiter-sleep-exact-retryafter", "batcher-maxsize-and-maxwait-flushes"},
				Build: func(base []p3Op) []p3Op {
					st := pace.TokenBucket
					prefix := []p3Op{
						{Strategy: st, Kind: p3BatchAdd},
						{Strategy: st, Kind: p3BatchAdd},
						{Strategy: st, Kind: p3BatchAdd},               // MaxSize=3 flush
						{Strategy: st, Kind: p3BatchAdd},               // item 4 buffered
						{Strategy: st, Kind: p3AdvanceMs, DeltaIdx: 2}, // +100ms MaxWait flush
						{Strategy: st, Kind: p3RLAllowN, N: 7},         // drains all 7 burst tokens
						{Strategy: st, Kind: p3AdvanceMs, DeltaIdx: 3}, // +125ms = 1 whole window + 5ms -> refills 3 tokens (< 7 burst!)
						{Strategy: st, Kind: p3RLAllowN, N: 3},         // drains all 3 refilled tokens (0 whole tokens left)
						{Strategy: st, Kind: p3RLAllowN, N: 1},         // rejected (0 tokens left)
						{Strategy: st, Kind: p3RLSleepExactRetryAfter}, // sleeps exact remaining RetryAfter (testing -1ns reject + exact admit!)
					}
					for i := range base {
						base[i].Strategy = st
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
			{
				Name:   "sliding-window-nanosecond-retryafter",
				Enters: []string{"ratelimiter-sleep-exact-retryafter"},
				Build: func(base []p3Op) []p3Op {
					st := pace.SlidingWindow
					prefix := []p3Op{
						{Strategy: st, Kind: p3RLAllowN, N: 2},
						{Strategy: st, Kind: p3AdvanceMs, DeltaIdx: 0}, // +25ms
						{Strategy: st, Kind: p3RLAllowN, N: 1},         // 3/3 used
						{Strategy: st, Kind: p3RLSleepExactRetryAfter}, // sleeps exact 95ms -> evicts oldest 2!
					}
					for i := range base {
						base[i].Strategy = st
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: modelPaceBatchRateLimit,
		Reached: func(ops []p3Op, trace []oracle.Record[p3Obs], _ []p3Obs) []string {
			var out []string
			sawExactRA, sawSizeFlush, sawWaitFlush := false, false, false
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if i > 0 && trace[i-1].Value.RLRetryAfterNs > 1 && op.Kind == p3RLSleepExactRetryAfter &&
					v.RLAllowed && v.RLExactBoundaryOK && !sawExactRA {
					sawExactRA = true
					out = append(out, "ratelimiter-sleep-exact-retryafter")
				}
				if i > 0 && op.Kind == p3BatchAdd && v.BatchCount > trace[i-1].Value.BatchCount {
					sawSizeFlush = true
				}
				if i > 0 && op.Kind == p3AdvanceMs && v.BatchCount > trace[i-1].Value.BatchCount {
					sawWaitFlush = true
				}
				if sawSizeFlush && sawWaitFlush {
					if !slices.Contains(out, "batcher-maxsize-and-maxwait-flushes") {
						out = append(out, "batcher-maxsize-and-maxwait-flushes")
					}
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []p3Op, observe func(int, string, p3Obs)) {
			drivePaceBatchRateLimit(env, ops, observe, false)
		},
		Check: func(_ []p3Op, trace []oracle.Record[p3Obs], expected []p3Obs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.BatchConservationOK {
					return oracle.Violate(rec.Step, "batcher-item-conservation", lawID,
						"Batcher duplicated, reordered, or lost items: "+formatP3Obs(got))
				}
				if !got.RLExactBoundaryOK {
					return oracle.Violate(rec.Step, "retryafter-nanosecond-exact", lawID,
						"RateLimiter admitted 1ns early or rejected at exact RetryAfter(): "+formatP3Obs(got))
				}
				if v := oracle.DiffersSlice(rec.Step, "batcher-delivered", lawID, got.BatchFlatDelivered, want.BatchFlatDelivered, fmtIntSlice); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "batch-ratelimit-state", lawID, got, want, eqP3Obs, formatP3Obs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[p3Op, p3Obs]{
			{
				Name:            "sleep-1ns-short-of-retryafter",
				LawID:           lawID,
				ConstructedName: "tokenbucket-nanosecond-retryafter-and-batcher-flushes",
				MutantDriver: func(env *oracle.Env, ops []p3Op, observe func(int, string, p3Obs)) {
					drivePaceBatchRateLimit(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOraclePaceBatchRateLimit(t *testing.T) {
	prop := propPaceBatchRateLimit()
	prop.RunTest(t)
}

func FuzzOraclePaceBatchRateLimit(f *testing.F) {
	prop := propPaceBatchRateLimit()
	prop.RunFuzz(f)
}
