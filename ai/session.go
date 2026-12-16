package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultMaxSteps  = 8
	defaultMaxQueued = 8
	initialSlotCap   = 2048
)

// Clock supplies timestamps and latency measurements for [Session].
// Implementations must be safe for concurrent use across goroutines; wrap a
// MyGo *ui.Context with [ContextClock] rather than passing *ui.Context directly.
type Clock interface {
	Now() time.Time
}

type runCancelCtx struct {
	mu       sync.Mutex
	canceled atomic.Bool
	ch       chan struct{}
}

func newRunCancelCtx() *runCancelCtx {
	return &runCancelCtx{}
}

func (*runCancelCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (*runCancelCtx) Value(any) any               { return nil }

func (c *runCancelCtx) Err() error {
	if c.canceled.Load() {
		return context.Canceled
	}
	return nil
}

func (c *runCancelCtx) Done() <-chan struct{} {
	c.mu.Lock()
	if c.ch == nil {
		c.ch = make(chan struct{})
		if c.canceled.Load() {
			close(c.ch)
		}
	}
	ch := c.ch
	c.mu.Unlock()
	return ch
}

func (c *runCancelCtx) cancel() {
	if !c.canceled.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	if c.ch != nil {
		close(c.ch)
	}
	c.mu.Unlock()
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// RealClock returns a [Clock] backed by [time.Now].
func RealClock() Clock { return realClock{} }

// ClockFunc adapts a time function to [Clock].
type ClockFunc func() time.Time

// Now implements [Clock].
func (f ClockFunc) Now() time.Time { return f() }

// ManualClock is a concurrency-safe virtual clock for deterministic headless and UI tests.
type ManualClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewManualClock creates a [ManualClock] initialized at start.
func NewManualClock(start time.Time) *ManualClock {
	return &ManualClock{now: start}
}

// Now returns the current virtual time.
func (m *ManualClock) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now
}

// Advance moves the virtual clock forward by d.
func (m *ManualClock) Advance(d time.Duration) {
	m.mu.Lock()
	m.now = m.now.Add(d)
	m.mu.Unlock()
}

// BusyPolicy controls how [Session.Send] behaves while a run is already active.
type BusyPolicy uint8

const (
	BusyReject    BusyPolicy = iota // Return ErrBusy immediately
	BusyQueue                       // Enqueue FIFO up to SessionOptions.MaxQueued
	BusyInterrupt                   // Cancel active run and send immediately
)

// SessionOptions configures a [Session].
type SessionOptions struct {
	ThreadID        string
	Model           string
	System          string
	Params          map[string]any
	Tools           []Tool
	InitialMessages []Message
	InitialSnapshot *Snapshot
	MaxSteps        int
	WhenBusy        BusyPolicy
	MaxQueued       int
	Clock           Clock
	// PrepareMessages optionally transforms or compacts the message slice sent to Transport
	// on each step without mutating the UI transcript.
	PrepareMessages func(history []Message) []Message
	OnSnapshot      func(Snapshot)
	OnFinish        func(Message)
	OnError         func(error)
}

type activeSlot struct {
	kind      PartKind
	slotID    string
	partID    string
	title     string
	url       string
	mediaType string
	signature string
	redacted  bool
	toolName  string
	toolState ToolState
	outcome   ToolOutcome
	duration  time.Duration
	answered  bool
	buf       []byte // Reusable delta buffer (text, reasoning, tool JSON args, or data delta)
	raw       []byte // Reusable secondary buffer (tool output or binary attachment data)
	errText   string
	ver       uint64
}

// Accumulator folds streaming [Event] values into ordered [Part] items using
// reusable byte buffers for zero steady-state delta allocations.
// Accumulator is not safe for concurrent use without external synchronization;
// [Session] synchronizes an internal Accumulator automatically.
type Accumulator struct {
	slots            []activeSlot
	turnSeq          uint64
	layoutVer        uint64
	forceNewTextSlot bool
	messageID        string
	runID            string
	lastEventID      string
	createdAt        time.Time
	finish           FinishReason
	hasFinish        bool
	usage            Usage
}

// NewAccumulator returns an initialized [Accumulator].
func NewAccumulator() *Accumulator {
	return &Accumulator{}
}

// Reset clears the current turn while retaining underlying byte buffer capacity.
func (a *Accumulator) Reset() {
	for i := range a.slots {
		buf := a.slots[i].buf[:0]
		raw := a.slots[i].raw[:0]
		a.slots[i] = activeSlot{buf: buf, raw: raw}
	}
	a.slots = a.slots[:0]
	a.turnSeq++
	a.layoutVer++
	a.forceNewTextSlot = false
	a.messageID = ""
	a.runID = ""
	a.createdAt = time.Time{}
	a.finish = FinishStop
	a.hasFinish = false
	a.usage = Usage{}
}

// HasContent reports whether at least one part has been opened in the current turn.
func (a *Accumulator) HasContent() bool {
	return len(a.slots) > 0
}

func (a *Accumulator) openSlot(kind PartKind, partID string) int {
	idx := len(a.slots)
	var buf, raw []byte
	if idx < cap(a.slots) {
		a.slots = a.slots[:idx+1]
		buf = a.slots[idx].buf[:0]
		raw = a.slots[idx].raw[:0]
	} else {
		a.slots = append(a.slots, activeSlot{})
	}
	if cap(buf) == 0 && (kind == PartText || kind == PartReasoning || kind == PartToolCall || kind == PartData) {
		buf = make([]byte, 0, initialSlotCap)
	}
	a.slots[idx] = activeSlot{
		kind:   kind,
		slotID: partID,
		partID: partID,
		buf:    buf,
		raw:    raw,
		ver:    1,
	}
	a.layoutVer++
	return idx
}

func (a *Accumulator) findToolCallSlot(callID string) int {
	if callID == "" {
		return -1
	}
	for i := len(a.slots) - 1; i >= 0; i-- {
		if a.slots[i].kind == PartToolCall && a.slots[i].partID == callID {
			return i
		}
	}
	return -1
}

func (a *Accumulator) findReasoningSlot(partID string) int {
	if n := len(a.slots); n > 0 {
		last := &a.slots[n-1]
		if last.kind == PartReasoning && (partID == "" || last.partID == partID) {
			return n - 1
		}
	}
	if partID != "" {
		for i := len(a.slots) - 1; i >= 0; i-- {
			if a.slots[i].kind == PartReasoning && a.slots[i].partID == partID {
				return i
			}
		}
	}
	return -1
}

// Ingest folds one [Event] into the accumulator.
// Returns true if visible part content, tool state, or usage changed.
func (a *Accumulator) Ingest(ev Event) bool {
	if ev.EventID != "" {
		a.lastEventID = ev.EventID
	}
	if ev.RunID != "" {
		a.runID = ev.RunID
	}
	if ev.MessageID != "" && a.messageID == "" {
		a.messageID = ev.MessageID
	}

	switch ev.Kind {
	case EventRunStart:
		return false

	case EventTextStart:
		if ev.MessageID != "" && a.messageID == "" {
			a.messageID = ev.MessageID
		}
		a.forceNewTextSlot = true
		return false

	case EventTextDelta:
		if ev.Delta == "" {
			return false
		}
		idx := -1
		if !a.forceNewTextSlot && len(a.slots) > 0 && a.slots[len(a.slots)-1].kind == PartText {
			idx = len(a.slots) - 1
		} else {
			idx = a.openSlot(PartText, ev.PartID)
			a.forceNewTextSlot = false
		}
		s := &a.slots[idx]
		s.buf = append(s.buf, ev.Delta...)
		s.ver++
		return true

	case EventTextDone:
		return false

	case EventReasoningDelta:
		if ev.Delta == "" && ev.Signature == "" && !ev.Redacted {
			return false
		}
		idx := a.findReasoningSlot(ev.PartID)
		if idx < 0 {
			idx = a.openSlot(PartReasoning, ev.PartID)
		}
		s := &a.slots[idx]
		s.buf = append(s.buf, ev.Delta...)
		if ev.Signature != "" {
			s.signature = ev.Signature
		}
		if ev.Redacted {
			s.redacted = true
		}
		s.ver++
		return true

	case EventReasoningDone:
		idx := a.findReasoningSlot(ev.PartID)
		if idx < 0 {
			if ev.Signature == "" && !ev.Redacted {
				return false
			}
			idx = a.openSlot(PartReasoning, ev.PartID)
		}
		s := &a.slots[idx]
		if ev.Signature != "" {
			s.signature = ev.Signature
		}
		if ev.Redacted {
			s.redacted = true
		}
		s.ver++
		return true

	case EventToolCallStart:
		if ev.PartID == "" || ev.ToolName == "" {
			return false
		}
		if prev := a.findToolCallSlot(ev.PartID); prev >= 0 && !a.slots[prev].answered {
			return false
		}
		idx := a.openSlot(PartToolCall, ev.PartID)
		s := &a.slots[idx]
		s.toolName = ev.ToolName
		s.toolState = ToolStreamingArgs
		s.outcome = OutcomePending
		a.forceNewTextSlot = false
		return true

	case EventToolCallDelta:
		idx := a.findToolCallSlot(ev.PartID)
		if idx < 0 || ev.Delta == "" {
			return false
		}
		s := &a.slots[idx]
		s.buf = append(s.buf, ev.Delta...)
		s.ver++
		return true

	case EventToolCallDone:
		idx := a.findToolCallSlot(ev.PartID)
		if idx < 0 {
			if ev.PartID == "" || ev.ToolName == "" {
				return false
			}
			idx = a.openSlot(PartToolCall, ev.PartID)
			a.slots[idx].toolName = ev.ToolName
		}
		s := &a.slots[idx]
		if len(ev.Raw) > 0 {
			s.buf = append(s.buf[:0], ev.Raw...)
		}
		if s.toolState <= ToolArgsReady {
			s.toolState = ToolArgsReady
		}
		s.ver++
		return true

	case EventToolResult:
		callIdx := a.findToolCallSlot(ev.PartID)
		toolName := ev.ToolName
		if callIdx >= 0 {
			cs := &a.slots[callIdx]
			if toolName == "" {
				toolName = cs.toolName
			}
			cs.raw = append(cs.raw[:0], ev.Raw...)
			cs.answered = true
			if ev.IsError {
				cs.toolState = ToolFailed
				cs.outcome = OutcomeError
				cs.errText = extractErrorText(ev.Raw, ev.Delta)
			} else {
				cs.toolState = ToolSucceeded
				cs.outcome = OutcomeOK
			}
			cs.ver++
		}
		resIdx := a.openSlot(PartToolResult, ev.PartID)
		rs := &a.slots[resIdx]
		rs.toolName = toolName
		rs.raw = append(rs.raw[:0], ev.Raw...)
		if ev.IsError {
			rs.toolState = ToolFailed
			rs.outcome = OutcomeError
			rs.errText = extractErrorText(ev.Raw, ev.Delta)
		} else {
			rs.toolState = ToolSucceeded
			rs.outcome = OutcomeOK
		}
		rs.ver++
		return true

	case EventData:
		idx := -1
		if len(a.slots) > 0 && a.slots[len(a.slots)-1].kind == PartData && len(ev.Raw) == 0 {
			idx = len(a.slots) - 1
		} else {
			idx = a.openSlot(PartData, ev.PartID)
		}
		s := &a.slots[idx]
		if ev.MediaType != "" {
			s.mediaType = ev.MediaType
		}
		if len(ev.Raw) > 0 {
			s.buf = append(s.buf[:0], ev.Raw...)
		} else if ev.Delta != "" {
			s.buf = append(s.buf, ev.Delta...)
		}
		s.ver++
		return true

	case EventSource:
		idx := a.openSlot(PartSource, ev.PartID)
		s := &a.slots[idx]
		s.title = ev.Title
		s.url = ev.URL
		s.buf = append(s.buf[:0], ev.Delta...)
		s.ver++
		return true

	case EventAttachment:
		idx := a.openSlot(PartAttachment, ev.PartID)
		s := &a.slots[idx]
		s.title = ev.Title
		s.mediaType = ev.MediaType
		s.url = ev.URL
		s.raw = append(s.raw[:0], ev.Data...)
		s.ver++
		return true

	case EventUsage:
		a.usage = ev.Usage
		return true

	case EventRunFinish:
		a.finish = ev.Finish
		a.hasFinish = true
		if ev.Usage != (Usage{}) {
			a.usage = ev.Usage
		}
		a.finalizeStreamingToolArgs()
		return true
	}
	return false
}

// finalizeStreamingToolArgs implements the RUN_FINISHED / stream-end safety net,
// promoting any tool calls still in ToolStreamingArgs to ToolArgsReady.
func (a *Accumulator) finalizeStreamingToolArgs() {
	for i := range a.slots {
		if a.slots[i].kind == PartToolCall && a.slots[i].toolState == ToolStreamingArgs {
			a.slots[i].toolState = ToolArgsReady
			a.slots[i].ver++
		}
	}
}

// Parts materializes an immutable slice of [Part] values from the current accumulator state.
func (a *Accumulator) Parts() []Part {
	if len(a.slots) == 0 {
		return nil
	}
	parts := make([]Part, len(a.slots))
	for i := range a.slots {
		parts[i] = slotToPart(&a.slots[i])
	}
	return parts
}

func slotToPart(s *activeSlot) Part {
	switch s.kind {
	case PartText:
		return Part{Kind: PartText, ID: s.partID, Text: string(s.buf)}
	case PartReasoning:
		return Part{
			Kind:      PartReasoning,
			ID:        s.partID,
			Text:      string(s.buf),
			Signature: s.signature,
			Redacted:  s.redacted,
		}
	case PartToolCall:
		return Part{
			Kind:      PartToolCall,
			ID:        s.partID,
			ToolName:  s.toolName,
			Text:      s.errText,
			Args:      validRawJSON(s.buf),
			Output:    validRawJSON(s.raw),
			ToolState: s.toolState,
			Outcome:   s.outcome,
			Duration:  s.duration,
		}
	case PartToolResult:
		return Part{
			Kind:      PartToolResult,
			ID:        s.partID,
			ToolName:  s.toolName,
			Text:      s.errText,
			Output:    validRawJSON(s.raw),
			ToolState: s.toolState,
			Outcome:   s.outcome,
			Duration:  s.duration,
		}
	case PartData:
		return Part{
			Kind:      PartData,
			ID:        s.partID,
			MediaType: s.mediaType,
			Text:      string(s.buf),
			Output:    validRawJSON(s.buf),
		}
	case PartSource:
		return Part{
			Kind:  PartSource,
			ID:    s.partID,
			Title: s.title,
			URL:   s.url,
			Text:  string(s.buf),
		}
	case PartAttachment:
		return Part{
			Kind:      PartAttachment,
			ID:        s.partID,
			Title:     s.title,
			MediaType: s.mediaType,
			URL:       s.url,
			Data:      slices.Clone(s.raw),
		}
	default:
		return Part{Kind: s.kind}
	}
}

func validRawJSON(b []byte) json.RawMessage {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return nil
	}
	return slices.Clone(json.RawMessage(trimmed))
}

