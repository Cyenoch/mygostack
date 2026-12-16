package pace

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// QueueOrder selects the dequeue order for queued tasks.
// Its zero value is FIFO.
type QueueOrder uint8

const (
	// FIFO processes queued tasks in first-in, first-out order.
	FIFO QueueOrder = iota
	// LIFO processes the most recently queued task first.
	LIFO
)

// DropPolicy selects how AsyncQueuer handles Enqueue when MaxSize is reached.
// Its zero value is DropNone.
type DropPolicy uint8

const (
	// DropNone allows unbounded growth when MaxSize <= 0, and rejects incoming items when MaxSize > 0.
	DropNone DropPolicy = iota
	// DropOldest evicts the oldest queued item when len(queue) == MaxSize.
	DropOldest
	// DropNewest rejects incoming items when len(queue) == MaxSize.
	DropNewest
)

// StalePolicy selects how AsyncQueuer handles older tasks when a newer task is enqueued.
// Its zero value is KeepAll.
type StalePolicy uint8

const (
	// KeepAll delivers results from all non-cancelled tasks.
	KeepAll StalePolicy = iota
	// CancelOlderInFlight cancels running task contexts when a newer task is enqueued and drops older results.
	CancelOlderInFlight
	// DiscardOlderResults allows older tasks to finish but drops results from older sequence numbers.
	DiscardOlderResults
)

// QueueStatus is an atomic, comparable snapshot of an AsyncQueuer's state.
type QueueStatus struct {
	Pending int
	Running int
	Paused  bool
}

// AsyncQueueOptions configures an AsyncQueuer.
type AsyncQueueOptions[Out any] struct {
	Concurrency int           // Max concurrent running tasks; defaults to 1 when <= 0.
	MaxSize     int           // Max pending queue length; <= 0 means unbounded.
	Order       QueueOrder    // FIFO (default) or LIFO.
	Drop        DropPolicy    // Overflow policy when MaxSize > 0.
	Stale       StalePolicy   // Policy for older tasks on new Enqueue.
	Wait        time.Duration // Optional minimum spacing between task starts.
	Clock       Clock         // Defaults to ContextClock(UIContext) if UIContext != nil, else RealClock().
	UIContext   *ui.Context   // When non-nil, worker callbacks, signal updates, and ContextClock scheduling marshal via Post.
	OnSuccess   func(Out)
	OnError     func(error)
	OnSettled   func(Out, error)
}

// TaskHandle identifies a queued or running task and allows cancelling it.
type TaskHandle struct {
	cancel func() bool
}

// Cancel attempts to cancel the task associated with this handle.
// It returns true if this call cancelled a pending or running task, or false
// if the task had already finished, was evicted, or was already cancelled.
func (h TaskHandle) Cancel() bool {
	if h.cancel == nil {
		return false
	}
	return h.cancel()
}

type queuePhase uint8

const (
	queueRunning queuePhase = iota
	queuePaused
	queueStopped
)

type taskState uint8

const (
	taskQueued taskState = iota
	taskRunning
	taskDone
	taskCancelled
)

type asyncTask[In any] struct {
	seq    uint64
	gen    uint64
	in     In
	ctx    context.Context
	cancel context.CancelFunc
	state  taskState
}

func (t *asyncTask[In]) clearAndCancelLocked() {
	var zero In
	t.in = zero
	t.ctx = nil
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
}

type startedTask[In any] struct {
	task *asyncTask[In]
	in   In
	ctx  context.Context
}

// AsyncQueuer manages concurrent async tasks with bounded/unbounded queuing,
// FIFO/LIFO ordering, drop policies, stale-task cancellation/discarding,
// start-spacing throttling, and optional UIContext thread marshaling.
type AsyncQueuer[In, Out any] struct {
	mu          sync.Mutex
	fn          func(context.Context, In) (Out, error)
	concurrency int
	maxSize     int
	order       QueueOrder
	drop        DropPolicy
	stale       StalePolicy
	wait        time.Duration
	clock       Clock
	uiCtx       *ui.Context
	onSuccess   func(Out)
	onError     func(error)
	onSettled   func(Out, error)

	phase         queuePhase
	seq           uint64
	gen           uint64
	queue         []*asyncTask[In]
	inFlight      map[uint64]*asyncTask[In]
	running       int
	hasLastStart  bool
	hasWaitDue    bool
	lastStart     time.Time
	waitDue       time.Time
	waitTimerStop func() bool
	waitTimerFn   func()

	statusSig *ui.Signal[QueueStatus]
}

