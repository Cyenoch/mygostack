package ai

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
)

type contextClock struct {
	c        *ui.Context
	base     time.Time
	offsetNs atomic.Int64
}

// ContextClock returns a concurrency-safe [Clock] synchronized with c on the UI main thread.
// Call ContextClock on the UI main thread (for example, ContextClock(ui.Current())).
func ContextClock(c *ui.Context) Clock {
	if c == nil {
		panic("ai.ContextClock: nil *ui.Context")
	}
	return &contextClock{
		c:    c,
		base: c.Now(),
	}
}

func (cc *contextClock) Now() time.Time {
	return cc.base.Add(time.Duration(cc.offsetNs.Load()))
}

func (cc *contextClock) syncUI() {
	cc.offsetNs.Store(int64(cc.c.Now().Sub(cc.base)))
}

func (cc *contextClock) syncAt(now time.Time) {
	cc.offsetNs.Store(int64(now.Sub(cc.base)))
}

func sanitizeSessionClock(clk Clock) Clock {
	if clk == nil {
		return RealClock()
	}
	if uc, ok := clk.(*ui.Context); ok {
		return ContextClock(uc)
	}
	return clk
}

// ViewOption configures a reactive [ChatView] bound via [UseChat] or [UseSession].
type ViewOption func(*viewConfig)

type viewConfig struct {
	stateSig *ui.Signal[Snapshot]
}

// WithStateSignal bidirectionally synchronizes a [ChatView]'s committed snapshots
// and pending approval state with sig (for example, a signal returned by db.Persist).
// Asynchronous hydrations arriving on sig before any local user mutation automatically
// hydrate the session without requiring mygostack/ai to import mygostack/db.
func WithStateSignal(sig *ui.Signal[Snapshot]) ViewOption {
	return func(c *viewConfig) {
		c.stateSig = sig
	}
}

// ChatView exposes frame-coalesced MyGo reactive readers for a [Session] on [ui.Current].
type ChatView struct {
	sess  *Session
	win   *ui.Context
	owned bool

	ctxClock  *contextClock
	clockLoop *ui.FrameLoop

	stateSig       *ui.Signal[Snapshot]
	lastWrittenRev uint64
	hasWrittenSnap bool

	disposed       atomic.Bool
	flushScheduled atomic.Bool
	flushFn        func()

	appliedUIVer        uint64
	appliedCommittedVer uint64
	appliedLayoutVer    uint64
	appliedTurnSeq      uint64
	appliedApprovalsVer uint64
	appliedSnapRev      uint64

	statusSig             *ui.Signal[ChatStatus]
	errSig                *ui.Signal[error]
	usageSig              *ui.Signal[Usage]
	hasActiveSig          *ui.Signal[bool]
	activeModelSig        *ui.Signal[string]
	committedRefsSig      *ui.Signal[[]MessageRef]
	activeSlotsSig        *ui.Signal[[]PartSlot]
	streamingTextSig      *ui.Signal[string]
	streamingReasoningSig *ui.Signal[string]
	approvalsSig          *ui.Signal[[]ApprovalRequest]

	slotVers   []uint64
	prevNSlots int
	textSlots  []*ui.Signal[string]
	toolSlots  []*ui.Signal[ToolCallView]

	emptyTextSig *ui.Signal[string]
	emptyToolSig *ui.Signal[ToolCallView]
}

// UseChat creates a view-owned [Session], binds it to [ui.Current], and closes it on unmount.
func UseChat(transport Transport, opts SessionOptions, viewOpts ...ViewOption) *ChatView {
	win := ui.Current()
	if win == nil {
		panic("ai.UseChat: must be called inside an active MyGo UI view")
	}
	sess := NewSession(transport, opts)
	return bindChatView(win, sess, true, viewOpts...)
}

// UseSession attaches a reactive [ChatView] observer to an existing [Session] without
// closing the session on unmount, allowing background runs and pending approvals to
// survive tab or sidebar switches.
func UseSession(session *Session, viewOpts ...ViewOption) *ChatView {
	if session == nil {
		panic("ai.UseSession: nil *Session")
	}
	win := ui.Current()
	if win == nil {
		panic("ai.UseSession: must be called inside an active MyGo UI view")
	}
	return bindChatView(win, session, false, viewOpts...)
}