func extractErrorText(raw json.RawMessage, fallback string) string {
	if fallback != "" {
		return fallback
	}
	if len(raw) == 0 {
		return "tool execution failed"
	}
	var obj struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Error != "" {
		return obj.Error
	}
	return string(raw)
}

type viewObserver interface {
	scheduleFlush()
}

type queuedSend struct {
	parts []Part
}

type stagedToolCall struct {
	slotIdx     int
	callID      string
	toolName    string
	args        json.RawMessage
	serverOwned bool
	approved    bool
	decided     bool
	denyReason  string
}

type postUnlockHooks struct {
	obs0       viewObserver
	obsMany    []viewObserver
	onSnapshot func(Snapshot)
	snap       Snapshot
	hasSnap    bool
	onFinish   func(Message)
	finishMsg  Message
	hasFinish  bool
	onError    func(error)
	err        error
}

func (h postUnlockHooks) fire() {
	if h.obs0 != nil {
		h.obs0.scheduleFlush()
	}
	for _, obs := range h.obsMany {
		obs.scheduleFlush()
	}
	if h.hasSnap && h.onSnapshot != nil {
		h.onSnapshot(h.snap)
	}
	if h.hasFinish && h.onFinish != nil {
		h.onFinish(h.finishMsg)
	}
	if h.err != nil && h.onError != nil {
		h.onError(h.err)
	}
}

// Session is a concurrency-safe, windowless chat and multi-step tool state machine.
type Session struct {
	mu   sync.Mutex
	cond sync.Cond

	transport Transport
	clock     Clock
	maxSteps  int
	whenBusy  BusyPolicy
	maxQueued int

	threadID        string
	model           string
	system          string
	params          map[string]any
	tools           map[string]Tool
	toolSchemas     []ToolSchema
	prepareMessages func([]Message) []Message
	onSnapshot      func(Snapshot)
	onFinish        func(Message)
	onError         func(error)

	closed        bool
	runGen        uint64
	runCancel     *runCancelCtx
	userMutations uint64
	msgSeq        uint64
	snapRev       uint64

	status        ChatStatus
	lastErr       error
	totalUsage    Usage
	stepUsageSum  Usage
	committed     []Message
	committedRefs []MessageRef
	queue         []queuedSend

	acc              Accumulator
	activeModel      string
	stagedCalls      []stagedToolCall
	pendingApprovals []ApprovalRequest
	serverDecisions  []ApprovalDecision

	uiVer        uint64
	committedVer uint64
	approvalsVer uint64
	observers    []viewObserver
}