// NewAsyncQueuer creates an AsyncQueuer executing fn with opts.
// It panics if fn is nil.
func NewAsyncQueuer[In, Out any](fn func(context.Context, In) (Out, error), opts AsyncQueueOptions[Out]) *AsyncQueuer[In, Out] {
	if fn == nil {
		panic("pace.NewAsyncQueuer: nil task function")
	}
	conc := opts.Concurrency
	if conc <= 0 {
		conc = 1
	}
	clk := opts.Clock
	if clk == nil {
		if opts.UIContext != nil {
			clk = ContextClock(opts.UIContext)
		} else {
			clk = RealClock()
		}
	}
	q := &AsyncQueuer[In, Out]{
		fn:          fn,
		concurrency: conc,
		maxSize:     opts.MaxSize,
		order:       opts.Order,
		drop:        opts.Drop,
		stale:       opts.Stale,
		wait:        max(opts.Wait, 0),
		clock:       clk,
		uiCtx:       opts.UIContext,
		onSuccess:   opts.OnSuccess,
		onError:     opts.OnError,
		onSettled:   opts.OnSettled,
		inFlight:    make(map[uint64]*asyncTask[In], conc),
	}
	q.waitTimerFn = q.onWaitTimer
	return q
}

// Enqueue submits in to the queue. It returns a TaskHandle and whether the task
// was accepted (false if stopped or rejected by MaxSize/Drop policy).
func (q *AsyncQueuer[In, Out]) Enqueue(in In) (TaskHandle, bool) {
	q.mu.Lock()
	if q.phase == queueStopped {
		q.mu.Unlock()
		return TaskHandle{}, false
	}

	if q.maxSize > 0 && len(q.queue) >= q.maxSize {
		if q.drop == DropOldest {
			evicted := q.queue[0]
			copy(q.queue, q.queue[1:])
			q.queue[len(q.queue)-1] = nil
			q.queue = q.queue[:len(q.queue)-1]
			evicted.state = taskCancelled
			evicted.clearAndCancelLocked()
		} else {
			q.mu.Unlock()
			return TaskHandle{}, false
		}
	}

	q.seq++
	seq := q.seq
	if q.stale == CancelOlderInFlight {
		for _, t := range q.inFlight {
			if t.state == taskRunning {
				t.state = taskCancelled
				t.clearAndCancelLocked()
			}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	task := &asyncTask[In]{
		seq:    seq,
		gen:    q.gen,
		in:     in,
		ctx:    ctx,
		cancel: cancel,
		state:  taskQueued,
	}
	q.queue = append(q.queue, task)

	toStart := q.pumpLocked()
	status := q.statusLocked()
	sig := q.statusSig
	q.mu.Unlock()

	q.dispatch(toStart, sig, status)

	handle := TaskHandle{
		cancel: func() bool {
			return q.cancelTask(task)
		},
	}
	return handle, true
}

// Pause prevents queued tasks from starting while allowing already running tasks
// to continue.
func (q *AsyncQueuer[In, Out]) Pause() {
	q.mu.Lock()
	if q.phase != queueRunning {
		q.mu.Unlock()
		return
	}
	q.phase = queuePaused
	q.stopWaitTimerLocked()
	status := q.statusLocked()
	sig := q.statusSig
	q.mu.Unlock()

	if sig != nil {
		sig.Set(status)
	}
}

// Resume restarts dequeuing tasks if the queue was paused.
func (q *AsyncQueuer[In, Out]) Resume() {
	q.mu.Lock()
	if q.phase != queuePaused {
		q.mu.Unlock()
		return
	}
	q.phase = queueRunning
	toStart := q.pumpLocked()
	status := q.statusLocked()
	sig := q.statusSig
	q.mu.Unlock()

	q.dispatch(toStart, sig, status)
}

// ClearPending cancels and discards all queued tasks that have not started yet.
func (q *AsyncQueuer[In, Out]) ClearPending() {
	q.mu.Lock()
	if len(q.queue) == 0 {
		q.stopWaitTimerLocked()
		q.mu.Unlock()
		return
	}
	q.clearPendingLocked()
	q.stopWaitTimerLocked()
	status := q.statusLocked()
	sig := q.statusSig
	q.mu.Unlock()

	if sig != nil {
		sig.Set(status)
	}
}

// CancelAll cancels all running tasks and clears all pending tasks.
func (q *AsyncQueuer[In, Out]) CancelAll() {
	q.mu.Lock()
	q.gen++
	q.clearPendingLocked()
	q.stopWaitTimerLocked()
	for _, t := range q.inFlight {
		if t.state == taskRunning {
			t.state = taskCancelled
			t.clearAndCancelLocked()
		}
	}
	status := q.statusLocked()
	sig := q.statusSig
	q.mu.Unlock()

	if sig != nil {
		sig.Set(status)
	}
}

// Stop permanently shuts down the queue, cancels all running and pending tasks,
// and stops any wait timer. Stop is idempotent.
func (q *AsyncQueuer[In, Out]) Stop() {
	q.mu.Lock()
	if q.phase == queueStopped {
		q.mu.Unlock()
		return
	}
	q.phase = queueStopped
	q.gen++
	q.clearPendingLocked()
	q.stopWaitTimerLocked()
	for _, t := range q.inFlight {
		if t.state == taskRunning {
			t.state = taskCancelled
			t.clearAndCancelLocked()
		}
	}
	status := q.statusLocked()
	sig := q.statusSig
	q.mu.Unlock()

	if sig != nil {
		sig.Set(status)
	}
}

// Status returns the current QueueStatus.
// When UIContext is non-nil, it reads and subscribes to the UI-thread reactive signal;
// in headless mode (UIContext == nil) it returns PeekStatus safely without touching UI signals.
func (q *AsyncQueuer[In, Out]) Status() QueueStatus {
	if q.uiCtx == nil {
		return q.PeekStatus()
	}
	return q.ensureStatusSig().Get()
}

// PeekStatus returns the current QueueStatus without subscribing or creating
// reactive state.
func (q *AsyncQueuer[In, Out]) PeekStatus() QueueStatus {
	q.mu.Lock()
	status := q.statusLocked()
	q.mu.Unlock()
	return status
}

// StatusSignal returns a UI-thread reactive reader that tracks Status().
// It panics when UIContext is nil because headless worker goroutines cannot
// safely mutate MyGo's single-threaded reactive graph.
func (q *AsyncQueuer[In, Out]) StatusSignal() ui.Reader[QueueStatus] {
	if q.uiCtx == nil {
		panic("pace.AsyncQueuer.StatusSignal: requires non-nil UIContext (or UseAsyncQueuer)")
	}
	return q.ensureStatusSig()
}

func (q *AsyncQueuer[In, Out]) ensureStatusSig() *ui.Signal[QueueStatus] {
	q.mu.Lock()
	if q.statusSig == nil {
		q.statusSig = ui.NewSignal(q.statusLocked())
	}
	sig := q.statusSig
	q.mu.Unlock()
	return sig
}

func (q *AsyncQueuer[In, Out]) statusLocked() QueueStatus {
	return QueueStatus{
		Pending: len(q.queue),
		Running: q.running,
		Paused:  q.phase == queuePaused,
	}
}

func (q *AsyncQueuer[In, Out]) cancelTask(task *asyncTask[In]) bool {
	q.mu.Lock()
	switch task.state {
	case taskQueued:
		task.state = taskCancelled
		if idx := slices.Index(q.queue, task); idx >= 0 {
			copy(q.queue[idx:], q.queue[idx+1:])
			q.queue[len(q.queue)-1] = nil
			q.queue = q.queue[:len(q.queue)-1]
		}
		if len(q.queue) == 0 {
			q.stopWaitTimerLocked()
		}
		task.clearAndCancelLocked()
		status := q.statusLocked()
		sig := q.statusSig
		q.mu.Unlock()
		if sig != nil {
			sig.Set(status)
		}
		return true

	case taskRunning:
		task.state = taskCancelled
		task.clearAndCancelLocked()
		q.mu.Unlock()
		return true

	default:
		q.mu.Unlock()
		return false
	}
}

func (q *AsyncQueuer[In, Out]) clearPendingLocked() {
	for i, t := range q.queue {
		t.state = taskCancelled
		t.clearAndCancelLocked()
		q.queue[i] = nil
	}
	q.queue = q.queue[:0]
}

func (q *AsyncQueuer[In, Out]) stopWaitTimerLocked() {
	if q.waitTimerStop != nil {
		q.waitTimerStop()
		q.waitTimerStop = nil
	}
	q.hasWaitDue = false
	q.waitDue = time.Time{}
}

func (q *AsyncQueuer[In, Out]) pumpLocked() (toStart []startedTask[In]) {
	for q.phase == queueRunning && len(q.queue) > 0 && q.running < q.concurrency {
		if q.wait > 0 && q.hasLastStart {
			now := q.clock.Now()
			nextStart := q.lastStart.Add(q.wait)
			if now.Before(nextStart) {
				if q.waitTimerStop == nil || !q.hasWaitDue || !q.waitDue.Equal(nextStart) {
					q.stopWaitTimerLocked()
					q.hasWaitDue = true
					q.waitDue = nextStart
					q.waitTimerStop = q.clock.AfterFunc(nextStart.Sub(now), q.waitTimerFn)
				}
				break
			}
		}

		var task *asyncTask[In]
		if q.order == LIFO {
			last := len(q.queue) - 1
			task = q.queue[last]
			q.queue[last] = nil
			q.queue = q.queue[:last]
		} else {
			task = q.queue[0]
			copy(q.queue, q.queue[1:])
			q.queue[len(q.queue)-1] = nil
			q.queue = q.queue[:len(q.queue)-1]
		}

		st := startedTask[In]{
			task: task,
			in:   task.in,
			ctx:  task.ctx,
		}
		// Detach generic input from task/TaskHandle as soon as execution claims it.
		var zeroIn In
		task.in = zeroIn
		task.ctx = nil
		task.state = taskRunning
		q.running++
		q.inFlight[task.seq] = task
		if q.wait > 0 {
			q.hasLastStart = true
			q.lastStart = q.clock.Now()
		}
		toStart = append(toStart, st)
	}
	return toStart
}

func (q *AsyncQueuer[In, Out]) dispatch(toStart []startedTask[In], sig *ui.Signal[QueueStatus], status QueueStatus) {
	for _, st := range toStart {
		go q.runTask(st)
	}
	if sig != nil {
		sig.Set(status)
	}
}

func (q *AsyncQueuer[In, Out]) onWaitTimer() {
	if q.uiCtx != nil && !isContextClock(q.clock) {
		q.uiCtx.Post(q.onWaitTimerUI)
		return
	}
	q.onWaitTimerUI()
}

func (q *AsyncQueuer[In, Out]) onWaitTimerUI() {
	q.mu.Lock()
	if q.phase != queueRunning {
		q.stopWaitTimerLocked()
		q.mu.Unlock()
		return
	}
	if q.hasWaitDue && q.clock.Now().Before(q.waitDue) {
		// Stale timer callback from an earlier Wait cycle.
		q.mu.Unlock()
		return
	}
	q.waitTimerStop = nil
	q.hasWaitDue = false
	q.waitDue = time.Time{}
	toStart := q.pumpLocked()
	status := q.statusLocked()
	sig := q.statusSig
	q.mu.Unlock()

	q.dispatch(toStart, sig, status)
}

func (q *AsyncQueuer[In, Out]) runTask(st startedTask[In]) {
	var out Out
	var err error
	completed := false
	defer func() {
		q.mu.Lock()
		task := st.task
		delete(q.inFlight, task.seq)
		q.running--
		emit := completed && q.shouldEmitLocked(task)
		if task.state == taskRunning {
			task.state = taskDone
		}
		task.clearAndCancelLocked()
		taskGen := task.gen
		taskSeq := task.seq

		if q.uiCtx != nil {
			q.mu.Unlock()
			q.uiCtx.Post(func() {
				q.finishOnUIThread(taskSeq, taskGen, emit, out, err)
			})
			return
		}

		var toStart []startedTask[In]
		if q.phase == queueRunning {
			toStart = q.pumpLocked()
		}
		q.mu.Unlock()

		q.dispatch(toStart, nil, QueueStatus{})
		if emit {
			q.deliverResult(out, err)
		}
	}()

	out, err = q.fn(st.ctx, st.in)
	completed = true
}

func (q *AsyncQueuer[In, Out]) finishOnUIThread(taskSeq, taskGen uint64, emit bool, out Out, err error) {
	q.mu.Lock()
	if q.phase == queueStopped {
		status := q.statusLocked()
		sig := q.statusSig
		q.mu.Unlock()
		if sig != nil {
			sig.Set(status)
		}
		return
	}
	// Re-check staleness and generation at UI delivery time to block races
	// between Post queuing and a newer Enqueue or CancelAll on the UI thread.
	if emit {
		if taskGen != q.gen || (q.stale != KeepAll && taskSeq < q.seq) {
			emit = false
		}
	}
	var toStart []startedTask[In]
	if q.phase == queueRunning {
		toStart = q.pumpLocked()
	}
	status := q.statusLocked()
	sig := q.statusSig
	q.mu.Unlock()

	q.dispatch(toStart, sig, status)
	if emit {
		q.deliverResult(out, err)
	}
}

func (q *AsyncQueuer[In, Out]) shouldEmitLocked(task *asyncTask[In]) bool {
	if q.phase == queueStopped || task.state == taskCancelled || task.gen != q.gen {
		return false
	}
	if q.stale != KeepAll && task.seq < q.seq {
		return false
	}
	return true
}

func (q *AsyncQueuer[In, Out]) deliverResult(out Out, err error) {
	if err == nil {
		if q.onSuccess != nil {
			q.onSuccess(out)
		}
	} else {
		if q.onError != nil {
			q.onError(err)
		}
	}
	if q.onSettled != nil {
		q.onSettled(out, err)
	}
}