func bindChatView(win *ui.Context, sess *Session, owned bool, viewOpts ...ViewOption) *ChatView {
	var cfg viewConfig
	for _, opt := range viewOpts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if cfg.stateSig != nil {
		initial := cfg.stateSig.Peek()
		if len(initial.Messages) > 0 || len(initial.Approvals) > 0 || initial.Revision > 0 {
			sess.Hydrate(initial)
		}
	}

	var ctxClk *contextClock
	if cc, ok := sess.clock.(*contextClock); ok && cc.c == win {
		cc.syncUI()
		ctxClk = cc
	}

	// Capture initial state atomically under sess.mu so all signals initialize
	// directly with their current values (zero OwnedWrites during component mount).
	sess.mu.Lock()
	initStatus := sess.status
	initErr := sess.lastErr
	initUsage := sess.totalUsage.Add(sess.stepUsageSum).Add(sess.acc.usage)
	initHasActive := sess.acc.HasContent()
	initModel := sess.activeModel
	if initModel == "" {
		initModel = sess.model
	}
	initRefs := slices.Clone(sess.committedRefs)
	initApprovals := cloneApprovals(sess.pendingApprovals)
	initSlots, initTextVals, initToolVals, initSlotVers, initStreamText, initStreamReason := snapshotActiveLocked(&sess.acc)

	uiVer := sess.uiVer
	committedVer := sess.committedVer
	layoutVer := sess.acc.layoutVer
	turnSeq := sess.acc.turnSeq
	approvalsVer := sess.approvalsVer
	snapRev := sess.snapRev
	sess.mu.Unlock()

	preAlloc := max(4, len(initSlots))
	v := &ChatView{
		sess:                  sess,
		win:                   win,
		owned:                 owned,
		ctxClock:              ctxClk,
		stateSig:              cfg.stateSig,
		appliedUIVer:          uiVer,
		appliedCommittedVer:   committedVer,
		appliedLayoutVer:      layoutVer,
		appliedTurnSeq:        turnSeq,
		appliedApprovalsVer:   approvalsVer,
		appliedSnapRev:        snapRev,
		statusSig:             ui.NewSignal(initStatus),
		errSig:                ui.NewSignalFunc[error](initErr, sameError),
		usageSig:              ui.NewSignal(initUsage),
		hasActiveSig:          ui.NewSignal(initHasActive),
		activeModelSig:        ui.NewSignal(initModel),
		committedRefsSig:      ui.NewSignalFunc(initRefs, slices.Equal[[]MessageRef]),
		activeSlotsSig:        ui.NewSignalFunc(initSlots, slices.Equal[[]PartSlot]),
		streamingTextSig:      ui.NewSignal(initStreamText),
		streamingReasoningSig: ui.NewSignal(initStreamReason),
		approvalsSig:          ui.NewSignalFunc(initApprovals, approvalsEqual),
		slotVers:              initSlotVers,
		prevNSlots:            len(initSlots),
		textSlots:             make([]*ui.Signal[string], preAlloc),
		toolSlots:             make([]*ui.Signal[ToolCallView], preAlloc),
		emptyTextSig:          ui.NewSignal(""),
		emptyToolSig:          ui.NewSignalFunc(ToolCallView{}, ToolCallView.Equal),
	}
	for i := range preAlloc {
		var txt string
		var tl ToolCallView
		if i < len(initSlots) {
			txt = initTextVals[i]
			tl = initToolVals[i]
		}
		v.textSlots[i] = ui.NewSignal(txt)
		v.toolSlots[i] = ui.NewSignalFunc(tl, ToolCallView.Equal)
	}
	v.flushFn = v.flushPosted
	if ctxClk != nil {
		v.clockLoop = ui.OnFrame(func(f ui.Frame) bool {
			ctxClk.syncAt(f.Now)
			return v.sess.Status().Busy()
		})
		if !initStatus.Busy() {
			v.clockLoop.Stop()
		}
	}

	sess.attachObserver(v)

	if cfg.stateSig != nil {
		first := true
		ui.WatchFunc(cfg.stateSig.Get, func(next, _ Snapshot) {
			if first {
				first = false
				return
			}
			if v.disposed.Load() {
				return
			}
			if v.hasWrittenSnap && next.Revision == v.lastWrittenRev {
				return
			}
			if len(next.Messages) == 0 && len(next.Approvals) == 0 && next.Revision == 0 {
				return
			}
			if sess.Hydrate(next) {
				sess.mu.Lock()
				v.appliedSnapRev = sess.snapRev
				sess.mu.Unlock()
				v.flush()
			}
		}, Snapshot.Equal)
	}

	ui.OnCleanup(func() {
		v.disposed.Store(true)
		sess.detachObserver(v)
		if owned {
			sess.Close()
		}
	})

	return v
}