// NewSession constructs a headless [Session] using transport and optional configuration.
// It panics if transport is nil or more than one [SessionOptions] is supplied.
func NewSession(transport Transport, opts ...SessionOptions) *Session {
	if transport == nil {
		panic("ai.NewSession: nil Transport")
	}
	if len(opts) > 1 {
		panic("ai.NewSession: expected at most one SessionOptions")
	}
	var opt SessionOptions
	if len(opts) == 1 {
		opt = opts[0]
	}
	clk := sanitizeSessionClock(opt.Clock)
	maxSteps := opt.MaxSteps
	if maxSteps <= 0 {
		maxSteps = defaultMaxSteps
	}
	maxQueued := opt.MaxQueued
	if maxQueued <= 0 {
		maxQueued = defaultMaxQueued
	}
	threadID := opt.ThreadID
	if threadID == "" {
		threadID = "default"
	}

	s := &Session{
		transport:       transport,
		clock:           clk,
		maxSteps:        maxSteps,
		whenBusy:        opt.WhenBusy,
		maxQueued:       maxQueued,
		threadID:        threadID,
		model:           opt.Model,
		system:          opt.System,
		params:          maps.Clone(opt.Params),
		tools:           make(map[string]Tool, len(opt.Tools)),
		prepareMessages: opt.PrepareMessages,
		onSnapshot:      opt.OnSnapshot,
		onFinish:        opt.OnFinish,
		onError:         opt.OnError,
		status:          ChatStatus{Phase: PhaseIdle},
		committedVer:    1,
		approvalsVer:    1,
		uiVer:           1,
	}
	s.cond.L = &s.mu
	s.acc.turnSeq = 1
	s.acc.layoutVer = 1

	if len(opt.Tools) > 0 {
		s.toolSchemas = make([]ToolSchema, 0, len(opt.Tools))
		for _, t := range opt.Tools {
			if t == nil {
				continue
			}
			s.tools[t.Name()] = t
			s.toolSchemas = append(s.toolSchemas, ToolSchema{
				Name:        t.Name(),
				Description: t.Description(),
				Parameters:  t.Schema(),
			})
		}
	}

	if opt.InitialSnapshot != nil {
		s.applySnapshotLocked(*opt.InitialSnapshot)
	} else if len(opt.InitialMessages) > 0 {
		s.setCommittedLocked(opt.InitialMessages)
	}
	return s
}

var smallUserIDs = [64]string{
	"u-1", "u-2", "u-3", "u-4", "u-5", "u-6", "u-7", "u-8",
	"u-9", "u-10", "u-11", "u-12", "u-13", "u-14", "u-15", "u-16",
	"u-17", "u-18", "u-19", "u-20", "u-21", "u-22", "u-23", "u-24",
	"u-25", "u-26", "u-27", "u-28", "u-29", "u-30", "u-31", "u-32",
	"u-33", "u-34", "u-35", "u-36", "u-37", "u-38", "u-39", "u-40",
	"u-41", "u-42", "u-43", "u-44", "u-45", "u-46", "u-47", "u-48",
	"u-49", "u-50", "u-51", "u-52", "u-53", "u-54", "u-55", "u-56",
	"u-57", "u-58", "u-59", "u-60", "u-61", "u-62", "u-63", "u-64",
}

var smallAsstIDs = [64]string{
	"a-1", "a-2", "a-3", "a-4", "a-5", "a-6", "a-7", "a-8",
	"a-9", "a-10", "a-11", "a-12", "a-13", "a-14", "a-15", "a-16",
	"a-17", "a-18", "a-19", "a-20", "a-21", "a-22", "a-23", "a-24",
	"a-25", "a-26", "a-27", "a-28", "a-29", "a-30", "a-31", "a-32",
	"a-33", "a-34", "a-35", "a-36", "a-37", "a-38", "a-39", "a-40",
	"a-41", "a-42", "a-43", "a-44", "a-45", "a-46", "a-47", "a-48",
	"a-49", "a-50", "a-51", "a-52", "a-53", "a-54", "a-55", "a-56",
	"a-57", "a-58", "a-59", "a-60", "a-61", "a-62", "a-63", "a-64",
}

func (s *Session) nextIDLocked(prefix string) string {
	s.msgSeq++
	if s.msgSeq <= 64 {
		if prefix == "u" {
			return smallUserIDs[s.msgSeq-1]
		}
		if prefix == "a" {
			return smallAsstIDs[s.msgSeq-1]
		}
	}
	var b [32]byte
	out := append(b[:0], prefix...)
	out = append(out, '-')
	out = strconv.AppendUint(out, s.msgSeq, 10)
	return string(out)
}

func parseTrailingMsgSeq(id string) uint64 {
	dash := strings.LastIndexByte(id, '-')
	if dash < 0 || dash+1 >= len(id) {
		return 0
	}
	var n uint64
	for i := dash + 1; i < len(id); i++ {
		c := id[i]
		if c < '0' || c > '9' {
			return 0
		}
		d := uint64(c - '0')
		if n > (math.MaxUint64-d)/10 {
			return math.MaxUint64
		}
		n = n*10 + d
	}
	return n
}

func (s *Session) advanceMsgSeqForIDLocked(id string) {
	if n := parseTrailingMsgSeq(id); n > s.msgSeq {
		s.msgSeq = n
	}
}

func (s *Session) setCommittedLocked(msgs []Message) {
	s.committed = s.committed[:0]
	s.committedRefs = s.committedRefs[:0]
	if n := uint64(len(msgs)); n > s.msgSeq {
		s.msgSeq = n
	}
	for i := range msgs {
		s.advanceMsgSeqForIDLocked(msgs[i].ID)
	}
	var usage Usage
	for i := range msgs {
		m := msgs[i].Clone()
		if m.ID == "" {
			m.ID = s.nextIDLocked("m")
		}
		if m.Rev == 0 {
			m.Rev = 1
		}
		s.committed = append(s.committed, m)
		s.committedRefs = append(s.committedRefs, MessageRef{ID: m.ID, Rev: m.Rev, Role: m.Role})
		usage = usage.Add(m.Usage)
	}
	if n := uint64(len(s.committed)); n > s.msgSeq {
		s.msgSeq = n
	}
	s.totalUsage = usage
	s.committedVer++
	s.uiVer++
}

func (s *Session) appendCommittedLocked(m Message) {
	if m.ID == "" {
		m.ID = s.nextIDLocked("m")
	} else {
		s.advanceMsgSeqForIDLocked(m.ID)
	}
	if m.Rev == 0 {
		m.Rev = 1
	}
	s.committed = append(s.committed, m)
	if n := uint64(len(s.committed)); n > s.msgSeq {
		s.msgSeq = n
	}
	s.committedRefs = append(s.committedRefs, MessageRef{ID: m.ID, Rev: m.Rev, Role: m.Role})
	s.totalUsage = s.totalUsage.Add(m.Usage)
	s.committedVer++
	s.snapRev++
	s.uiVer++
}

func (s *Session) hooksLocked(includeSnap bool, finishMsg *Message, err error) postUnlockHooks {
	h := postUnlockHooks{
		onSnapshot: s.onSnapshot,
		onFinish:   s.onFinish,
		onError:    s.onError,
		err:        err,
	}
	switch len(s.observers) {
	case 0:
	case 1:
		h.obs0 = s.observers[0]
	default:
		h.obsMany = slices.Clone(s.observers)
	}
	if includeSnap && (s.onSnapshot != nil || len(s.observers) > 0) {
		if s.onSnapshot != nil {
			h.snap = s.snapshotLocked()
			h.hasSnap = true
		}
	}
	if finishMsg != nil && s.onFinish != nil {
		h.finishMsg = finishMsg.Clone()
		h.hasFinish = true
	}
	return h
}

func (s *Session) snapshotLocked() Snapshot {
	msgs := make([]Message, len(s.committed), len(s.committed)+1)
	for i := range s.committed {
		msgs[i] = s.committed[i].Clone()
	}
	var apps []ApprovalRequest
	var srvDecs []ApprovalDecision
	if s.status.Phase == PhaseAwaitingApproval && len(s.pendingApprovals) > 0 {
		apps = make([]ApprovalRequest, len(s.pendingApprovals))
		for i := range s.pendingApprovals {
			apps[i] = s.pendingApprovals[i].Clone()
		}
		if len(s.serverDecisions) > 0 {
			srvDecs = make([]ApprovalDecision, len(s.serverDecisions))
			for i := range s.serverDecisions {
				srvDecs[i] = s.serverDecisions[i].Clone()
			}
		}
		if s.acc.HasContent() {
			msgID := s.acc.messageID
			if msgID == "" {
				msgID = apps[0].MessageID
			}
			msgs = append(msgs, Message{
				ID:        msgID,
				Rev:       1,
				Role:      RoleAssistant,
				Model:     s.activeModel,
				Parts:     s.acc.Parts(),
				CreatedAt: s.acc.createdAt,
				Finish:    s.acc.finish,
				Usage:     s.stepUsageSum.Add(s.acc.usage),
			})
		}
	}
	return Snapshot{
		Schema:          1,
		Revision:        s.snapRev,
		ThreadID:        s.threadID,
		Model:           s.model,
		Messages:        msgs,
		Approvals:       apps,
		ServerDecisions: srvDecs,
		Usage:           s.totalUsage,
	}
}

func (s *Session) applySnapshotLocked(snap Snapshot) {
	s.acc.Reset()
	s.stagedCalls = nil
	s.pendingApprovals = nil
	s.serverDecisions = nil
	if snap.ThreadID != "" {
		s.threadID = snap.ThreadID
	}
	if snap.Model != "" {
		s.model = snap.Model
	}
	s.snapRev = max(s.snapRev+1, snap.Revision)

	msgs := snap.Messages
	if len(snap.Approvals) > 0 {
		var paused Message
		if len(msgs) > 0 && msgs[len(msgs)-1].Role == RoleAssistant && isPausedApprovalAssistantMessage(msgs[len(msgs)-1], snap.Approvals) {
			paused = msgs[len(msgs)-1]
			msgs = msgs[:len(msgs)-1]
		} else {
			paused = Message{
				ID:     snap.Approvals[0].MessageID,
				Rev:    1,
				Role:   RoleAssistant,
				Model:  s.model,
				Finish: FinishInterrupt,
			}
		}
		s.setCommittedLocked(msgs)
		if snap.Usage != (Usage{}) {
			s.totalUsage = snap.Usage
		}
		s.restorePausedTurnLocked(paused, snap.Approvals, snap.ServerDecisions)
		return
	}

	s.setCommittedLocked(msgs)
	if snap.Usage != (Usage{}) {
		s.totalUsage = snap.Usage
	}
	s.status = ChatStatus{Phase: PhaseIdle}
	s.lastErr = nil
	s.approvalsVer++
	s.uiVer++
}

func isPausedApprovalAssistantMessage(m Message, approvals []ApprovalRequest) bool {
	if m.Finish == FinishInterrupt {
		return true
	}
	if m.ID != "" {
		for j := range approvals {
			if approvals[j].MessageID == m.ID {
				return true
			}
		}
	}
	for i := range m.Parts {
		if m.Parts[i].Kind != PartToolCall {
			continue
		}
		if m.Parts[i].ToolState == ToolAwaitingApproval {
			return true
		}
		for j := range approvals {
			if m.Parts[i].ID != "" && m.Parts[i].ID == approvals[j].CallID {
				return true
			}
		}
	}
	return false
}

func matchToolCallResults(parts []Part) []bool {
	hasResult := make([]bool, len(parts))
	usedResult := make([]bool, len(parts))
	for i := range parts {
		if parts[i].Kind != PartToolCall {
			continue
		}
		callID := parts[i].ID
		for j := i + 1; j < len(parts); j++ {
			if parts[j].Kind == PartToolCall && parts[j].ID == callID {
				break
			}
			if parts[j].Kind == PartToolResult && !usedResult[j] && parts[j].ID == callID {
				hasResult[i] = true
				usedResult[j] = true
				break
			}
		}
	}
	return hasResult
}

func (s *Session) restorePausedTurnLocked(paused Message, approvals []ApprovalRequest, serverDecisions []ApprovalDecision) {
	s.advanceMsgSeqForIDLocked(paused.ID)
	s.acc.messageID = paused.ID
	if s.acc.messageID == "" && len(approvals) > 0 && approvals[0].MessageID != "" {
		s.acc.messageID = approvals[0].MessageID
		s.advanceMsgSeqForIDLocked(s.acc.messageID)
	}
	if s.acc.messageID == "" {
		s.acc.messageID = s.nextIDLocked("a")
	}
	s.acc.createdAt = paused.CreatedAt
	if s.acc.createdAt.IsZero() {
		s.acc.createdAt = s.clock.Now()
	}
	s.acc.finish = paused.Finish
	s.acc.hasFinish = paused.Finish != FinishStop
	s.activeModel = paused.Model
	if s.activeModel == "" {
		s.activeModel = s.model
	}
	s.stepUsageSum = paused.Usage

	srvDecSet := make(map[string]ApprovalDecision, len(serverDecisions))
	if len(serverDecisions) > 0 {
		s.serverDecisions = make([]ApprovalDecision, len(serverDecisions))
		for i := range serverDecisions {
			dec := serverDecisions[i].Clone()
			dec.Args = validRawJSON(dec.Args)
			s.serverDecisions[i] = dec
			srvDecSet[dec.CallID] = dec
		}
	}

	appSet := make(map[string]ApprovalRequest, len(approvals))
	matchedApp := make(map[string]bool, len(approvals))
	for _, a := range approvals {
		appSet[a.CallID] = a
	}

	hasResult := matchToolCallResults(paused.Parts)
	for partIdx, p := range paused.Parts {
		idx := s.acc.openSlot(p.Kind, p.ID)
		slot := &s.acc.slots[idx]
		slot.title = p.Title
		slot.url = p.URL
		slot.mediaType = p.MediaType
		slot.signature = p.Signature
		slot.redacted = p.Redacted
		slot.toolName = p.ToolName
		slot.toolState = p.ToolState
		slot.outcome = p.Outcome
		slot.duration = p.Duration
		if p.Kind == PartToolCall {
			slot.buf = append(slot.buf[:0], p.Args...)
			slot.raw = append(slot.raw[:0], p.Output...)
			slot.errText = p.Text

			if hasResult[partIdx] {
				slot.answered = true
				continue
			}
			if app, ok := appSet[p.ID]; ok {
				matchedApp[p.ID] = true
				if len(app.Args) > 0 {
					slot.buf = append(slot.buf[:0], app.Args...)
				}
				slot.toolState = ToolAwaitingApproval
				slot.answered = false
				s.stagedCalls = append(s.stagedCalls, stagedToolCall{
					slotIdx:     idx,
					callID:      p.ID,
					toolName:    p.ToolName,
					args:        validRawJSON(slot.buf),
					serverOwned: app.ServerOwned,
				})
				continue
			}
			if dec, isSrv := srvDecSet[p.ID]; isSrv {
				slot.answered = false
				s.stagedCalls = append(s.stagedCalls, stagedToolCall{
					slotIdx:     idx,
					callID:      p.ID,
					toolName:    p.ToolName,
					args:        slices.Clone(dec.Args),
					serverOwned: true,
					approved:    dec.Approved,
					decided:     true,
					denyReason:  dec.Reason,
				})
				continue
			}
			if p.Outcome == OutcomeDenied {
				slot.toolState = ToolFailed
				slot.outcome = OutcomeDenied
				slot.answered = false
				denyReason := strings.TrimPrefix(p.Text, "tool call denied: ")
				if strings.TrimSpace(denyReason) == "" {
					denyReason = "denied by user"
				}
				s.stagedCalls = append(s.stagedCalls, stagedToolCall{
					slotIdx:    idx,
					callID:     p.ID,
					toolName:   p.ToolName,
					args:       validRawJSON(p.Args),
					approved:   false,
					decided:    true,
					denyReason: denyReason,
				})
				continue
			}
			// Auto-approved or already-approved client tool call in the paused batch.
			slot.toolState = ToolArgsReady
			slot.answered = false
			s.stagedCalls = append(s.stagedCalls, stagedToolCall{
				slotIdx:  idx,
				callID:   p.ID,
				toolName: p.ToolName,
				args:     validRawJSON(p.Args),
				approved: true,
				decided:  true,
			})
		} else if p.Kind == PartToolResult || p.Kind == PartAttachment {
			slot.raw = append(slot.raw[:0], p.Output...)
			if len(p.Data) > 0 {
				slot.raw = append(slot.raw[:0], p.Data...)
			}
			slot.errText = p.Text
		} else {
			slot.buf = append(slot.buf[:0], p.Text...)
		}
	}

	// Synthesize slots for any ApprovalRequest that lacked a matching PartToolCall in paused.Parts.
	for _, a := range approvals {
		if matchedApp[a.CallID] {
			continue
		}
		cleanArgs := validRawJSON(a.Args)
		idx := s.acc.openSlot(PartToolCall, a.CallID)
		slot := &s.acc.slots[idx]
		slot.toolName = a.ToolName
		slot.toolState = ToolAwaitingApproval
		slot.outcome = OutcomePending
		slot.buf = append(slot.buf[:0], cleanArgs...)
		s.stagedCalls = append(s.stagedCalls, stagedToolCall{
			slotIdx:     idx,
			callID:      a.CallID,
			toolName:    a.ToolName,
			args:        cleanArgs,
			serverOwned: a.ServerOwned,
		})
	}

	s.pendingApprovals = make([]ApprovalRequest, len(approvals))
	for i := range approvals {
		cp := approvals[i].Clone()
		cp.Args = validRawJSON(cp.Args)
		if cp.MessageID == "" {
			cp.MessageID = s.acc.messageID
		}
		s.pendingApprovals[i] = cp
	}
	s.status = ChatStatus{Phase: PhaseAwaitingApproval, Step: 1}
	s.lastErr = nil
	s.approvalsVer++
	s.uiVer++
}

// ThreadID returns the session's conversation thread identifier.
func (s *Session) ThreadID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threadID
}

// Model returns the currently configured model identifier.
func (s *Session) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