func sameError(a, b error) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Error() == b.Error()
}

func approvalsEqual(a, b []ApprovalRequest) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Equal(b[i]) {
			return false
		}
	}
	return true
}

func cloneApprovals(in []ApprovalRequest) []ApprovalRequest {
	if len(in) == 0 {
		return nil
	}
	out := make([]ApprovalRequest, len(in))
	for i := range in {
		out[i] = in[i].Clone()
	}
	return out
}

func snapshotActiveLocked(acc *Accumulator) (
	slots []PartSlot,
	texts []string,
	tools []ToolCallView,
	vers []uint64,
	streamText string,
	streamReasoning string,
) {
	n := len(acc.slots)
	if n == 0 {
		return nil, nil, nil, nil, "", ""
	}
	slots = make([]PartSlot, n)
	texts = make([]string, n)
	tools = make([]ToolCallView, n)
	vers = make([]uint64, n)

	var textCount, reasonCount int
	var firstText, firstReason string
	for i := range acc.slots {
		s := &acc.slots[i]
		slots[i] = PartSlot{Turn: acc.turnSeq, Index: i, Kind: s.kind, ID: s.slotID}
		vers[i] = s.ver
		switch s.kind {
		case PartText:
			str := string(s.buf)
			texts[i] = str
			if textCount == 0 {
				firstText = str
			}
			textCount++
		case PartReasoning:
			str := string(s.buf)
			texts[i] = str
			if reasonCount == 0 {
				firstReason = str
			}
			reasonCount++
		case PartData, PartSource:
			texts[i] = string(s.buf)
		case PartToolCall, PartToolResult:
			tools[i] = ToolCallView{
				CallID:   s.partID,
				ToolName: s.toolName,
				RawArgs:  string(s.buf),
				Output:   slices.Clone(json.RawMessage(s.raw)),
				ErrText:  s.errText,
				State:    s.toolState,
				Outcome:  s.outcome,
				Duration: s.duration,
			}
		}
	}
	if textCount == 1 {
		streamText = firstText
	} else if textCount > 1 {
		var b strings.Builder
		for i := range acc.slots {
			if acc.slots[i].kind == PartText {
				b.WriteString(texts[i])
			}
		}
		streamText = b.String()
	}
	if reasonCount == 1 {
		streamReasoning = firstReason
	} else if reasonCount > 1 {
		var b strings.Builder
		for i := range acc.slots {
			if acc.slots[i].kind == PartReasoning {
				b.WriteString(texts[i])
			}
		}
		streamReasoning = b.String()
	}
	return slots, texts, tools, vers, streamText, streamReasoning
}

func (v *ChatView) scheduleFlush() {
	if v.disposed.Load() {
		return
	}
	if !v.flushScheduled.CompareAndSwap(false, true) {
		return
	}
	v.win.Post(v.flushFn)
}

func (v *ChatView) flushPosted() {
	if !v.flushScheduled.Swap(false) || v.disposed.Load() {
		return
	}
	v.flush()
}

type slotDirtyPatch struct {
	index  int
	kind   PartKind
	ver    uint64
	text   string
	tool   ToolCallView
	isTool bool
}

func (v *ChatView) syncClockUI() {
	if v.ctxClock != nil && !v.disposed.Load() {
		v.ctxClock.syncUI()
	}
}