// SetModel updates the model identifier used for subsequent requests.
func (s *Session) SetModel(model string) {
	s.mu.Lock()
	s.model = model
	s.uiVer++
	hooks := s.hooksLocked(false, nil, nil)
	s.mu.Unlock()
	hooks.fire()
}

// SetSystem updates the system prompt sent on subsequent requests.
func (s *Session) SetSystem(system string) {
	s.mu.Lock()
	s.system = system
	s.mu.Unlock()
}

// SetParam sets or updates an arbitrary provider parameter forwarded in [Request.Params].
func (s *Session) SetParam(key string, value any) {
	s.mu.Lock()
	if s.params == nil {
		s.params = make(map[string]any)
	}
	s.params[key] = value
	s.mu.Unlock()
}

// Status returns the current atomic [ChatStatus].
func (s *Session) Status() ChatStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Err returns the terminal error from the most recent [PhaseFailed] transition, or nil.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// Usage returns cumulative token consumption across all committed messages and active steps.
func (s *Session) Usage() Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalUsage.Add(s.stepUsageSum).Add(s.acc.usage)
}

// Committed returns a deep copy of all settled messages in the transcript.
func (s *Session) Committed() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.committed) == 0 {
		return nil
	}
	out := make([]Message, len(s.committed))
	for i := range s.committed {
		out[i] = s.committed[i].Clone()
	}
	return out
}

// Message looks up a committed message by ID.
func (s *Session) Message(id string) (Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.committed) - 1; i >= 0; i-- {
		if s.committed[i].ID == id {
			return s.committed[i].Clone(), true
		}
	}
	return Message{}, false
}

// PendingApprovals returns a copy of all currently paused tool approval requests.
func (s *Session) PendingApprovals() []ApprovalRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pendingApprovals) == 0 {
		return nil
	}
	out := make([]ApprovalRequest, len(s.pendingApprovals))
	for i := range s.pendingApprovals {
		out[i] = s.pendingApprovals[i].Clone()
	}
	return out
}

// Snapshot captures an immutable [Snapshot] of the session's transcript, pending approvals, and usage.
func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

// Wait blocks until the session is no longer in a busy phase ([PhaseConnecting],
// [PhaseStreaming], or [PhaseExecutingTools]), or until ctx is canceled.
func (s *Session) Wait(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var stopWake func() bool
	if ctx.Done() != nil {
		stopWake = context.AfterFunc(ctx, func() {
			s.mu.Lock()
			s.cond.Broadcast()
			s.mu.Unlock()
		})
		defer stopWake()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.status.Busy() && !s.closed {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.cond.Wait()
	}
	return ctx.Err()
}

// Hydrate applies snap if no local user mutations have occurred on this session yet.
// Returns true if the snapshot was adopted.
func (s *Session) Hydrate(snap Snapshot) bool {
	s.mu.Lock()
	if s.closed || s.userMutations > 0 || s.status.Busy() {
		s.mu.Unlock()
		return false
	}
	s.applySnapshotLocked(snap)
	hooks := s.hooksLocked(false, nil, nil)
	s.mu.Unlock()
	hooks.fire()
	return true
}

// Send trims text, appends a [RoleUser] message, and starts an asynchronous streaming turn.
// Whitespace-only text is ignored with a nil error.
func (s *Session) Send(text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	return s.sendOwnedParts([]Part{{Kind: PartText, Text: trimmed}})
}

// SendParts appends a [RoleUser] message containing parts and starts an asynchronous turn.
func (s *Session) SendParts(parts ...Part) error {
	if len(parts) == 0 {
		return nil
	}
	cloned := make([]Part, len(parts))
	for i := range parts {
		cloned[i] = parts[i].Clone()
	}
	return s.sendOwnedParts(cloned)
}

func (s *Session) sendOwnedParts(cloned []Part) error {

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.status.Phase == PhaseAwaitingApproval {
		s.mu.Unlock()
		return ErrAwaitingApproval
	}
	if s.status.Busy() {
		switch s.whenBusy {
		case BusyReject:
			s.mu.Unlock()
			return ErrBusy
		case BusyQueue:
			if len(s.queue) >= s.maxQueued {
				s.mu.Unlock()
				return ErrBusy
			}
			s.queue = append(s.queue, queuedSend{parts: cloned})
			s.mu.Unlock()
			return nil
		case BusyInterrupt:
			s.cancelActiveLocked(true)
		}
	}

	s.userMutations++
	gen, runCtx := s.beginUserTurnLocked(cloned)
	hooks := s.hooksLocked(true, nil, nil)
	s.mu.Unlock()

	hooks.fire()
	go runSessionStepLoop(s, runCtx, gen, 1)
	return nil
}

func (s *Session) beginUserTurnLocked(userParts []Part) (uint64, context.Context) {
	s.msgSeq += 2
	var idBuf [48]byte
	b := append(idBuf[:0], 'u', '-')
	b = strconv.AppendUint(b, s.msgSeq-1, 10)
	uLen := len(b)
	b = append(b, 'a', '-')
	b = strconv.AppendUint(b, s.msgSeq, 10)
	aLen := len(b)
	b = append(b, 'r', '-')
	b = strconv.AppendUint(b, s.runGen+1, 10)
	ids := string(b)

	userMsg := Message{
		ID:        ids[:uLen],
		Rev:       1,
		Role:      RoleUser,
		Parts:     userParts,
		CreatedAt: s.clock.Now(),
	}
	s.appendCommittedLocked(userMsg)
	gen, ctx := s.startStreamRunLocked()
	s.acc.messageID = ids[uLen:aLen]
	s.acc.runID = ids[aLen:]
	return gen, ctx
}

func (s *Session) startStreamRunLocked() (uint64, context.Context) {
	if s.runCancel != nil {
		s.runCancel.cancel()
		s.runCancel = nil
	}
	s.runGen++
	gen := s.runGen
	s.acc.Reset()
	s.acc.createdAt = s.clock.Now()
	s.stagedCalls = nil
	s.pendingApprovals = nil
	s.serverDecisions = nil
	s.stepUsageSum = Usage{}
	s.activeModel = s.model
	s.lastErr = nil
	s.status = ChatStatus{Phase: PhaseConnecting, Step: 1}
	s.approvalsVer++
	s.uiVer++

	ctx := newRunCancelCtx()
	s.runCancel = ctx
	return gen, ctx
}

func (s *Session) cancelActiveLocked(commitPartial bool) {
	if s.runCancel != nil {
		s.runCancel.cancel()
		s.runCancel = nil
	}
	s.runGen++
	if commitPartial && s.acc.HasContent() {
		s.cancelUnansweredSlotsLocked()
		msg := s.buildAssistantMessageLocked(StopAborted)
		s.appendCommittedLocked(msg)
	}
	s.acc.Reset()
	s.stagedCalls = nil
	s.pendingApprovals = nil
	s.serverDecisions = nil
	s.stepUsageSum = Usage{}
	s.approvalsVer++
	s.uiVer++
}

func (s *Session) cancelUnansweredSlotsLocked() {
	n := len(s.acc.slots)
	for i := range n {
		slot := &s.acc.slots[i]
		if slot.kind == PartToolCall && !slot.answered {
			outcome := OutcomeCancelled
			errMsg := "tool call cancelled"
			if slot.outcome == OutcomeDenied && slot.errText != "" {
				outcome = OutcomeDenied
				errMsg = slot.errText
			}
			partID := slot.partID
			toolName := slot.toolName
			slot.toolState = ToolFailed
			slot.outcome = outcome
			slot.errText = errMsg
			slot.answered = true
			slot.ver++

			out, _ := json.Marshal(struct {
				Error string `json:"error"`
			}{Error: errMsg})
			resIdx := s.acc.openSlot(PartToolResult, partID)
			rs := &s.acc.slots[resIdx]
			rs.toolName = toolName
			rs.raw = append(rs.raw[:0], out...)
			rs.toolState = ToolFailed
			rs.outcome = outcome
			rs.errText = errMsg
			rs.ver++
		}
	}
}

func (s *Session) buildAssistantMessageLocked(stop StopReason) Message {
	msgID := s.acc.messageID
	if msgID == "" {
		msgID = s.nextIDLocked("a")
	}
	createdAt := s.acc.createdAt
	if createdAt.IsZero() {
		createdAt = s.clock.Now()
	}
	return Message{
		ID:         msgID,
		Rev:        1,
		Role:       RoleAssistant,
		Model:      s.activeModel,
		Parts:      s.acc.Parts(),
		CreatedAt:  createdAt,
		Finish:     s.acc.finish,
		StopReason: stop,
		Usage:      s.stepUsageSum.Add(s.acc.usage),
	}
}

// Stop aborts any active stream, client tool execution, or pending approval pause,
// committing any already-streamed partial assistant content with [StopAborted].
func (s *Session) Stop() {
	s.mu.Lock()
	if s.closed || !s.status.CanStop() {
		s.mu.Unlock()
		return
	}
	s.queue = s.queue[:0]
	s.cancelActiveLocked(true)
	s.status = ChatStatus{Phase: PhaseStopped, Kind: ErrorCanceled}
	s.cond.Broadcast()
	hooks := s.hooksLocked(true, nil, nil)
	s.mu.Unlock()
	hooks.fire()
}

// Clear cancels any active run, drops queued messages, and wipes all transcript history.
func (s *Session) Clear() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.userMutations++
	s.queue = s.queue[:0]
	s.cancelActiveLocked(false)
	s.committed = s.committed[:0]
	s.committedRefs = s.committedRefs[:0]
	s.totalUsage = Usage{}
	s.lastErr = nil
	s.status = ChatStatus{Phase: PhaseIdle}
	s.committedVer++
	s.snapRev++
	s.uiVer++
	s.cond.Broadcast()
	hooks := s.hooksLocked(true, nil, nil)
	s.mu.Unlock()
	hooks.fire()
}