func (v *ChatView) flush() {
	if v.disposed.Load() {
		return
	}
	v.syncClockUI()
	s := v.sess
	s.mu.Lock()
	if s.uiVer == v.appliedUIVer {
		busy := s.status.Busy()
		s.mu.Unlock()
		if v.clockLoop != nil {
			if busy {
				v.clockLoop.Start()
			} else {
				v.clockLoop.Stop()
			}
		}
		return
	}

	uiVer := s.uiVer
	status := s.status
	lastErr := s.lastErr
	usage := s.totalUsage.Add(s.stepUsageSum).Add(s.acc.usage)
	hasActive := s.acc.HasContent()
	model := s.activeModel
	if model == "" {
		model = s.model
	}

	committedChanged := s.committedVer != v.appliedCommittedVer
	committedVer := s.committedVer
	var nextRefs []MessageRef
	if committedChanged {
		nextRefs = slices.Clone(s.committedRefs)
	}

	approvalsChanged := s.approvalsVer != v.appliedApprovalsVer
	approvalsVer := s.approvalsVer
	var nextApprovals []ApprovalRequest
	if approvalsChanged {
		nextApprovals = cloneApprovals(s.pendingApprovals)
	}

	snapChanged := v.stateSig != nil && s.snapRev != v.appliedSnapRev
	snapRev := s.snapRev
	var nextSnap Snapshot
	if snapChanged {
		nextSnap = s.snapshotLocked()
	}

	turnChanged := s.acc.turnSeq != v.appliedTurnSeq
	layoutChanged := turnChanged || s.acc.layoutVer != v.appliedLayoutVer
	turnSeq := s.acc.turnSeq
	layoutVer := s.acc.layoutVer
	nSlots := len(s.acc.slots)

	var nextSlots []PartSlot
	if layoutChanged && nSlots > 0 {
		nextSlots = make([]PartSlot, nSlots)
		for i := range nSlots {
			nextSlots[i] = PartSlot{Turn: turnSeq, Index: i, Kind: s.acc.slots[i].kind, ID: s.acc.slots[i].slotID}
		}
	}

	var patchBuf [4]slotDirtyPatch
	patches := patchBuf[:0]
	var textDirty, reasonDirty bool
	for i := range nSlots {
		slot := &s.acc.slots[i]
		prevVer := uint64(0)
		if !turnChanged && i < len(v.slotVers) {
			prevVer = v.slotVers[i]
		}
		if slot.ver == prevVer {
			continue
		}
		p := slotDirtyPatch{index: i, kind: slot.kind, ver: slot.ver}
		switch slot.kind {
		case PartText:
			p.text = string(slot.buf)
			textDirty = true
		case PartReasoning:
			p.text = string(slot.buf)
			reasonDirty = true
		case PartData, PartSource:
			p.text = string(slot.buf)
		case PartToolCall, PartToolResult:
			p.isTool = true
			p.tool = ToolCallView{
				CallID:   slot.partID,
				ToolName: slot.toolName,
				RawArgs:  string(slot.buf),
				Output:   slices.Clone(json.RawMessage(slot.raw)),
				ErrText:  slot.errText,
				State:    slot.toolState,
				Outcome:  slot.outcome,
				Duration: slot.duration,
			}
		}
		patches = append(patches, p)
	}

	// Compute multi-segment concatenated StreamingText / StreamingReasoning only when >1 text/reasoning slot exists.
	var multiStreamText, multiStreamReason string
	var textSlotCount, reasonSlotCount int
	for i := range nSlots {
		switch s.acc.slots[i].kind {
		case PartText:
			textSlotCount++
		case PartReasoning:
			reasonSlotCount++
		}
	}
	if (textDirty || turnChanged) && textSlotCount > 1 {
		var b strings.Builder
		for i := range nSlots {
			if s.acc.slots[i].kind == PartText {
				b.Write(s.acc.slots[i].buf)
			}
		}
		multiStreamText = b.String()
	}
	if (reasonDirty || turnChanged) && reasonSlotCount > 1 {
		var b strings.Builder
		for i := range nSlots {
			if s.acc.slots[i].kind == PartReasoning {
				b.Write(s.acc.slots[i].buf)
			}
		}
		multiStreamReason = b.String()
	}
	s.mu.Unlock()

	v.appliedUIVer = uiVer
	v.appliedCommittedVer = committedVer
	v.appliedApprovalsVer = approvalsVer
	v.appliedTurnSeq = turnSeq
	v.appliedLayoutVer = layoutVer

	if turnChanged {
		v.slotVers = v.slotVers[:0]
	}
	for len(v.slotVers) < nSlots {
		v.slotVers = append(v.slotVers, 0)
	}
	for len(v.textSlots) < nSlots {
		v.textSlots = append(v.textSlots, ui.NewSignal(""))
	}
	for len(v.toolSlots) < nSlots {
		v.toolSlots = append(v.toolSlots, ui.NewSignalFunc(ToolCallView{}, ToolCallView.Equal))
	}
	if turnChanged {
		clearLimit := max(nSlots, v.prevNSlots)
		for i := range min(clearLimit, len(v.textSlots)) {
			v.textSlots[i].Set("")
			v.toolSlots[i].Set(ToolCallView{})
		}
	} else if nSlots < v.prevNSlots {
		for i := nSlots; i < min(v.prevNSlots, len(v.textSlots)); i++ {
			v.textSlots[i].Set("")
			v.toolSlots[i].Set(ToolCallView{})
		}
	}
	v.prevNSlots = nSlots

	var singleText, singleReason string
	for _, p := range patches {
		v.slotVers[p.index] = p.ver
		if p.isTool {
			v.toolSlots[p.index].Set(p.tool)
		} else {
			v.textSlots[p.index].Set(p.text)
			if p.kind == PartText {
				singleText = p.text
			} else if p.kind == PartReasoning {
				singleReason = p.text
			}
		}
	}

	if nSlots == 0 {
		v.streamingTextSig.Set("")
		v.streamingReasoningSig.Set("")
	} else {
		if textDirty || turnChanged {
			switch textSlotCount {
			case 0:
				v.streamingTextSig.Set("")
			case 1:
				v.streamingTextSig.Set(singleText)
			default:
				v.streamingTextSig.Set(multiStreamText)
			}
		}
		if reasonDirty || turnChanged {
			switch reasonSlotCount {
			case 0:
				v.streamingReasoningSig.Set("")
			case 1:
				v.streamingReasoningSig.Set(singleReason)
			default:
				v.streamingReasoningSig.Set(multiStreamReason)
			}
		}
	}

	if layoutChanged {
		v.activeSlotsSig.Set(nextSlots)
	}
	v.hasActiveSig.Set(hasActive)
	v.activeModelSig.Set(model)
	v.usageSig.Set(usage)
	v.errSig.Set(lastErr)
	v.statusSig.Set(status)
	if v.clockLoop != nil {
		if status.Busy() {
			v.clockLoop.Start()
		} else {
			v.clockLoop.Stop()
		}
	}

	if committedChanged {
		v.committedRefsSig.Set(nextRefs)
	}
	if approvalsChanged {
		v.approvalsSig.Set(nextApprovals)
	}
	if snapChanged && v.stateSig != nil {
		v.appliedSnapRev = snapRev
		v.lastWrittenRev = nextSnap.Revision
		v.hasWrittenSnap = true
		v.stateSig.Set(nextSnap)
	}
}