// Close permanently shuts down the session, canceling any in-flight run.
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.queue = nil
	s.cancelActiveLocked(false)
	s.observers = nil
	s.status = ChatStatus{Phase: PhaseIdle}
	s.cond.Broadcast()
	s.mu.Unlock()
}

// Reload truncates all messages after the last [RoleUser] message and re-streams the assistant reply.
// If no [RoleUser] message exists in the transcript, Reload is a nil no-op.
func (s *Session) Reload() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	lastUser := -1
	for i := len(s.committed) - 1; i >= 0; i-- {
		if s.committed[i].Role == RoleUser {
			lastUser = i
			break
		}
	}
	if lastUser < 0 {
		s.mu.Unlock()
		return nil
	}

	s.userMutations++
	s.queue = s.queue[:0]
	s.cancelActiveLocked(false)
	s.truncateCommittedToLocked(lastUser + 1)
	gen, runCtx := s.startStreamRunLocked()
	hooks := s.hooksLocked(true, nil, nil)
	s.mu.Unlock()

	hooks.fire()
	go runSessionStepLoop(s, runCtx, gen, 1)
	return nil
}

// EditText replaces the target [RoleUser] message with newText, truncates all subsequent
// messages, increments its [Message.Rev], and starts a fresh assistant run.
func (s *Session) EditText(userMsgID, newText string) error {
	trimmed := strings.TrimSpace(newText)
	if trimmed == "" {
		return errors.New("ai: edited message text must not be empty")
	}
	return s.Edit(userMsgID, TextPart(trimmed))
}