// Session returns the underlying [Session].
func (v *ChatView) Session() *Session { return v.sess }

// Status returns the current [ChatStatus] reactively.
func (v *ChatView) Status() ChatStatus { return v.statusSig.Get() }

// PeekStatus returns the current [ChatStatus] without subscribing.
func (v *ChatView) PeekStatus() ChatStatus { return v.statusSig.Peek() }

// StatusReader returns the reactive [ui.Reader] for [ChatStatus].
func (v *ChatView) StatusReader() ui.Reader[ChatStatus] { return v.statusSig }

// Err returns the terminal error reactively.
func (v *ChatView) Err() error { return v.errSig.Get() }

// Usage returns cumulative token usage reactively.
func (v *ChatView) Usage() Usage { return v.usageSig.Get() }

// UsageReader returns the reactive [ui.Reader] for [Usage].
func (v *ChatView) UsageReader() ui.Reader[Usage] { return v.usageSig }

// CommittedRefs returns a reactive reader of comparable [MessageRef] handles.
// It emits zero updates while assistant tokens stream in the active lane.
func (v *ChatView) CommittedRefs() ui.Reader[[]MessageRef] { return v.committedRefsSig }

// Committed returns a copy of all settled messages, subscribing to committed history updates.
func (v *ChatView) Committed() []Message {
	_ = v.committedRefsSig.Get()
	return v.sess.Committed()
}

// Message looks up a committed [Message] by ID.
func (v *ChatView) Message(id string) (Message, bool) {
	return v.sess.Message(id)
}

// HasActive reports reactively whether an in-flight or approval-paused assistant turn has content.
func (v *ChatView) HasActive() bool { return v.hasActiveSig.Get() }

// ActiveModel returns the model identifier for the active or configured turn reactively.
func (v *ChatView) ActiveModel() string { return v.activeModelSig.Get() }

// ActiveSlots returns comparable [PartSlot] descriptors for the active assistant turn.
// It updates only when a new part starts or the turn resets, never on token deltas.
func (v *ChatView) ActiveSlots() ui.Reader[[]PartSlot] { return v.activeSlotsSig }