// Edit replaces the target [RoleUser] message's parts, truncates subsequent history,
// increments its [Message.Rev], and starts a fresh assistant run.
func (s *Session) Edit(userMsgID string, newParts ...Part) error {
	if len(newParts) == 0 {
		return errors.New("ai: edited message must have at least one part")
	}
	cloned := make([]Part, len(newParts))
	for i := range newParts {
		cloned[i] = newParts[i].Clone()
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	targetIdx := -1
	for i := range s.committed {
		if s.committed[i].ID == userMsgID && s.committed[i].Role == RoleUser {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		s.mu.Unlock()
		return ErrMessageNotFound
	}

	s.userMutations++
	s.queue = s.queue[:0]
	s.cancelActiveLocked(false)
	s.truncateCommittedToLocked(targetIdx + 1)
	s.committed[targetIdx].Parts = cloned
	s.committed[targetIdx].Rev++
	s.committedRefs[targetIdx].Rev = s.committed[targetIdx].Rev
	s.committedVer++
	s.snapRev++

	gen, runCtx := s.startStreamRunLocked()
	hooks := s.hooksLocked(true, nil, nil)
	s.mu.Unlock()

	hooks.fire()
	go runSessionStepLoop(s, runCtx, gen, 1)
	return nil
}

func (s *Session) truncateCommittedToLocked(n int) {
	for i := n; i < len(s.committed); i++ {
		s.committed[i] = Message{}
	}
	s.committed = s.committed[:n]
	s.committedRefs = s.committedRefs[:n]
	var usage Usage
	for i := range s.committed {
		usage = usage.Add(s.committed[i].Usage)
	}
	s.totalUsage = usage
	s.committedVer++
	s.snapRev++
	s.uiVer++
}

// ApproveTool approves a paused tool call with its original arguments.
// When all pending approvals in the current batch are resolved, execution resumes automatically.
func (s *Session) ApproveTool(callID string) error {
	return s.ApproveToolWithArgs(callID, nil)
}

// ApproveToolWithArgs approves a paused tool call, replacing its JSON arguments when editedArgs is non-empty.
func (s *Session) ApproveToolWithArgs(callID string, editedArgs json.RawMessage) error {
	return s.resolveApproval(callID, true, editedArgs, "")
}

// DenyTool rejects a paused tool call, recording a synthetic error [PartToolResult] so
// model conversation history preserves strict tool_call / tool_result pairing.
func (s *Session) DenyTool(callID, reason string) error {
	if strings.TrimSpace(reason) == "" {
		reason = "denied by user"
	}
	return s.resolveApproval(callID, false, nil, reason)
}

func (s *Session) resolveApproval(callID string, approve bool, editedArgs json.RawMessage, denyReason string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.status.Phase != PhaseAwaitingApproval {
		s.mu.Unlock()
		return ErrUnknownToolCall
	}

	appIdx := -1
	for i := range s.pendingApprovals {
		if s.pendingApprovals[i].CallID == callID {
			appIdx = i
			break
		}
	}
	if appIdx < 0 {
		s.mu.Unlock()
		return ErrUnknownToolCall
	}
	var cleanEdited json.RawMessage
	if len(editedArgs) > 0 {
		trimmed := bytes.TrimSpace(editedArgs)
		if len(trimmed) == 0 || !json.Valid(trimmed) {
			s.mu.Unlock()
			return errors.New("ai: invalid edited tool JSON arguments")
		}
		cleanEdited = slices.Clone(json.RawMessage(trimmed))
	}
	s.userMutations++
	s.pendingApprovals = slices.Delete(s.pendingApprovals, appIdx, appIdx+1)
	s.approvalsVer++

	for i := range s.stagedCalls {
		st := &s.stagedCalls[i]
		if st.callID != callID {
			continue
		}
		st.decided = true
		st.approved = approve
		st.denyReason = denyReason
		if len(cleanEdited) > 0 {
			st.args = cleanEdited
		}
		if st.slotIdx >= 0 && st.slotIdx < len(s.acc.slots) {
			slot := &s.acc.slots[st.slotIdx]
			if len(cleanEdited) > 0 {
				slot.buf = append(slot.buf[:0], cleanEdited...)
			}
			if approve {
				slot.toolState = ToolArgsReady
			} else {
				msg := "tool call denied: " + denyReason
				out, _ := json.Marshal(struct {
					Error string `json:"error"`
				}{Error: msg})
				slot.toolState = ToolFailed
				slot.outcome = OutcomeDenied
				slot.errText = msg
				slot.raw = append(slot.raw[:0], out...)
			}
			slot.ver++
		}
		if st.serverOwned {
			s.serverDecisions = append(s.serverDecisions, ApprovalDecision{
				CallID:   st.callID,
				ToolName: st.toolName,
				Approved: approve,
				Args:     validRawJSON(st.args),
				Reason:   denyReason,
			})
		}
		break
	}

	s.snapRev++
	s.uiVer++

	if len(s.pendingApprovals) > 0 {
		hooks := s.hooksLocked(true, nil, nil)
		s.mu.Unlock()
		hooks.fire()
		return nil
	}

	// All pending approvals resolved: resume execution!
	if s.runCancel != nil {
		s.runCancel.cancel()
	}
	s.runGen++
	gen := s.runGen
	step := max(1, s.status.Step)
	s.status = ChatStatus{Phase: PhaseExecutingTools, Step: step}
	runCtx := newRunCancelCtx()
	s.runCancel = runCtx
	hooks := s.hooksLocked(false, nil, nil)
	s.mu.Unlock()

	hooks.fire()
	go s.executeStagedAndContinue(runCtx, gen, step)
	return nil
}

func (s *Session) buildRequestLocked(step int) Request {
	var history []Message
	extra := 0
	if s.acc.HasContent() {
		extra = 1
	}
	history = make([]Message, 0, len(s.committed)+extra)
	for i := range s.committed {
		m := s.committed[i]
		if s.prepareMessages == nil && isPureImmutableParts(m.Parts) {
			m.Parts = m.Parts[:len(m.Parts):len(m.Parts)]
			history = append(history, m)
		} else {
			history = append(history, m.Clone())
		}
	}
	if extra == 1 {
		history = append(history, Message{
			ID:        s.acc.messageID,
			Rev:       1,
			Role:      RoleAssistant,
			Model:     s.activeModel,
			Parts:     s.acc.Parts(),
			CreatedAt: s.acc.createdAt,
		})
	}
	var decisions []ApprovalDecision
	if len(s.serverDecisions) > 0 {
		decisions = slices.Clone(s.serverDecisions)
		s.serverDecisions = s.serverDecisions[:0]
	}
	var runID string
	if step == 1 && s.acc.runID != "" {
		runID = s.acc.runID
	} else {
		var runIDBuf [24]byte
		b := append(runIDBuf[:0], 'r', 'u', 'n', '-')
		b = strconv.AppendUint(b, s.runGen, 10)
		b = append(b, '-')
		b = strconv.AppendInt(b, int64(step), 10)
		runID = string(b)
	}

	var tools []ToolSchema
	if len(s.toolSchemas) > 0 {
		tools = slices.Clone(s.toolSchemas)
	}
	var params map[string]any
	if len(s.params) > 0 {
		params = maps.Clone(s.params)
	}

	return Request{
		ThreadID:    s.threadID,
		RunID:       runID,
		Step:        step,
		Model:       s.activeModel,
		System:      s.system,
		Messages:    history,
		Tools:       tools,
		Approvals:   decisions,
		LastEventID: s.acc.lastEventID,
		Params:      params,
	}
}

func runSessionStepLoop(s *Session, ctx context.Context, gen uint64, startStep int) {
	s.runStepLoop(ctx, gen, startStep)
}

func (s *Session) runStepLoop(ctx context.Context, gen uint64, startStep int) {
	step := startStep
	for {
		s.mu.Lock()
		if s.closed || s.runGen != gen || ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		// Reset step-scoped accumulator fields (keep previously accumulated parts across steps!).
		s.acc.forceNewTextSlot = true
		s.acc.finish = FinishStop
		s.acc.hasFinish = false
		s.acc.usage = Usage{}
		s.status = ChatStatus{Phase: PhaseConnecting, Step: step}
		s.uiVer++
		req := s.buildRequestLocked(step)
		prep := s.prepareMessages
		startHooks := s.hooksLocked(false, nil, nil)
		s.mu.Unlock()
		startHooks.fire()

		if prep != nil {
			req.Messages = prep(req.Messages)
			s.mu.Lock()
			stale := s.closed || s.runGen != gen || ctx.Err() != nil
			s.mu.Unlock()
			if stale {
				return
			}
		}

		var streamErr error
		for ev, err := range s.transport.Stream(ctx, req) {
			if err != nil {
				streamErr = err
				break
			}
			s.mu.Lock()
			if s.closed || s.runGen != gen || ctx.Err() != nil {
				s.mu.Unlock()
				return
			}
			changed := s.acc.Ingest(ev)
			if changed && s.status.Phase == PhaseConnecting && s.acc.HasContent() {
				s.status = ChatStatus{Phase: PhaseStreaming, Step: step}
			}
			var obs0 viewObserver
			var obsMany []viewObserver
			if changed {
				s.uiVer++
				switch len(s.observers) {
				case 0:
				case 1:
					obs0 = s.observers[0]
				default:
					obsMany = slices.Clone(s.observers)
				}
			}
			s.mu.Unlock()
			if obs0 != nil {
				obs0.scheduleFlush()
			}
			for _, o := range obsMany {
				o.scheduleFlush()
			}
		}

		if streamErr != nil {
			s.failRun(ctx, gen, classifyStreamError(streamErr), streamErr)
			return
		}

		// Step stream ended: run safety net and check for unanswered tool calls.
		nextAction := s.evaluateStepCompletion(ctx, gen, step)
		switch nextAction {
		case stepDone, stepPausedOrFailed:
			return
		case stepExecuteTools:
			if !s.runStagedToolsBatch(ctx, gen, step) {
				return
			}
			step++
		}
	}
}

type stepNext uint8

const (
	stepDone stepNext = iota
	stepPausedOrFailed
	stepExecuteTools
)

func classifyStreamError(err error) ErrorKind {
	if errors.Is(err, context.Canceled) {
		return ErrorCanceled
	}
	if errors.Is(err, ErrStreamTruncated) {
		return ErrorProtocol
	}
	return ErrorTransport
}

func (s *Session) failRun(ctx context.Context, gen uint64, kind ErrorKind, err error) {
	s.mu.Lock()
	if s.closed || s.runGen != gen {
		s.mu.Unlock()
		return
	}
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		s.mu.Unlock()
		return
	}
	s.queue = s.queue[:0]
	if s.acc.HasContent() {
		s.cancelUnansweredSlotsLocked()
		msg := s.buildAssistantMessageLocked(StopFailed)
		s.appendCommittedLocked(msg)
	}
	s.acc.Reset()
	s.stagedCalls = nil
	s.pendingApprovals = nil
	s.stepUsageSum = Usage{}
	s.lastErr = err
	s.status = ChatStatus{Phase: PhaseFailed, Kind: kind, Msg: err.Error()}
	s.uiVer++
	s.cond.Broadcast()
	hooks := s.hooksLocked(true, nil, err)
	s.mu.Unlock()
	hooks.fire()
}

func (s *Session) evaluateStepCompletion(ctx context.Context, gen uint64, step int) stepNext {
	s.mu.Lock()
	if s.closed || s.runGen != gen || ctx.Err() != nil {
		s.mu.Unlock()
		return stepPausedOrFailed
	}

	s.acc.finalizeStreamingToolArgs()
	s.stepUsageSum = s.stepUsageSum.Add(s.acc.usage)
	s.acc.usage = Usage{}

	// Gather unanswered tool calls from this step.
	var unansweredBuf [8]int
	unanswered := unansweredBuf[:0]
	for i := range s.acc.slots {
		if s.acc.slots[i].kind == PartToolCall && !s.acc.slots[i].answered {
			unanswered = append(unanswered, i)
		}
	}

	wantsTools := len(unanswered) > 0 && (s.acc.finish == FinishToolCalls || s.acc.finish == FinishInterrupt || !s.acc.hasFinish)
	if !wantsTools {
		var finishedMsg Message
		hasFinished := false
		if s.acc.HasContent() {
			if len(unanswered) > 0 {
				s.cancelUnansweredSlotsLocked()
			}
			finishedMsg = s.buildAssistantMessageLocked(StopNominal)
			s.appendCommittedLocked(finishedMsg)
			hasFinished = true
		}
		var finishPtr *Message
		if hasFinished && s.onFinish != nil {
			finishPtr = &finishedMsg
		}
		s.acc.Reset()
		s.stepUsageSum = Usage{}

		// Drain next queued user message if present.
		if len(s.queue) > 0 {
			next := s.queue[0]
			s.queue = slices.Delete(s.queue, 0, 1)
			nextGen, nextCtx := s.beginUserTurnLocked(next.parts)
			hooks := s.hooksLocked(true, finishPtr, nil)
			s.mu.Unlock()
			hooks.fire()
			go s.runStepLoop(nextCtx, nextGen, 1)
			return stepDone
		}

		s.status = ChatStatus{Phase: PhaseIdle}
		s.uiVer++
		s.cond.Broadcast()
		hooks := s.hooksLocked(true, finishPtr, nil)
		s.mu.Unlock()
		hooks.fire()
		return stepDone
	}

	if step >= s.maxSteps {
		s.mu.Unlock()
		s.failRun(ctx, gen, ErrorMaxSteps, ErrMaxStepsExceeded)
		return stepPausedOrFailed
	}

	if s.acc.messageID == "" {
		s.acc.messageID = s.nextIDLocked("a")
	}

	type approvalCandidate struct {
		slotIdx    int
		callID     string
		toolName   string
		rawArgs    json.RawMessage
		tool       Tool
		registered bool
		needsApp   bool
		checkErr   error
	}
	var candBuf [8]approvalCandidate
	candidates := candBuf[:0]
	hasRegistered := false
	for _, slotIdx := range unanswered {
		slot := &s.acc.slots[slotIdx]
		tool, registered := s.tools[slot.toolName]
		if registered {
			hasRegistered = true
		}
		candidates = append(candidates, approvalCandidate{
			slotIdx:    slotIdx,
			callID:     slot.partID,
			toolName:   slot.toolName,
			rawArgs:    slices.Clone(json.RawMessage(slot.buf)),
			tool:       tool,
			registered: registered,
		})
	}

	if hasRegistered {
		s.mu.Unlock()
		for i := range candidates {
			if candidates[i].registered {
				candidates[i].needsApp, candidates[i].checkErr = candidates[i].tool.RequiresApproval(candidates[i].rawArgs)
			}
		}
		s.mu.Lock()
		if s.closed || s.runGen != gen || ctx.Err() != nil {
			s.mu.Unlock()
			return stepPausedOrFailed
		}
	}

	s.stagedCalls = s.stagedCalls[:0]
	s.pendingApprovals = s.pendingApprovals[:0]

	for i := range candidates {
		c := &candidates[i]
		slot := &s.acc.slots[c.slotIdx]
		safeArgs := validRawJSON(c.rawArgs)

		if !c.registered {
			if s.acc.finish == FinishInterrupt {
				slot.toolState = ToolAwaitingApproval
				slot.ver++
				s.stagedCalls = append(s.stagedCalls, stagedToolCall{
					slotIdx:     c.slotIdx,
					callID:      c.callID,
					toolName:    c.toolName,
					args:        safeArgs,
					serverOwned: true,
				})
				s.pendingApprovals = append(s.pendingApprovals, ApprovalRequest{
					CallID:      c.callID,
					MessageID:   s.acc.messageID,
					ToolName:    c.toolName,
					Args:        safeArgs,
					ServerOwned: true,
				})
				continue
			}
			// Unknown client tool in normal tool_calls mode: emit recoverable error result.
			s.recordImmediateToolErrorLocked(c.slotIdx, OutcomeError, "unknown tool: "+c.toolName)
			continue
		}

		if c.checkErr != nil {
			s.recordImmediateToolErrorLocked(c.slotIdx, OutcomeError, "invalid tool arguments: "+c.checkErr.Error())
			continue
		}
		if c.needsApp || s.acc.finish == FinishInterrupt {
			slot.toolState = ToolAwaitingApproval
			slot.ver++
			s.stagedCalls = append(s.stagedCalls, stagedToolCall{
				slotIdx:  c.slotIdx,
				callID:   c.callID,
				toolName: c.toolName,
				args:     c.rawArgs,
			})
			s.pendingApprovals = append(s.pendingApprovals, ApprovalRequest{
				CallID:    c.callID,
				MessageID: s.acc.messageID,
				ToolName:  c.toolName,
				Args:      safeArgs,
			})
			continue
		}

		s.stagedCalls = append(s.stagedCalls, stagedToolCall{
			slotIdx:  c.slotIdx,
			callID:   c.callID,
			toolName: c.toolName,
			args:     c.rawArgs,
			approved: true,
			decided:  true,
		})
	}

	if len(s.pendingApprovals) > 0 {
		s.status = ChatStatus{Phase: PhaseAwaitingApproval, Step: step}
		s.approvalsVer++
		s.snapRev++
		s.uiVer++
		s.cond.Broadcast()
		hooks := s.hooksLocked(true, nil, nil)
		s.mu.Unlock()
		hooks.fire()
		return stepPausedOrFailed
	}

	s.status = ChatStatus{Phase: PhaseExecutingTools, Step: step}
	s.uiVer++
	hooks := s.hooksLocked(false, nil, nil)
	s.mu.Unlock()
	hooks.fire()
	return stepExecuteTools
}

func (s *Session) recordImmediateToolErrorLocked(slotIdx int, outcome ToolOutcome, errMsg string) {
	out, _ := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: errMsg})
	callID := s.acc.slots[slotIdx].partID
	toolName := s.acc.slots[slotIdx].toolName
	slot := &s.acc.slots[slotIdx]
	slot.toolState = ToolFailed
	slot.outcome = outcome
	slot.errText = errMsg
	slot.raw = append(slot.raw[:0], out...)
	slot.answered = true
	slot.ver++

	resIdx := s.acc.openSlot(PartToolResult, callID)
	rs := &s.acc.slots[resIdx]
	rs.toolName = toolName
	rs.raw = append(rs.raw[:0], out...)
	rs.toolState = ToolFailed
	rs.outcome = outcome
	rs.errText = errMsg
	rs.ver++
}