// SlotText returns the fine-grained 120fps string reader for active slot index.
func (v *ChatView) SlotText(index int) ui.Reader[string] {
	if index < 0 {
		return v.emptyTextSig
	}
	if index < len(v.textSlots) {
		return v.textSlots[index]
	}
	return &deferredTextReader{v: v, index: index}
}

// SlotTool returns the fine-grained reactive [ToolCallView] reader for active slot index.
func (v *ChatView) SlotTool(index int) ui.Reader[ToolCallView] {
	if index < 0 {
		return v.emptyToolSig
	}
	if index < len(v.toolSlots) {
		return v.toolSlots[index]
	}
	return &deferredToolReader{v: v, index: index}
}

type deferredTextReader struct {
	v     *ChatView
	index int
}

func (r *deferredTextReader) Get() string {
	if r.index < len(r.v.textSlots) {
		return r.v.textSlots[r.index].Get()
	}
	_ = r.v.activeSlotsSig.Get()
	if r.index < len(r.v.textSlots) {
		return r.v.textSlots[r.index].Get()
	}
	return ""
}

func (r *deferredTextReader) Peek() string {
	if r.index < len(r.v.textSlots) {
		return r.v.textSlots[r.index].Peek()
	}
	return ""
}

type deferredToolReader struct {
	v     *ChatView
	index int
}

func (r *deferredToolReader) Get() ToolCallView {
	if r.index < len(r.v.toolSlots) {
		return r.v.toolSlots[r.index].Get()
	}
	_ = r.v.activeSlotsSig.Get()
	if r.index < len(r.v.toolSlots) {
		return r.v.toolSlots[r.index].Get()
	}
	return ToolCallView{}
}

func (r *deferredToolReader) Peek() ToolCallView {
	if r.index < len(r.v.toolSlots) {
		return r.v.toolSlots[r.index].Peek()
	}
	return ToolCallView{}
}

// StreamingText returns a convenience reader holding the active turn's concatenated text.
func (v *ChatView) StreamingText() ui.Reader[string] { return v.streamingTextSig }

// StreamingReasoning returns a convenience reader holding the active turn's concatenated reasoning trace.
func (v *ChatView) StreamingReasoning() ui.Reader[string] { return v.streamingReasoningSig }

// PendingApprovals returns a reactive reader of tool calls awaiting human approval.
func (v *ChatView) PendingApprovals() ui.Reader[[]ApprovalRequest] { return v.approvalsSig }

// Send dispatches a user text message and immediately flushes local UI signals.
func (v *ChatView) Send(text string) error {
	v.syncClockUI()
	err := v.sess.Send(text)
	v.flush()
	return err
}

// SendParts dispatches a multi-part user message and immediately flushes local UI signals.
func (v *ChatView) SendParts(parts ...Part) error {
	v.syncClockUI()
	err := v.sess.SendParts(parts...)
	v.flush()
	return err
}

// Stop aborts the active run and immediately flushes local UI signals.
func (v *ChatView) Stop() {
	v.syncClockUI()
	v.sess.Stop()
	v.flush()
}

// Reload regenerates the last assistant turn and immediately flushes local UI signals.
func (v *ChatView) Reload() error {
	v.syncClockUI()
	err := v.sess.Reload()
	v.flush()
	return err
}

// EditText edits a committed user message, truncates later turns, and starts regeneration.
func (v *ChatView) EditText(userMsgID, newText string) error {
	v.syncClockUI()
	err := v.sess.EditText(userMsgID, newText)
	v.flush()
	return err
}

// Edit replaces a committed user message's parts, truncates later turns, and starts regeneration.
func (v *ChatView) Edit(userMsgID string, newParts ...Part) error {
	v.syncClockUI()
	err := v.sess.Edit(userMsgID, newParts...)
	v.flush()
	return err
}

// Clear wipes the session transcript and immediately flushes local UI signals.
func (v *ChatView) Clear() {
	v.syncClockUI()
	v.sess.Clear()
	v.flush()
}

// ApproveTool approves callID and flushes local UI signals.
func (v *ChatView) ApproveTool(callID string) error {
	v.syncClockUI()
	err := v.sess.ApproveTool(callID)
	v.flush()
	return err
}

// ApproveToolWithArgs approves callID with edited JSON arguments and flushes local UI signals.
func (v *ChatView) ApproveToolWithArgs(callID string, editedArgs json.RawMessage) error {
	v.syncClockUI()
	err := v.sess.ApproveToolWithArgs(callID, editedArgs)
	v.flush()
	return err
}

// DenyTool denies callID with reason and flushes local UI signals.
func (v *ChatView) DenyTool(callID, reason string) error {
	v.syncClockUI()
	err := v.sess.DenyTool(callID, reason)
	v.flush()
	return err
}

// StructuredPhase represents the decoding lifecycle of [UseStructured].
type StructuredPhase uint8

const (
	StructuredEmpty StructuredPhase = iota
	StructuredStreaming
	StructuredReady
	StructuredInvalid
)

func (p StructuredPhase) String() string {
	switch p {
	case StructuredEmpty:
		return "Empty"
	case StructuredStreaming:
		return "Streaming"
	case StructuredReady:
		return "Ready"
	case StructuredInvalid:
		return "Invalid"
	default:
		return "Unknown"
	}
}

// StructuredResult holds the reactive projection produced by [UseStructured].
type StructuredResult[T any] struct {
	Phase StructuredPhase
	Raw   string
	Value T
	Err   error
}

// StructuredOption configures [UseStructured].
type StructuredOption[T any] func(*structuredConfig[T])

type structuredConfig[T any] struct {
	decode func([]byte) (T, error)
}

// WithDecoder overrides the JSON decoder used by [UseStructured].
func WithDecoder[T any](fn func([]byte) (T, error)) StructuredOption[T] {
	return func(c *structuredConfig[T]) {
		c.decode = fn
	}
}

// UseStructured reactively decodes the active or latest committed [PartData]
// (falling back to assistant JSON text) into a typed T while keeping [Session] concrete.
func UseStructured[T any](v *ChatView, opts ...StructuredOption[T]) ui.Reader[StructuredResult[T]] {
	if v == nil {
		panic("ai.UseStructured: nil *ChatView")
	}
	cfg := structuredConfig[T]{
		decode: func(raw []byte) (T, error) {
			var out T
			err := json.Unmarshal(raw, &out)
			return out, err
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return ui.NewMemoFunc(func() StructuredResult[T] {
		st := v.Status()
		inFlight := st.CanStop()
		slots := v.ActiveSlots().Get()
		if len(slots) > 0 {
			raw := latestStructuredRawFromActive(v, slots)
			if inFlight {
				return StructuredResult[T]{Phase: StructuredStreaming, Raw: raw}
			}
			if strings.TrimSpace(raw) != "" {
				return decodeStructured[T](raw, cfg.decode)
			}
		}
		if inFlight {
			return StructuredResult[T]{Phase: StructuredStreaming, Raw: v.StreamingText().Get()}
		}

		refs := v.CommittedRefs().Get()
		for i := len(refs) - 1; i >= 0; i-- {
			if refs[i].Role != RoleAssistant {
				continue
			}
			msg, ok := v.Message(refs[i].ID)
			if !ok {
				continue
			}
			raw := latestStructuredRawFromMessage(msg)
			if strings.TrimSpace(raw) == "" {
				return StructuredResult[T]{Phase: StructuredEmpty}
			}
			return decodeStructured[T](raw, cfg.decode)
		}
		return StructuredResult[T]{Phase: StructuredEmpty}
	}, nil)
}

func latestStructuredRawFromActive(v *ChatView, slots []PartSlot) string {
	for i := len(slots) - 1; i >= 0; i-- {
		if slots[i].Kind == PartData {
			return v.SlotText(slots[i].Index).Get()
		}
	}
	return v.StreamingText().Get()
}

func latestStructuredRawFromMessage(msg Message) string {
	for i := len(msg.Parts) - 1; i >= 0; i-- {
		if msg.Parts[i].Kind == PartData {
			if len(msg.Parts[i].Output) > 0 {
				return string(bytes.TrimSpace(msg.Parts[i].Output))
			}
			return msg.Parts[i].Text
		}
	}
	return msg.Text()
}

func decodeStructured[T any](raw string, decode func([]byte) (T, error)) StructuredResult[T] {
	val, err := decode([]byte(raw))
	if err != nil {
		return StructuredResult[T]{Phase: StructuredInvalid, Raw: raw, Err: err}
	}
	return StructuredResult[T]{Phase: StructuredReady, Raw: raw, Value: val}
}