func (s *Session) executeStagedAndContinue(ctx context.Context, gen uint64, step int) {
	if !s.runStagedToolsBatch(ctx, gen, step) {
		return
	}
	s.runStepLoop(ctx, gen, step+1)
}

type toolExecTask struct {
	stagedIdx int
	slotIdx   int
	callID    string
	toolName  string
	tool      Tool
	args      json.RawMessage
}

type toolExecOutcome struct {
	output   json.RawMessage
	err      error
	duration time.Duration
	ran      bool
}

func (s *Session) runStagedToolsBatch(ctx context.Context, gen uint64, step int) bool {
	s.mu.Lock()
	if s.closed || s.runGen != gen || ctx.Err() != nil {
		s.mu.Unlock()
		return false
	}
	staged := slices.Clone(s.stagedCalls)
	s.stagedCalls = s.stagedCalls[:0]

	var tasks []toolExecTask
	for i := range staged {
		st := staged[i]
		if st.serverOwned || !st.approved {
			continue
		}
		tool, ok := s.tools[st.toolName]
		if !ok {
			continue
		}
		if st.slotIdx >= 0 && st.slotIdx < len(s.acc.slots) {
			s.acc.slots[st.slotIdx].toolState = ToolRunning
			s.acc.slots[st.slotIdx].ver++
		}
		tasks = append(tasks, toolExecTask{
			stagedIdx: i,
			slotIdx:   st.slotIdx,
			callID:    st.callID,
			toolName:  st.toolName,
			tool:      tool,
			args:      st.args,
		})
	}
	s.status = ChatStatus{Phase: PhaseExecutingTools, Step: step}
	s.uiVer++
	runHooks := s.hooksLocked(false, nil, nil)
	s.mu.Unlock()
	runHooks.fire()

	outcomes := make([]toolExecOutcome, len(staged))
	if len(tasks) == 1 {
		t := tasks[0]
		start := s.clock.Now()
		out, err := t.tool.ExecuteRaw(ctx, t.args)
		outcomes[t.stagedIdx] = toolExecOutcome{
			output:   out,
			err:      err,
			duration: s.clock.Now().Sub(start),
			ran:      true,
		}
	} else if len(tasks) > 1 {
		batchCtx, batchCancel := context.WithCancel(ctx)
		defer batchCancel()
		var wg sync.WaitGroup
		wg.Add(len(tasks))
		for _, task := range tasks {
			go func(t toolExecTask) {
				defer wg.Done()
				start := s.clock.Now()
				out, err := t.tool.ExecuteRaw(batchCtx, t.args)
				if err != nil && IsFatalToolError(err) {
					batchCancel()
				}
				outcomes[t.stagedIdx] = toolExecOutcome{
					output:   out,
					err:      err,
					duration: s.clock.Now().Sub(start),
					ran:      true,
				}
			}(task)
		}
		wg.Wait()
	}

	// Check for fatal tool errors before recording recoverable results.
	for i := range outcomes {
		if outcomes[i].err != nil && IsFatalToolError(outcomes[i].err) {
			s.failRun(ctx, gen, ErrorTool, outcomes[i].err)
			return false
		}
	}

	s.mu.Lock()
	if s.closed || s.runGen != gen || ctx.Err() != nil {
		s.mu.Unlock()
		return false
	}

	// Record results in exact deterministic arrival order.
	for i, st := range staged {
		if st.serverOwned {
			if st.slotIdx >= 0 && st.slotIdx < len(s.acc.slots) {
				s.acc.slots[st.slotIdx].answered = true
			}
			continue
		}
		if !st.approved {
			// Denied tool call: emit synthetic PartToolResult in arrival order.
			msg := "tool call denied: " + st.denyReason
			out, _ := json.Marshal(struct {
				Error string `json:"error"`
			}{Error: msg})
			if st.slotIdx >= 0 && st.slotIdx < len(s.acc.slots) {
				s.acc.slots[st.slotIdx].answered = true
			}
			resIdx := s.acc.openSlot(PartToolResult, st.callID)
			rs := &s.acc.slots[resIdx]
			rs.toolName = st.toolName
			rs.raw = append(rs.raw[:0], out...)
			rs.toolState = ToolFailed
			rs.outcome = OutcomeDenied
			rs.errText = msg
			rs.ver++
			continue
		}

		res := outcomes[i]
		if !res.ran {
			s.recordImmediateToolErrorLocked(st.slotIdx, OutcomeError, "unknown tool: "+st.toolName)
			continue
		}
		if res.err != nil {
			s.acc.slots[st.slotIdx].duration = res.duration
			s.recordImmediateToolErrorLocked(st.slotIdx, OutcomeError, res.err.Error())
			continue
		}

		slot := &s.acc.slots[st.slotIdx]
		slot.raw = append(slot.raw[:0], res.output...)
		slot.toolState = ToolSucceeded
		slot.outcome = OutcomeOK
		slot.duration = res.duration
		slot.answered = true
		slot.ver++

		resIdx := s.acc.openSlot(PartToolResult, st.callID)
		rs := &s.acc.slots[resIdx]
		rs.toolName = st.toolName
		rs.raw = append(rs.raw[:0], res.output...)
		rs.toolState = ToolSucceeded
		rs.outcome = OutcomeOK
		rs.duration = res.duration
		rs.ver++
	}

	s.uiVer++
	doneHooks := s.hooksLocked(false, nil, nil)
	s.mu.Unlock()
	doneHooks.fire()
	return true
}

func isPureImmutableParts(parts []Part) bool {
	for i := range parts {
		if len(parts[i].Data) > 0 || len(parts[i].Args) > 0 || len(parts[i].Output) > 0 {
			return false
		}
	}
	return true
}

func (s *Session) attachObserver(obs viewObserver) {
	s.mu.Lock()
	if !s.closed {
		s.observers = append(s.observers, obs)
	}
	s.mu.Unlock()
}

func (s *Session) detachObserver(obs viewObserver) {
	s.mu.Lock()
	if i := slices.Index(s.observers, obs); i >= 0 {
		s.observers = slices.Delete(s.observers, i, i+1)
	}
	s.mu.Unlock()
}
