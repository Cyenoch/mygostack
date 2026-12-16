// History oracles verifying Stack and Commands undo/redo timelines, MarkSaved
// merge-window barriers, WithLimit savepoint eviction locking IsDirty, ring
// head compaction, WithClone snapshot isolation, and nested Transaction /
// composite txCommand midway failure rollback against uncompacted slice models.
//
//	s.MarkSaved(); s.Push(v2, WithMergeKey("k")) // -> never overwrites saved entry within MergeWindow
//	// after WithLimit(3) evicts savedRev: s.Undo()..0 -> s.IsDirty() stays true until MarkSaved/Reset
//	c.Clear() // -> drops entries while preserving IsDirty() relative to active savepoint
//	c.Transaction("outer", ...) // -> inner/outer error or midway Undo/Redo error rolls back in reverse order
package history_test

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/history"
	"github.com/Cyenoch/mygostack/internal/oracle"
)

type histClock struct {
	cur time.Time
}

func newHistClock() *histClock {
	return &histClock{cur: time.Unix(1_700_000_000, 0).UTC()}
}

func (c *histClock) Now() time.Time          { return c.cur }
func (c *histClock) Advance(d time.Duration) { c.cur = c.cur.Add(d) }

var (
	errHistDo       = errors.New("hist: command do error")
	errInnerAbort   = errors.New("hist: inner tx abort")
	errOuterAbort   = errors.New("hist: outer tx abort")
	errRollbackUndo = errors.New("hist: rollback undo error")
	errMidwayUndo   = errors.New("hist: midway composite undo error")
	errMidwayDo     = errors.New("hist: midway composite redo error")
)

// =============================================================================
// L-HIST-1: Timeline, Savepoint Merge Barrier, Limit Eviction & Clone Isolation
// =============================================================================

const (
	htLimit         = 3
	htMergeWindowMs = 100
)

type htOpKind uint8

const (
	htStackPush htOpKind = iota
	htStackUpdate
	htStackUndo
	htStackRedo
	htStackJump
	htStackMarkSaved
	htStackReset
	htCmdExecute
	htCmdRecord
	htCmdUndo
	htCmdRedo
	htCmdMarkSaved
	htCmdClear
	htAdvanceClock
)

var htKindNames = [...]string{
	"htStackPush", "htStackUpdate", "htStackUndo", "htStackRedo",
	"htStackJump", "htStackMarkSaved", "htStackReset",
	"htCmdExecute", "htCmdRecord", "htCmdUndo", "htCmdRedo",
	"htCmdMarkSaved", "htCmdClear", "htAdvanceClock",
}

var (
	htLabels    = [...]string{"", "type", "fmt", "paste"}
	htMergeKeys = [...]string{"", "kA", "kB"}
	htClockStep = [...]int{-20, 0, 40, 99, 100, 150}
)

type htOp struct {
	Kind        htOpKind
	Vals        []int
	Label       string
	MergeKey    string
	JumpIdx     int
	DeltaMs     int
	FailDo      bool
	RejectMerge bool
	NilArg      bool
}

type htObs struct {
	StackRet             bool
	StackReentrantDenied bool
	StackSignalsOK       bool
	StackState           []int
	StackMeta            history.Meta

	CmdErr             string
	CmdReentrantDenied bool
	CmdSignalsOK       bool
	CmdState           []int
	CmdMeta            history.Meta
}

func eqHTObs(a, b htObs) bool {
	return a.StackRet == b.StackRet &&
		a.StackReentrantDenied == b.StackReentrantDenied &&
		a.StackSignalsOK == b.StackSignalsOK &&
		slices.Equal(a.StackState, b.StackState) &&
		a.StackMeta == b.StackMeta &&
		a.CmdErr == b.CmdErr &&
		a.CmdReentrantDenied == b.CmdReentrantDenied &&
		a.CmdSignalsOK == b.CmdSignalsOK &&
		slices.Equal(a.CmdState, b.CmdState) &&
		a.CmdMeta == b.CmdMeta
}

func formatIntSliceLiteral(xs []int) string {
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

func formatHTOp(op htOp) string {
	kind := "htOpKind(0)"
	if int(op.Kind) < len(htKindNames) {
		kind = htKindNames[op.Kind]
	}
	return fmt.Sprintf("htOp{Kind: %s, Vals: %s, Label: %q, MergeKey: %q, JumpIdx: %d, DeltaMs: %d, FailDo: %v, RejectMerge: %v, NilArg: %v}",
		kind, formatIntSliceLiteral(op.Vals), op.Label, op.MergeKey, op.JumpIdx, op.DeltaMs, op.FailDo, op.RejectMerge, op.NilArg)
}

func formatHTObs(o htObs) string {
	return fmt.Sprintf("stack{ret=%v reent=%v sig=%v st=%v meta=%+v} cmd{err=%q reent=%v sig=%v st=%v meta=%+v}",
		o.StackRet, o.StackReentrantDenied, o.StackSignalsOK, o.StackState, o.StackMeta,
		o.CmdErr, o.CmdReentrantDenied, o.CmdSignalsOK, o.CmdState, o.CmdMeta)
}

func decodeHTVals(b *oracle.ByteStream) []int {
	n := b.IntRange(0, 3)
	out := make([]int, n)
	for i := range n {
		out[i] = b.IntRange(0, 6)
	}
	return out
}

func decodeHTOps(b *oracle.ByteStream) []htOp {
	n := b.Len(6, 30)
	ops := make([]htOp, n)
	for i := range n {
		kind := htOpKind(b.Byte() % byte(len(htKindNames)))
		ops[i] = htOp{
			Kind:        kind,
			Vals:        decodeHTVals(b),
			Label:       htLabels[int(b.Byte())%len(htLabels)],
			MergeKey:    htMergeKeys[int(b.Byte())%len(htMergeKeys)],
			JumpIdx:     b.IntRange(-1, 5),
			DeltaMs:     htClockStep[int(b.Byte())%len(htClockStep)],
			FailDo:      b.Byte()%6 == 0,
			RejectMerge: b.Byte()%5 == 0,
			NilArg:      b.Byte()%8 == 0,
		}
	}
	return ops
}

func shrinkHTOp(op htOp) []htOp {
	var out []htOp
	if op.Label != "" {
		c := op
		c.Label = ""
		out = append(out, c)
	}
	if op.MergeKey != "" {
		c := op
		c.MergeKey = ""
		out = append(out, c)
	}
	if len(op.Vals) > 1 {
		c := op
		c.Vals = slices.Clone(op.Vals[:1])
		out = append(out, c)
	}
	if op.FailDo {
		c := op
		c.FailDo = false
		out = append(out, c)
	}
	if op.RejectMerge {
		c := op
		c.RejectMerge = false
		out = append(out, c)
	}
	if op.NilArg {
		c := op
		c.NilArg = false
		out = append(out, c)
	}
	return out
}

// Naive uncompacted reference model for Stack and Commands (zero ring/head pointers, zero rev counters).
type refStackSnap struct {
	state    []int
	label    string
	mergeKey string
	at       time.Time
	saved    bool
}

type refCmdSnap struct {
	prev        []int
	next        []int
	label       string
	mergeKey    string
	rejectMerge bool
	at          time.Time
	saved       bool
}

type refHTModel struct {
	now time.Time

	sEntries   []refStackSnap
	sCursor    int
	sMergeOpen bool

	cReg       []int
	cEntries   []refCmdSnap
	cCursor    int
	cBaseSaved bool
	cMergeOpen bool
}

func initRefHT() refHTModel {
	t0 := time.Unix(1_700_000_000, 0).UTC()
	return refHTModel{
		now: t0,
		sEntries: []refStackSnap{
			{state: []int{0}, saved: true},
		},
		cReg:       []int{0},
		cBaseSaved: true,
	}
}

func (m refHTModel) clone() refHTModel {
	se := make([]refStackSnap, len(m.sEntries))
	for i, e := range m.sEntries {
		e.state = slices.Clone(e.state)
		se[i] = e
	}
	ce := make([]refCmdSnap, len(m.cEntries))
	for i, e := range m.cEntries {
		e.prev = slices.Clone(e.prev)
		e.next = slices.Clone(e.next)
		ce[i] = e
	}
	m.sEntries = se
	m.cEntries = ce
	m.cReg = slices.Clone(m.cReg)
	return m
}

func (m refHTModel) stackMeta() history.Meta {
	n := len(m.sEntries)
	var undoLbl, redoLbl string
	if m.sCursor > 0 {
		undoLbl = m.sEntries[m.sCursor].label
	}
	if m.sCursor < n-1 {
		redoLbl = m.sEntries[m.sCursor+1].label
	}
	return history.Meta{
		CanUndo:   m.sCursor > 0,
		CanRedo:   m.sCursor < n-1,
		Dirty:     !m.sEntries[m.sCursor].saved,
		UndoLabel: undoLbl,
		RedoLabel: redoLbl,
		Len:       n - 1,
		Index:     m.sCursor,
	}
}

func (m refHTModel) cmdMeta() history.Meta {
	n := len(m.cEntries)
	var undoLbl, redoLbl string
	if m.cCursor > 0 {
		undoLbl = m.cEntries[m.cCursor-1].label
	}
	if m.cCursor < n {
		redoLbl = m.cEntries[m.cCursor].label
	}
	clean := (m.cCursor == 0 && m.cBaseSaved) || (m.cCursor > 0 && m.cEntries[m.cCursor-1].saved)
	return history.Meta{
		CanUndo:   m.cCursor > 0,
		CanRedo:   m.cCursor < n,
		Dirty:     !clean,
		UndoLabel: undoLbl,
		RedoLabel: redoLbl,
		Len:       n,
		Index:     m.cCursor,
	}
}

func withinRefWindow(prevAt, now time.Time) bool {
	if now.Before(prevAt) {
		return false
	}
	return now.Sub(prevAt) < htMergeWindowMs*time.Millisecond
}

func (m *refHTModel) commitStack(next []int, label, mergeKey string) bool {
	cur := m.sEntries[m.sCursor].state
	if slices.Equal(cur, next) {
		return false
	}
	var stamp time.Time
	if mergeKey != "" {
		stamp = m.now
		if m.sCursor > 0 && m.sMergeOpen {
			top := &m.sEntries[m.sCursor]
			if !top.saved && top.mergeKey == mergeKey && withinRefWindow(top.at, stamp) {
				top.state = slices.Clone(next)
				if label != "" {
					top.label = label
				}
				top.at = stamp
				m.sMergeOpen = true
				return true
			}
		}
	}
	m.sEntries = slices.Clone(m.sEntries[:m.sCursor+1])
	m.sEntries = append(m.sEntries, refStackSnap{
		state:    slices.Clone(next),
		label:    label,
		mergeKey: mergeKey,
		at:       stamp,
		saved:    false,
	})
	if len(m.sEntries)-1 > htLimit {
		drop := (len(m.sEntries) - 1) - htLimit
		m.sEntries = slices.Clone(m.sEntries[drop:])
		m.sEntries[0].label = ""
		m.sEntries[0].mergeKey = ""
	}
	m.sCursor = len(m.sEntries) - 1
	m.sMergeOpen = mergeKey != ""
	return true
}

func (m *refHTModel) commitCmd(prev, next []int, label, mergeKey string, rejectMerge bool) {
	var stamp time.Time
	if mergeKey != "" {
		stamp = m.now
		if m.cCursor > 0 && m.cMergeOpen {
			top := &m.cEntries[m.cCursor-1]
			if !top.saved && top.mergeKey == mergeKey && withinRefWindow(top.at, stamp) && !top.rejectMerge && !rejectMerge {
				top.next = slices.Clone(next)
				if label != "" {
					top.label = label
				}
				top.at = stamp
				m.cMergeOpen = true
				return
			}
		}
	}
	m.cEntries = slices.Clone(m.cEntries[:m.cCursor])
	m.cEntries = append(m.cEntries, refCmdSnap{
		prev:        slices.Clone(prev),
		next:        slices.Clone(next),
		label:       label,
		mergeKey:    mergeKey,
		rejectMerge: rejectMerge,
		at:          stamp,
		saved:       false,
	})
	if len(m.cEntries) > htLimit {
		drop := len(m.cEntries) - htLimit
		m.cBaseSaved = m.cEntries[drop-1].saved
		m.cEntries = slices.Clone(m.cEntries[drop:])
	}
	m.cCursor = len(m.cEntries)
	m.cMergeOpen = mergeKey != ""
}

func stepRefHT(st refHTModel, op htOp) (refHTModel, htObs) {
	m := st.clone()
	stackRet := false
	stackReent := true
	cmdErr := ""
	cmdReent := true

	switch op.Kind {
	case htStackPush:
		stackRet = m.commitStack(op.Vals, op.Label, op.MergeKey)
	case htStackUpdate:
		if !op.NilArg {
			stackRet = m.commitStack(op.Vals, op.Label, op.MergeKey)
		}
	case htStackUndo:
		if m.sCursor > 0 {
			m.sCursor--
			m.sMergeOpen = false
			stackRet = true
		}
	case htStackRedo:
		if m.sCursor < len(m.sEntries)-1 {
			m.sCursor++
			m.sMergeOpen = false
			stackRet = true
		}
	case htStackJump:
		if op.JumpIdx >= 0 && op.JumpIdx < len(m.sEntries) && op.JumpIdx != m.sCursor {
			m.sCursor = op.JumpIdx
			m.sMergeOpen = false
			stackRet = true
		}
	case htStackMarkSaved:
		for i := range m.sEntries {
			m.sEntries[i].saved = (i == m.sCursor)
		}
		m.sMergeOpen = false
	case htStackReset:
		m.sEntries = []refStackSnap{{state: slices.Clone(op.Vals), saved: true}}
		m.sCursor = 0
		m.sMergeOpen = false
	case htCmdExecute:
		if op.NilArg {
			cmdErr = "nil-cmd"
		} else if op.FailDo {
			cmdErr = "do-err"
		} else {
			prev := slices.Clone(m.cReg)
			m.cReg = slices.Clone(op.Vals)
			m.commitCmd(prev, m.cReg, op.Label, op.MergeKey, op.RejectMerge)
		}
	case htCmdRecord:
		if op.NilArg {
			cmdErr = "nil-cmd"
		} else {
			prev := slices.Clone(m.cReg)
			m.cReg = slices.Clone(op.Vals)
			m.commitCmd(prev, m.cReg, op.Label, op.MergeKey, op.RejectMerge)
		}
	case htCmdUndo:
		if m.cCursor > 0 {
			m.cCursor--
			m.cReg = slices.Clone(m.cEntries[m.cCursor].prev)
			m.cMergeOpen = false
		}
	case htCmdRedo:
		if m.cCursor < len(m.cEntries) {
			m.cReg = slices.Clone(m.cEntries[m.cCursor].next)
			m.cCursor++
			m.cMergeOpen = false
		}
	case htCmdMarkSaved:
		m.cBaseSaved = (m.cCursor == 0)
		for i := range m.cEntries {
			m.cEntries[i].saved = (m.cCursor == i+1)
		}
		m.cMergeOpen = false
	case htCmdClear:
		wasClean := (m.cCursor == 0 && m.cBaseSaved) || (m.cCursor > 0 && m.cEntries[m.cCursor-1].saved)
		m.cEntries = nil
		m.cCursor = 0
		m.cBaseSaved = wasClean
		m.cMergeOpen = false
	case htAdvanceClock:
		m.now = m.now.Add(time.Duration(op.DeltaMs) * time.Millisecond)
	}

	obs := htObs{
		StackRet:             stackRet,
		StackReentrantDenied: stackReent,
		StackSignalsOK:       true,
		StackState:           slices.Clone(m.sEntries[m.sCursor].state),
		StackMeta:            m.stackMeta(),
		CmdErr:               cmdErr,
		CmdReentrantDenied:   cmdReent,
		CmdSignalsOK:         true,
		CmdState:             slices.Clone(m.cReg),
		CmdMeta:              m.cmdMeta(),
	}
	return m, obs
}

type histMergeCmd struct {
	reg         *[]int
	prev        []int
	next        []int
	label       string
	mergeKey    string
	failDo      bool
	rejectMerge bool
	onDoCheck   func()
}

func (m *histMergeCmd) Label() string    { return m.label }
func (m *histMergeCmd) MergeKey() string { return m.mergeKey }

func (m *histMergeCmd) Do() error {
	if m.onDoCheck != nil {
		m.onDoCheck()
	}
	if m.failDo {
		return errHistDo
	}
	*m.reg = slices.Clone(m.next)
	return nil
}

func (m *histMergeCmd) Undo() error {
	*m.reg = slices.Clone(m.prev)
	return nil
}

func (m *histMergeCmd) Merge(next history.Command) bool {
	nm, ok := next.(*histMergeCmd)
	if !ok || m.rejectMerge || nm.rejectMerge {
		return false
	}
	m.next = slices.Clone(nm.next)
	if nm.label != "" {
		m.label = nm.label
	}
	return true
}

func buildPushOpts(label, mergeKey string) []history.PushOption {
	var opts []history.PushOption
	if label != "" {
		opts = append(opts, history.WithLabel(label))
	}
	if mergeKey != "" {
		opts = append(opts, history.WithMergeKey(mergeKey))
	}
	return opts
}

func classifyHistErr(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, history.ErrNilCommand):
		return "nil-cmd"
	case errors.Is(err, history.ErrReentrant):
		return "reentrant"
	case errors.Is(err, errHistDo):
		return "do-err"
	default:
		return err.Error()
	}
}

func driveHistoryTimeline(_ *oracle.Env, ops []htOp, observe func(int, string, htObs), allowMergeAcrossSaveMutant bool) {
	clk := newHistClock()
	initBuf := []int{0}
	s := history.WithClone[[]int](slices.Clone).WithEqual(slices.Equal).NewStack(
		initBuf,
		history.WithLimit(htLimit),
		history.WithMergeWindow(htMergeWindowMs*time.Millisecond),
		history.WithClock(clk),
	)
	// Mutate caller's initial slice buffer immediately to prove NewStack cloned it.
	initBuf[0] = 999

	cmdReg := []int{0}
	c := history.NewCommands(
		history.WithLimit(htLimit),
		history.WithMergeWindow(htMergeWindowMs*time.Millisecond),
		history.WithClock(clk),
	)

	stackJustSaved := false
	for step, op := range ops {
		stackRet := false
		stackReentDenied := true
		cmdErr := ""
		cmdReentDenied := true

		switch op.Kind {
		case htStackPush:
			buf := slices.Clone(op.Vals)
			if allowMergeAcrossSaveMutant && stackJustSaved && op.MergeKey != "" && s.CanUndo() && !slices.Equal(s.Peek(), buf) {
				// Mutant: simulate overwriting the saved top entry across MarkSaved() boundary.
				s.Undo()
			}
			stackRet = s.Push(buf, buildPushOpts(op.Label, op.MergeKey)...)
			if len(buf) > 0 {
				buf[0] ^= 0x5555
			}
			stackJustSaved = false
		case htStackUpdate:
			if op.NilArg {
				stackRet = s.Update(nil, buildPushOpts(op.Label, op.MergeKey)...)
			} else {
				stackRet = s.Update(func(cur []int) []int {
					if len(cur) > 0 {
						cur[0] ^= 0x3333
					}
					if s.Push([]int{77}) {
						stackReentDenied = false
					}
					return slices.Clone(op.Vals)
				}, buildPushOpts(op.Label, op.MergeKey)...)
			}
			stackJustSaved = false
		case htStackUndo:
			stackRet = s.Undo()
			stackJustSaved = false
		case htStackRedo:
			stackRet = s.Redo()
			stackJustSaved = false
		case htStackJump:
			stackRet = s.Jump(op.JumpIdx)
			stackJustSaved = false
		case htStackMarkSaved:
			s.MarkSaved()
			stackJustSaved = true
		case htStackReset:
			buf := slices.Clone(op.Vals)
			s.Reset(buf)
			if len(buf) > 0 {
				buf[0] ^= 0x4444
			}
			stackJustSaved = false
		case htCmdExecute:
			if op.NilArg {
				cmdErr = classifyHistErr(c.Execute(nil))
			} else {
				prev := slices.Clone(cmdReg)
				next := slices.Clone(op.Vals)
				checkReent := func() {
					rErr := c.Execute(history.FuncCommand("reent", nil, nil))
					if !errors.Is(rErr, history.ErrReentrant) {
						cmdReentDenied = false
					}
				}
				var cmd history.Command
				if op.MergeKey == "" {
					failDo := op.FailDo
					lbl := op.Label
					cmd = history.FuncCommand(lbl, func() error {
						checkReent()
						if failDo {
							return errHistDo
						}
						cmdReg = slices.Clone(next)
						return nil
					}, func() error {
						cmdReg = slices.Clone(prev)
						return nil
					})
				} else {
					cmd = &histMergeCmd{
						reg:         &cmdReg,
						prev:        prev,
						next:        next,
						label:       op.Label,
						mergeKey:    op.MergeKey,
						failDo:      op.FailDo,
						rejectMerge: op.RejectMerge,
						onDoCheck:   checkReent,
					}
				}
				cmdErr = classifyHistErr(c.Execute(cmd))
			}
		case htCmdRecord:
			if op.NilArg {
				cmdErr = classifyHistErr(c.Record(nil))
			} else {
				prev := slices.Clone(cmdReg)
				next := slices.Clone(op.Vals)
				cmdReg = slices.Clone(next)
				var cmd history.Command
				if op.MergeKey == "" {
					lbl := op.Label
					cmd = history.FuncCommand(lbl, func() error {
						cmdReg = slices.Clone(next)
						return nil
					}, func() error {
						cmdReg = slices.Clone(prev)
						return nil
					})
				} else {
					cmd = &histMergeCmd{
						reg:         &cmdReg,
						prev:        prev,
						next:        next,
						label:       op.Label,
						mergeKey:    op.MergeKey,
						rejectMerge: op.RejectMerge,
					}
				}
				cmdErr = classifyHistErr(c.Record(cmd))
			}
		case htCmdUndo:
			cmdErr = classifyHistErr(c.Undo())
		case htCmdRedo:
			cmdErr = classifyHistErr(c.Redo())
		case htCmdMarkSaved:
			c.MarkSaved()
		case htCmdClear:
			c.Clear()
		case htAdvanceClock:
			clk.Advance(time.Duration(op.DeltaMs) * time.Millisecond)
		}

		st := s.State()
		pk := s.Peek()
		sigSt := slices.Clone(s.StateSignal().Peek())
		sm := s.Meta()
		sSigOK := slices.Equal(st, pk) &&
			slices.Equal(st, sigSt) &&
			s.PeekMeta() == sm &&
			s.IsDirty() == sm.Dirty &&
			s.DirtySignal().Get() == sm.Dirty &&
			s.CanUndo() == sm.CanUndo &&
			s.CanUndoSignal().Get() == sm.CanUndo &&
			s.CanRedo() == sm.CanRedo &&
			s.CanRedoSignal().Get() == sm.CanRedo

		snapState := slices.Clone(st)
		// Mutate returned State() and Peek() slices in place to test WithClone defensive copies.
		if len(st) > 0 {
			st[0] ^= 0x1111
		}
		if len(pk) > 0 {
			pk[0] ^= 0x2222
		}

		cm := c.Meta()
		cSigOK := c.PeekMeta() == cm &&
			c.IsDirty() == cm.Dirty &&
			c.DirtySignal().Get() == cm.Dirty &&
			c.CanUndo() == cm.CanUndo &&
			c.CanUndoSignal().Get() == cm.CanUndo &&
			c.CanRedo() == cm.CanRedo &&
			c.CanRedoSignal().Get() == cm.CanRedo

		observe(step, "step", htObs{
			StackRet:             stackRet,
			StackReentrantDenied: stackReentDenied,
			StackSignalsOK:       sSigOK,
			StackState:           snapState,
			StackMeta:            sm,
			CmdErr:               cmdErr,
			CmdReentrantDenied:   cmdReentDenied,
			CmdSignalsOK:         cSigOK,
			CmdState:             slices.Clone(cmdReg),
			CmdMeta:              cm,
		})
	}
}

func propHistoryTimeline() oracle.Property[htOp, htObs, htObs] {
	const lawID = "L-HIST-1"
	return oracle.Property[htOp, htObs, htObs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Across Stack (Push, Update, Undo, Redo, Jump, MarkSaved, Reset) and Commands (Execute, Record, Undo, Redo, MarkSaved, Clear) " +
				"with WithLimit, WithMergeWindow, and WithClone: edits never coalesce across MarkSaved() or Undo/Redo cursor moves, " +
				"IsDirty() is false iff current revision equals the active savepoint (locking true once WithLimit evicts the savepoint), " +
				"ring head compaction matches an uncompacted timeline slice, and mutating caller/returned slices never corrupts snapshots.",
			Authority: "history/stack.go + history/commands.go GoDoc & RFC Section 4.2.8 (L-HIST-1)",
			Limits:    "Nested Transaction and composite multi-command midway Undo/Redo rollback are owned by L-HIST-2.",
		},
		Owns:       []string{"Stack.Push", "Stack.Update", "Stack.Undo", "Stack.Redo", "Stack.Jump", "Stack.MarkSaved", "Stack.Reset", "WithClone", "WithEqual", "WithLimit", "WithMergeWindow", "Commands.Execute", "Commands.Record", "Commands.MarkSaved", "Commands.Clear"},
		Decode:     decodeHTOps,
		ShrinkOp:   shrinkHTOp,
		FormatOp:   formatHTOp,
		DigestObs:  formatHTObs,
		FixedSeeds: []uint64{0x8157_1001, 0x8157_1002, 0x8157_1003, 0x8157_1004, 0x8157_1005},
		States: []string{
			"push-within-merge-window-after-marksaved",
			"limit-evicts-savedrev-locks-dirty",
			"head-compaction-on-cap-full",
			"commands-clear-preserves-dirty",
			"withclone-caller-mutation-isolated",
		},
		Constructed: []oracle.Constructed[htOp]{
			{
				Name:   "savepoint-merge-barrier-and-clone-isolation",
				Enters: []string{"push-within-merge-window-after-marksaved", "withclone-caller-mutation-isolated"},
				Build: func(base []htOp) []htOp {
					prefix := []htOp{
						{Kind: htStackPush, Vals: []int{1, 2}, Label: "type", MergeKey: "kA"},
						{Kind: htStackMarkSaved},
						{Kind: htAdvanceClock, DeltaMs: 40},
						{Kind: htStackPush, Vals: []int{1, 2, 3}, Label: "type", MergeKey: "kA"},
						{Kind: htStackUndo},
					}
					return slices.Concat(prefix, base[:min(len(base), 8)])
				},
			},
			{
				Name:   "limit-evicts-savepoint-and-clear-preserves-dirty",
				Enters: []string{"limit-evicts-savedrev-locks-dirty", "commands-clear-preserves-dirty"},
				Build: func(base []htOp) []htOp {
					prefix := []htOp{
						{Kind: htStackPush, Vals: []int{1}, Label: "type"},
						{Kind: htStackPush, Vals: []int{2}, Label: "type"},
						{Kind: htStackPush, Vals: []int{3}, Label: "type"},
						{Kind: htStackPush, Vals: []int{4}, Label: "type"},
						{Kind: htStackJump, JumpIdx: 0},
						{Kind: htCmdExecute, Vals: []int{10}, Label: "fmt"},
						{Kind: htCmdMarkSaved},
						{Kind: htCmdExecute, Vals: []int{11}, Label: "fmt"},
						{Kind: htCmdExecute, Vals: []int{12}, Label: "fmt"},
						{Kind: htCmdExecute, Vals: []int{13}, Label: "fmt"}, // evicts saved Cmd1 into c.baseRev!
						{Kind: htCmdUndo},
						{Kind: htCmdUndo},
						{Kind: htCmdUndo}, // cursor==0 -> currentRev()==baseRev==savedRev => Dirty==false!
						{Kind: htCmdExecute, Vals: []int{14}, Label: "fmt"},
						{Kind: htCmdClear},
					}
					return slices.Concat(prefix, base[:min(len(base), 8)])
				},
			},
			{
				Name:   "nine-pushes-trigger-ring-head-compaction",
				Enters: []string{"head-compaction-on-cap-full"},
				Build: func(base []htOp) []htOp {
					var seq []htOp
					for k := 1; k <= 10; k++ {
						seq = append(seq,
							htOp{Kind: htStackPush, Vals: []int{k, k + 10}, Label: "type"},
							htOp{Kind: htCmdExecute, Vals: []int{k, k + 20}, Label: "fmt"},
						)
					}
					seq = append(seq,
						htOp{Kind: htStackUndo},
						htOp{Kind: htStackUndo},
						htOp{Kind: htStackRedo},
						htOp{Kind: htCmdUndo},
						htOp{Kind: htCmdRedo},
					)
					return slices.Concat(seq, base[:min(len(base), 6)])
				},
			},
		},
		Model: oracle.FoldModel(initRefHT, stepRefHT),
		Reached: func(ops []htOp, trace []oracle.Record[htObs], _ []htObs) []string {
			var out []string
			sawPostSaveBarrier, sawEvictDirty, sawCompaction, sawClearDirty, sawClone := false, false, false, false, false
			nonMergedStackPushes := 0
			lastMergeKeyBeforeSave := ""
			justSavedWithKey := false
			elapsedSinceSaveMs := 0
			everPushedPastSave := 0
			pushedMultiSlice := false

			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value

				switch op.Kind {
				case htStackPush, htStackUpdate:
					if v.StackRet {
						if len(v.StackState) >= 2 {
							pushedMultiSlice = true
						}
						if justSavedWithKey && op.MergeKey == lastMergeKeyBeforeSave &&
							elapsedSinceSaveMs >= 0 && elapsedSinceSaveMs < htMergeWindowMs &&
							i > 0 && v.StackMeta.Index > 0 && v.StackMeta.Dirty &&
							(v.StackMeta.Len > trace[i-1].Value.StackMeta.Len || trace[i-1].Value.StackMeta.Len == htLimit) &&
							!sawPostSaveBarrier {
							sawPostSaveBarrier = true
							out = append(out, "push-within-merge-window-after-marksaved")
						}
						if op.MergeKey == "" {
							nonMergedStackPushes++
						}
						everPushedPastSave++
						lastMergeKeyBeforeSave = op.MergeKey
					}
					justSavedWithKey = false
				case htStackMarkSaved:
					justSavedWithKey = lastMergeKeyBeforeSave != "" && v.StackMeta.CanUndo
					elapsedSinceSaveMs = 0
					everPushedPastSave = 0
				case htStackReset:
					nonMergedStackPushes = 0
					justSavedWithKey = false
					lastMergeKeyBeforeSave = ""
					everPushedPastSave = 0
				case htStackUndo, htStackJump:
					if v.StackRet && pushedMultiSlice && len(v.StackState) > 0 && !sawClone {
						sawClone = true
						out = append(out, "withclone-caller-mutation-isolated")
					}
					if everPushedPastSave > htLimit && v.StackMeta.Index == 0 && !v.StackMeta.CanUndo && v.StackMeta.Dirty && !sawEvictDirty {
						sawEvictDirty = true
						out = append(out, "limit-evicts-savedrev-locks-dirty")
					}
					justSavedWithKey = false
				case htAdvanceClock:
					if justSavedWithKey {
						elapsedSinceSaveMs += op.DeltaMs
					}
				case htCmdClear:
					if i > 0 && trace[i-1].Value.CmdMeta.Dirty && trace[i-1].Value.CmdMeta.Len > 0 &&
						v.CmdMeta.Dirty && v.CmdMeta.Len == 0 && !sawClearDirty {
						sawClearDirty = true
						out = append(out, "commands-clear-preserves-dirty")
					}
				}
				if nonMergedStackPushes >= 9 && !sawCompaction {
					sawCompaction = true
					out = append(out, "head-compaction-on-cap-full")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []htOp, observe func(int, string, htObs)) {
			driveHistoryTimeline(env, ops, observe, false)
		},
		Check: func(_ []htOp, trace []oracle.Record[htObs], expected []htObs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.StackSignalsOK || !got.CmdSignalsOK {
					return oracle.Violate(rec.Step, "reactive-meta-signals", lawID,
						fmt.Sprintf("signal readers tore from Meta: %s", formatHTObs(got)))
				}
				if !got.StackReentrantDenied || !got.CmdReentrantDenied {
					return oracle.Violate(rec.Step, "reentrant-guard", lawID,
						fmt.Sprintf("reentrant mutation inside callback was not rejected: %s", formatHTObs(got)))
				}
				if v := oracle.DiffersSlice(rec.Step, "stack-state", lawID, got.StackState, want.StackState, formatIntSliceLiteral); !v.Pass {
					return v
				}
				if v := oracle.Differs(rec.Step, "stack-meta", lawID, got.StackMeta, want.StackMeta, func(m history.Meta) string {
					return fmt.Sprintf("%+v", m)
				}); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "timeline-equivalence", lawID, got, want, eqHTObs, formatHTObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[htOp, htObs]{
			{
				Name:            "merge-across-marksaved-overwrites-savepoint",
				LawID:           lawID,
				ConstructedName: "savepoint-merge-barrier-and-clone-isolation",
				MutantDriver: func(env *oracle.Env, ops []htOp, observe func(int, string, htObs)) {
					driveHistoryTimeline(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleHistoryTimeline(t *testing.T) {
	prop := propHistoryTimeline()
	prop.RunTest(t)
}

func FuzzOracleHistoryTimeline(f *testing.F) {
	prop := propHistoryTimeline()
	prop.RunFuzz(f)
}

// =============================================================================
// L-HIST-2: Nested Transactions & Composite Midway Failure Rollback
// =============================================================================

const hxLimit = 4

type hxOpKind uint8

const (
	hxCmdNestedTx hxOpKind = iota
	hxCmdSingleMergeable
	hxCmdUndo
	hxCmdRedo
	hxCmdMarkSaved
	hxCmdClear
	hxStackNestedTx
	hxStackUndo
	hxStackRedo
)

var hxKindNames = [...]string{
	"hxCmdNestedTx", "hxCmdSingleMergeable", "hxCmdUndo", "hxCmdRedo",
	"hxCmdMarkSaved", "hxCmdClear", "hxStackNestedTx", "hxStackUndo", "hxStackRedo",
}

type hxInnerOutcome uint8

const (
	hxInnerNone hxInnerOutcome = iota
	hxInnerCommit
	hxInnerErrCaught
	hxInnerErrPropagate
	hxInnerPanicCaught
	hxInnerPanicPropagate
)

type hxOuterOutcome uint8

const (
	hxOuterCommit hxOuterOutcome = iota
	hxOuterReturnErr
	hxOuterPanic
)

type hxOp struct {
	Kind              hxOpKind
	TagBase           int
	PreSteps          uint8 // 0..2
	InnerSteps        uint8 // 0..2
	PostSteps         uint8 // 0..2
	UseRecord         bool
	InnerOutcome      hxInnerOutcome
	OuterOutcome      hxOuterOutcome
	FailRollbackFirst bool
	FailSubStep       uint8 // 0 = none, 1..4 = fail k-th sub-command call in Undo/Redo
	Label             string
}

type hxObs struct {
	CmdOutcome       string
	CmdOrderOK       bool
	CmdClosedGuardOK bool
	CmdRollbackErrs  int
	CmdReg           []int
	CmdMeta          history.Meta

	StackOutcome       string
	StackClosedGuardOK bool
	StackState         []int
	StackMeta          history.Meta
}

func eqHXObs(a, b hxObs) bool {
	return a.CmdOutcome == b.CmdOutcome &&
		a.CmdOrderOK == b.CmdOrderOK &&
		a.CmdClosedGuardOK == b.CmdClosedGuardOK &&
		a.CmdRollbackErrs == b.CmdRollbackErrs &&
		slices.Equal(a.CmdReg, b.CmdReg) &&
		a.CmdMeta == b.CmdMeta &&
		a.StackOutcome == b.StackOutcome &&
		a.StackClosedGuardOK == b.StackClosedGuardOK &&
		slices.Equal(a.StackState, b.StackState) &&
		a.StackMeta == b.StackMeta
}

func formatHXOp(op hxOp) string {
	kind := "hxOpKind(0)"
	if int(op.Kind) < len(hxKindNames) {
		kind = hxKindNames[op.Kind]
	}
	return fmt.Sprintf("hxOp{Kind: %s, TagBase: %d, PreSteps: %d, InnerSteps: %d, PostSteps: %d, UseRecord: %v, InnerOutcome: %d, OuterOutcome: %d, FailRollbackFirst: %v, FailSubStep: %d, Label: %q}",
		kind, op.TagBase, op.PreSteps, op.InnerSteps, op.PostSteps, op.UseRecord, op.InnerOutcome, op.OuterOutcome, op.FailRollbackFirst, op.FailSubStep, op.Label)
}

func formatHXObs(o hxObs) string {
	return fmt.Sprintf("cmd{out=%q ord=%v closed=%v rbErrs=%d reg=%v meta=%+v} stack{out=%q closed=%v st=%v meta=%+v}",
		o.CmdOutcome, o.CmdOrderOK, o.CmdClosedGuardOK, o.CmdRollbackErrs, o.CmdReg, o.CmdMeta,
		o.StackOutcome, o.StackClosedGuardOK, o.StackState, o.StackMeta)
}

func decodeHXOps(b *oracle.ByteStream) []hxOp {
	n := b.Len(5, 24)
	ops := make([]hxOp, n)
	for i := range n {
		ops[i] = hxOp{
			Kind:              hxOpKind(b.Byte() % byte(len(hxKindNames))),
			TagBase:           (i+1)*10 + b.IntRange(1, 9),
			PreSteps:          b.Byte() % 3,
			InnerSteps:        b.Byte() % 3,
			PostSteps:         b.Byte() % 3,
			UseRecord:         b.Byte()%3 == 0,
			InnerOutcome:      hxInnerOutcome(b.Byte() % 6),
			OuterOutcome:      hxOuterOutcome(b.Byte() % 3),
			FailRollbackFirst: b.Byte()%5 == 0,
			FailSubStep:       b.Byte() % 4,
			Label:             htLabels[int(b.Byte())%len(htLabels)],
		}
	}
	return ops
}

func shrinkHXOp(op hxOp) []hxOp {
	var out []hxOp
	if op.InnerOutcome != hxInnerNone {
		c := op
		c.InnerOutcome = hxInnerNone
		c.InnerSteps = 0
		out = append(out, c)
	}
	if op.OuterOutcome != hxOuterCommit {
		c := op
		c.OuterOutcome = hxOuterCommit
		out = append(out, c)
	}
	if op.FailSubStep > 0 {
		c := op
		c.FailSubStep = 0
		out = append(out, c)
	}
	if op.FailRollbackFirst {
		c := op
		c.FailRollbackFirst = false
		out = append(out, c)
	}
	if op.PostSteps > 0 {
		c := op
		c.PostSteps = 0
		out = append(out, c)
	}
	return out
}

type refCompositeCmd struct {
	vals      []int
	subCalls  int
	label     string
	mergeable bool
	saved     bool
}

type refHXModel struct {
	cReg          []int
	cRollbackErrs int
	cEntries      []refCompositeCmd
	cCursor       int
	cBaseSaved    bool
	cMergeOpen    bool

	sEntries []refStackSnap
	sCursor  int
}

func initRefHX() refHXModel {
	return refHXModel{
		cReg:       []int{0},
		cBaseSaved: true,
		sEntries:   []refStackSnap{{state: []int{0}, saved: true}},
	}
}

func (m refHXModel) clone() refHXModel {
	ce := make([]refCompositeCmd, len(m.cEntries))
	for i, e := range m.cEntries {
		e.vals = slices.Clone(e.vals)
		ce[i] = e
	}
	se := make([]refStackSnap, len(m.sEntries))
	for i, e := range m.sEntries {
		e.state = slices.Clone(e.state)
		se[i] = e
	}
	m.cReg = slices.Clone(m.cReg)
	m.cEntries = ce
	m.sEntries = se
	return m
}

func (m refHXModel) cmdMeta() history.Meta {
	n := len(m.cEntries)
	var uLbl, rLbl string
	if m.cCursor > 0 {
		uLbl = m.cEntries[m.cCursor-1].label
	}
	if m.cCursor < n {
		rLbl = m.cEntries[m.cCursor].label
	}
	clean := (m.cCursor == 0 && m.cBaseSaved) || (m.cCursor > 0 && m.cEntries[m.cCursor-1].saved)
	return history.Meta{
		CanUndo:   m.cCursor > 0,
		CanRedo:   m.cCursor < n,
		Dirty:     !clean,
		UndoLabel: uLbl,
		RedoLabel: rLbl,
		Len:       n,
		Index:     m.cCursor,
	}
}

func (m refHXModel) stackMeta() history.Meta {
	n := len(m.sEntries)
	var uLbl, rLbl string
	if m.sCursor > 0 {
		uLbl = m.sEntries[m.sCursor].label
	}
	if m.sCursor < n-1 {
		rLbl = m.sEntries[m.sCursor+1].label
	}
	return history.Meta{
		CanUndo:   m.sCursor > 0,
		CanRedo:   m.sCursor < n-1,
		Dirty:     !m.sEntries[m.sCursor].saved,
		UndoLabel: uLbl,
		RedoLabel: rLbl,
		Len:       n - 1,
		Index:     m.sCursor,
	}
}

func (m *refHXModel) pushCmdEntry(vals []int, subCalls int, label string, mergeable bool) {
	if mergeable && m.cCursor > 0 && m.cMergeOpen {
		top := &m.cEntries[m.cCursor-1]
		if !top.saved && top.mergeable {
			top.vals = append(slices.Clone(top.vals), vals...)
			if label != "" {
				top.label = label
			}
			m.cMergeOpen = true
			return
		}
	}
	m.cEntries = slices.Clone(m.cEntries[:m.cCursor])
	m.cEntries = append(m.cEntries, refCompositeCmd{
		vals:      slices.Clone(vals),
		subCalls:  subCalls,
		label:     label,
		mergeable: mergeable,
	})
	if len(m.cEntries) > hxLimit {
		drop := len(m.cEntries) - hxLimit
		m.cBaseSaved = m.cEntries[drop-1].saved
		m.cEntries = slices.Clone(m.cEntries[drop:])
	}
	m.cCursor = len(m.cEntries)
	m.cMergeOpen = mergeable
}

func (m *refHXModel) pushStackEntry(next []int, label string) {
	if slices.Equal(m.sEntries[m.sCursor].state, next) {
		return
	}
	m.sEntries = slices.Clone(m.sEntries[:m.sCursor+1])
	m.sEntries = append(m.sEntries, refStackSnap{
		state: slices.Clone(next),
		label: label,
	})
	if len(m.sEntries)-1 > hxLimit {
		drop := (len(m.sEntries) - 1) - hxLimit
		m.sEntries = slices.Clone(m.sEntries[drop:])
		m.sEntries[0].label = ""
	}
	m.sCursor = len(m.sEntries) - 1
}

func stepRefHX(st refHXModel, op hxOp) (refHXModel, hxObs) {
	m := st.clone()
	cmdOut := "ok"
	stackOut := "ok"

	switch op.Kind {
	case hxCmdNestedTx:
		var collected []int
		firstRolledBack := false
		firstAssigned := false
		for p := range int(op.PreSteps) {
			if !firstAssigned {
				firstAssigned = true
			}
			collected = append(collected, op.TagBase+p)
		}
		preAssignedFirst := firstAssigned
		innerAssignedFirst := false
		innerPropagatedErr := false
		innerPropagatedPanic := false
		if op.InnerOutcome != hxInnerNone {
			if !firstAssigned && op.InnerSteps > 0 {
				firstAssigned = true
				innerAssignedFirst = true
			}
			switch op.InnerOutcome {
			case hxInnerCommit:
				for k := range int(op.InnerSteps) {
					collected = append(collected, op.TagBase+100+k)
				}
			case hxInnerErrCaught, hxInnerPanicCaught:
				if innerAssignedFirst {
					firstRolledBack = true
				}
			case hxInnerErrPropagate:
				innerPropagatedErr = true
				if preAssignedFirst || innerAssignedFirst {
					firstRolledBack = true
				}
			case hxInnerPanicPropagate:
				innerPropagatedPanic = true
				if preAssignedFirst || innerAssignedFirst {
					firstRolledBack = true
				}
			}
		}

		if innerPropagatedPanic {
			if op.FailRollbackFirst && firstRolledBack {
				m.cRollbackErrs++
			}
			cmdOut = "panic"
		} else if innerPropagatedErr {
			if op.FailRollbackFirst && firstRolledBack {
				m.cRollbackErrs++
				cmdOut = "inner-err+rb-err"
			} else {
				cmdOut = "inner-err"
			}
		} else {
			postAssignedFirst := false
			for q := range int(op.PostSteps) {
				if !firstAssigned {
					firstAssigned = true
					postAssignedFirst = true
				}
				collected = append(collected, op.TagBase+200+q)
			}
			outerHasUnrolledFirst := preAssignedFirst || (innerAssignedFirst && op.InnerOutcome == hxInnerCommit) || postAssignedFirst
			switch op.OuterOutcome {
			case hxOuterCommit:
				if op.FailRollbackFirst && firstRolledBack {
					m.cRollbackErrs++
				}
				if len(collected) > 0 {
					m.cReg = append(m.cReg, collected...)
					m.pushCmdEntry(collected, len(collected), op.Label, false)
				}
				cmdOut = "commit"
			case hxOuterReturnErr:
				if op.FailRollbackFirst && (firstRolledBack || outerHasUnrolledFirst) {
					m.cRollbackErrs++
				}
				if op.FailRollbackFirst && outerHasUnrolledFirst {
					cmdOut = "outer-err+rb-err"
				} else {
					cmdOut = "outer-err"
				}
			case hxOuterPanic:
				if op.FailRollbackFirst && (firstRolledBack || outerHasUnrolledFirst) {
					m.cRollbackErrs++
				}
				cmdOut = "panic"
			}
		}

	case hxCmdSingleMergeable:
		v := op.TagBase
		m.cReg = append(m.cReg, v)
		m.pushCmdEntry([]int{v}, 1, op.Label, true)

	case hxCmdUndo:
		if m.cCursor > 0 {
			entry := m.cEntries[m.cCursor-1]
			if op.FailSubStep > 0 && int(op.FailSubStep) <= entry.subCalls {
				cmdOut = "mid-undo-err"
			} else {
				m.cReg = slices.Clone(m.cReg[:len(m.cReg)-len(entry.vals)])
				m.cCursor--
				m.cMergeOpen = false
			}
		}

	case hxCmdRedo:
		if m.cCursor < len(m.cEntries) {
			entry := m.cEntries[m.cCursor]
			if op.FailSubStep > 0 && int(op.FailSubStep) <= entry.subCalls {
				cmdOut = "mid-redo-err"
			} else {
				m.cReg = append(m.cReg, entry.vals...)
				m.cCursor++
				m.cMergeOpen = false
			}
		}

	case hxCmdMarkSaved:
		m.cBaseSaved = (m.cCursor == 0)
		for i := range m.cEntries {
			m.cEntries[i].saved = (m.cCursor == i+1)
		}
		m.cMergeOpen = false

	case hxCmdClear:
		wasClean := (m.cCursor == 0 && m.cBaseSaved) || (m.cCursor > 0 && m.cEntries[m.cCursor-1].saved)
		m.cEntries = nil
		m.cCursor = 0
		m.cBaseSaved = wasClean
		m.cMergeOpen = false

	case hxStackNestedTx:
		working := slices.Clone(m.sEntries[m.sCursor].state)
		modified := false
		for p := range int(op.PreSteps) {
			working = append(working, op.TagBase+p)
			modified = true
		}
		innerErrProp, innerPanicProp := false, false
		switch op.InnerOutcome {
		case hxInnerCommit:
			for k := range int(op.InnerSteps) {
				working = append(working, op.TagBase+100+k)
				modified = true
			}
		case hxInnerErrCaught, hxInnerPanicCaught:
			// Inner Stack.Transaction restores working & modified to pre-inner values.
		case hxInnerErrPropagate:
			innerErrProp = true
		case hxInnerPanicPropagate:
			innerPanicProp = true
		}
		if innerPanicProp {
			stackOut = "panic"
		} else if innerErrProp {
			stackOut = "inner-err"
		} else {
			for q := range int(op.PostSteps) {
				working = append(working, op.TagBase+200+q)
				modified = true
			}
			switch op.OuterOutcome {
			case hxOuterCommit:
				if modified {
					m.pushStackEntry(working, op.Label)
				}
				stackOut = "commit"
			case hxOuterReturnErr:
				stackOut = "outer-err"
			case hxOuterPanic:
				stackOut = "panic"
			}
		}

	case hxStackUndo:
		if m.sCursor > 0 {
			m.sCursor--
		}
	case hxStackRedo:
		if m.sCursor < len(m.sEntries)-1 {
			m.sCursor++
		}
	}

	return m, hxObs{
		CmdOutcome:         cmdOut,
		CmdOrderOK:         true,
		CmdClosedGuardOK:   true,
		CmdRollbackErrs:    m.cRollbackErrs,
		CmdReg:             slices.Clone(m.cReg),
		CmdMeta:            m.cmdMeta(),
		StackOutcome:       stackOut,
		StackClosedGuardOK: true,
		StackState:         slices.Clone(m.sEntries[m.sCursor].state),
		StackMeta:          m.stackMeta(),
	}
}

type hxFaultState struct {
	failUndoAt        int
	undoCalls         int
	failDoAt          int
	doCalls           int
	rbErrs            int
	orderViolated     bool
	skipReapplyMutant bool
}

type hxPushPopCmd struct {
	reg                *[]int
	fault              *hxFaultState
	vals               []int
	label              string
	mergeable          bool
	committed          bool
	failRollbackOnZero bool
}

func (c *hxPushPopCmd) Label() string { return c.label }
func (c *hxPushPopCmd) MergeKey() string {
	if c.mergeable {
		return "single-merge"
	}
	return ""
}

func (c *hxPushPopCmd) Merge(next history.Command) bool {
	nc, ok := next.(*hxPushPopCmd)
	if !ok || !c.mergeable || !nc.mergeable {
		return false
	}
	c.vals = append(slices.Clone(c.vals), nc.vals...)
	if nc.label != "" {
		c.label = nc.label
	}
	return true
}

func (c *hxPushPopCmd) Do() error {
	if c.fault.skipReapplyMutant && c.fault.failUndoAt > 0 && c.fault.undoCalls >= c.fault.failUndoAt {
		// Calibration mutant: simulate failing to re-apply already-undone tail steps after midway Undo failure.
		return nil
	}
	if c.fault.failDoAt > 0 {
		c.fault.doCalls++
		if c.fault.doCalls == c.fault.failDoAt {
			return errMidwayDo
		}
	}
	*c.reg = append(*c.reg, c.vals...)
	return nil
}

func (c *hxPushPopCmd) Undo() error {
	if c.fault.failUndoAt > 0 {
		c.fault.undoCalls++
		if c.fault.undoCalls == c.fault.failUndoAt {
			return errMidwayUndo
		}
	}
	cur := *c.reg
	n := len(c.vals)
	if len(cur) < n || !slices.Equal(cur[len(cur)-n:], c.vals) {
		c.fault.orderViolated = true
		return nil
	}
	*c.reg = slices.Clone(cur[:len(cur)-n])
	if !c.committed && c.failRollbackOnZero {
		c.fault.rbErrs++
		return errRollbackUndo
	}
	return nil
}

func runRecoverPanic(fn func()) (panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
		}
	}()
	fn()
	return false
}

func driveHistoryTransactions(_ *oracle.Env, ops []hxOp, observe func(int, string, hxObs), skipMidwayReapplyMutant bool) {
	clk := newHistClock()
	c := history.NewCommands(
		history.WithLimit(hxLimit),
		history.WithMergeWindow(100*time.Millisecond),
		history.WithClock(clk),
	)
	s := history.WithClone[[]int](slices.Clone).WithEqual(slices.Equal).NewStack(
		[]int{0},
		history.WithLimit(hxLimit),
	)

	reg := []int{0}
	fault := &hxFaultState{skipReapplyMutant: skipMidwayReapplyMutant}

	for step, op := range ops {
		cmdOut := "ok"
		cmdClosedOK := true
		stackOut := "ok"
		stackClosedOK := true

		switch op.Kind {
		case hxCmdNestedTx:
			var capturedTx *history.CommandTx
			var createdCmds []*hxPushPopCmd
			firstAssigned := false
			var txErr error
			panicked := runRecoverPanic(func() {
				txErr = c.Transaction(op.Label, func(tx *history.CommandTx) error {
					capturedTx = tx
					// Re-entrant top-level Commands mutations inside Transaction must fail with ErrReentrant.
					if !errors.Is(c.Undo(), history.ErrReentrant) || !errors.Is(c.Redo(), history.ErrReentrant) {
						cmdClosedOK = false
					}
					nextFailRb := func() bool {
						if !firstAssigned {
							firstAssigned = true
							return op.FailRollbackFirst
						}
						return false
					}
					applyStep := func(val int) error {
						cmd := &hxPushPopCmd{
							reg:                &reg,
							fault:              fault,
							vals:               []int{val},
							label:              op.Label,
							failRollbackOnZero: nextFailRb(),
						}
						createdCmds = append(createdCmds, cmd)
						if op.UseRecord {
							reg = append(reg, val)
							tx.Record(cmd)
							return nil
						}
						return tx.Execute(cmd)
					}

					for p := range int(op.PreSteps) {
						if err := applyStep(op.TagBase + p); err != nil {
							return err
						}
					}

					if op.InnerOutcome != hxInnerNone {
						runInner := func() error {
							return c.Transaction("inner", func(itx *history.CommandTx) error {
								for k := range int(op.InnerSteps) {
									cmd := &hxPushPopCmd{
										reg:                &reg,
										fault:              fault,
										vals:               []int{op.TagBase + 100 + k},
										label:              "inner",
										failRollbackOnZero: nextFailRb(),
									}
									createdCmds = append(createdCmds, cmd)
									if err := itx.Execute(cmd); err != nil {
										return err
									}
								}
								switch op.InnerOutcome {
								case hxInnerErrCaught, hxInnerErrPropagate:
									return errInnerAbort
								case hxInnerPanicCaught, hxInnerPanicPropagate:
									panic("inner-cmd-tx-panic")
								default:
									return nil
								}
							})
						}

						switch op.InnerOutcome {
						case hxInnerErrCaught:
							_ = runInner()
						case hxInnerErrPropagate:
							return runInner()
						case hxInnerPanicCaught:
							_ = runRecoverPanic(func() { _ = runInner() })
						case hxInnerPanicPropagate:
							_ = runInner()
						default:
							if err := runInner(); err != nil {
								return err
							}
						}
					}

					for q := range int(op.PostSteps) {
						if err := applyStep(op.TagBase + 200 + q); err != nil {
							return err
						}
					}

					switch op.OuterOutcome {
					case hxOuterReturnErr:
						return errOuterAbort
					case hxOuterPanic:
						panic("outer-cmd-tx-panic")
					default:
						return nil
					}
				})
			})
			if !panicked && txErr == nil {
				for _, cmd := range createdCmds {
					cmd.committed = true
				}
			}

			if capturedTx != nil {
				if !errors.Is(capturedTx.Execute(history.FuncCommand("closed", nil, nil)), history.ErrReentrant) {
					cmdClosedOK = false
				}
			}

			switch {
			case panicked:
				cmdOut = "panic"
			case txErr == nil:
				cmdOut = "commit"
			case errors.Is(txErr, errInnerAbort) && errors.Is(txErr, errRollbackUndo):
				cmdOut = "inner-err+rb-err"
			case errors.Is(txErr, errInnerAbort):
				cmdOut = "inner-err"
			case errors.Is(txErr, errOuterAbort) && errors.Is(txErr, errRollbackUndo):
				cmdOut = "outer-err+rb-err"
			case errors.Is(txErr, errOuterAbort):
				cmdOut = "outer-err"
			default:
				cmdOut = txErr.Error()
			}

		case hxCmdSingleMergeable:
			cmd := &hxPushPopCmd{
				reg:       &reg,
				fault:     fault,
				vals:      []int{op.TagBase},
				label:     op.Label,
				mergeable: true,
				committed: true,
			}
			_ = c.Execute(cmd)

		case hxCmdUndo:
			fault.failUndoAt = int(op.FailSubStep)
			fault.undoCalls = 0
			err := c.Undo()
			fault.failUndoAt = 0
			if errors.Is(err, errMidwayUndo) {
				cmdOut = "mid-undo-err"
			} else if err != nil {
				cmdOut = err.Error()
			}

		case hxCmdRedo:
			fault.failDoAt = int(op.FailSubStep)
			fault.doCalls = 0
			err := c.Redo()
			fault.failDoAt = 0
			if errors.Is(err, errMidwayDo) {
				cmdOut = "mid-redo-err"
			} else if err != nil {
				cmdOut = err.Error()
			}

		case hxCmdMarkSaved:
			c.MarkSaved()

		case hxCmdClear:
			c.Clear()

		case hxStackNestedTx:
			var capturedSTx *history.StackTx[[]int]
			var sErr error
			panicked := runRecoverPanic(func() {
				sErr = s.Transaction(op.Label, func(tx *history.StackTx[[]int]) error {
					capturedSTx = tx
					if s.Undo() || s.Redo() {
						stackClosedOK = false
					}
					for p := range int(op.PreSteps) {
						val := op.TagBase + p
						tx.Update(func(cur []int) []int {
							if len(cur) > 0 {
								out := append(slices.Clone(cur), val)
								cur[0] ^= 0x6666
								return out
							}
							return []int{val}
						})
					}
					if op.InnerOutcome != hxInnerNone {
						runInner := func() error {
							return s.Transaction("inner-stack", func(itx *history.StackTx[[]int]) error {
								for k := range int(op.InnerSteps) {
									cur := itx.State()
									itx.Set(append(cur, op.TagBase+100+k))
								}
								switch op.InnerOutcome {
								case hxInnerErrCaught, hxInnerErrPropagate:
									return errInnerAbort
								case hxInnerPanicCaught, hxInnerPanicPropagate:
									panic("inner-stack-tx-panic")
								default:
									return nil
								}
							})
						}
						switch op.InnerOutcome {
						case hxInnerErrCaught:
							_ = runInner()
						case hxInnerErrPropagate:
							return runInner()
						case hxInnerPanicCaught:
							_ = runRecoverPanic(func() { _ = runInner() })
						case hxInnerPanicPropagate:
							_ = runInner()
						default:
							if err := runInner(); err != nil {
								return err
							}
						}
					}
					for q := range int(op.PostSteps) {
						cur := tx.State()
						tx.Set(append(cur, op.TagBase+200+q))
					}
					switch op.OuterOutcome {
					case hxOuterReturnErr:
						return errOuterAbort
					case hxOuterPanic:
						panic("outer-stack-tx-panic")
					default:
						return nil
					}
				})
			})
			if capturedSTx != nil {
				before := slices.Clone(s.Peek())
				capturedSTx.Set([]int{-999})
				if !slices.Equal(s.Peek(), before) {
					stackClosedOK = false
				}
			}
			switch {
			case panicked:
				stackOut = "panic"
			case sErr == nil:
				stackOut = "commit"
			case errors.Is(sErr, errInnerAbort):
				stackOut = "inner-err"
			case errors.Is(sErr, errOuterAbort):
				stackOut = "outer-err"
			default:
				stackOut = sErr.Error()
			}

		case hxStackUndo:
			s.Undo()
		case hxStackRedo:
			s.Redo()
		}

		observe(step, "step", hxObs{
			CmdOutcome:         cmdOut,
			CmdOrderOK:         !fault.orderViolated,
			CmdClosedGuardOK:   cmdClosedOK,
			CmdRollbackErrs:    fault.rbErrs,
			CmdReg:             slices.Clone(reg),
			CmdMeta:            c.Meta(),
			StackOutcome:       stackOut,
			StackClosedGuardOK: stackClosedOK,
			StackState:         s.State(),
			StackMeta:          s.Meta(),
		})
	}
}

func propHistoryTransactions() oracle.Property[hxOp, hxObs, hxObs] {
	const lawID = "L-HIST-2"
	return oracle.Property[hxOp, hxObs, hxObs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Nested Stack.Transaction and Commands.Transaction calls flatten into a single undo entry on outer commit; " +
				"if an inner or outer Transaction returns an error or panics, or if Undo/Redo of a committed multi-command Transaction " +
				"fails midway at step i, already-applied steps roll back (or re-apply) in exact reverse/forward order, restoring domain state and Meta atomically.",
			Authority: "history/commands.go (Transaction, txCommand) + history/stack.go (Transaction) GoDoc & RFC Section 4.2.8 (L-HIST-2)",
			Limits:    "Single-entry merge windows, savepoint eviction, and ring compaction are owned by L-HIST-1.",
		},
		Owns:       []string{"Commands.Transaction", "CommandTx.Execute", "CommandTx.Record", "Commands.Undo", "Commands.Redo", "Stack.Transaction", "StackTx.Set", "StackTx.Update"},
		Decode:     decodeHXOps,
		ShrinkOp:   shrinkHXOp,
		FormatOp:   formatHXOp,
		DigestObs:  formatHXObs,
		FixedSeeds: []uint64{0x8157_2001, 0x8157_2002, 0x8157_2003, 0x8157_2004, 0x8157_2005},
		States: []string{
			"nested-tx-inner-abort-outer-commit",
			"composite-tx-undo-midway-failure-reapplies",
			"composite-tx-redo-midway-failure-rolls-back",
			"outer-tx-panic-reverse-rollback",
		},
		Constructed: []oracle.Constructed[hxOp]{
			{
				Name: "composite-midway-undo-and-redo-rollback",
				Enters: []string{
					"nested-tx-inner-abort-outer-commit",
					"composite-tx-undo-midway-failure-reapplies",
					"composite-tx-redo-midway-failure-rolls-back",
				},
				Build: func(base []hxOp) []hxOp {
					prefix := []hxOp{
						{
							Kind:         hxCmdNestedTx,
							TagBase:      10,
							PreSteps:     2,
							InnerSteps:   2,
							PostSteps:    1,
							InnerOutcome: hxInnerErrCaught,
							OuterOutcome: hxOuterCommit,
							Label:        "paste",
						},
						{Kind: hxCmdUndo, FailSubStep: 2},
						{Kind: hxCmdUndo, FailSubStep: 0},
						{Kind: hxCmdRedo, FailSubStep: 2},
						{Kind: hxCmdRedo, FailSubStep: 0},
					}
					return slices.Concat(prefix, base[:min(len(base), 8)])
				},
			},
			{
				Name:   "outer-tx-panic-and-error-join-rollback",
				Enters: []string{"outer-tx-panic-reverse-rollback"},
				Build: func(base []hxOp) []hxOp {
					prefix := []hxOp{
						{
							Kind:         hxCmdNestedTx,
							TagBase:      50,
							PreSteps:     2,
							InnerSteps:   2,
							InnerOutcome: hxInnerCommit,
							OuterOutcome: hxOuterPanic,
							Label:        "type",
						},
						{
							Kind:              hxCmdNestedTx,
							TagBase:           80,
							PreSteps:          2,
							OuterOutcome:      hxOuterReturnErr,
							FailRollbackFirst: true,
							Label:             "fmt",
						},
						{
							Kind:         hxStackNestedTx,
							TagBase:      90,
							PreSteps:     2,
							InnerSteps:   1,
							InnerOutcome: hxInnerPanicCaught,
							PostSteps:    1,
							OuterOutcome: hxOuterCommit,
							Label:        "paste",
						},
					}
					return slices.Concat(prefix, base[:min(len(base), 8)])
				},
			},
		},
		Model: oracle.FoldModel(initRefHX, stepRefHX),
		Reached: func(ops []hxOp, trace []oracle.Record[hxObs], _ []hxObs) []string {
			var out []string
			sawInnerAbortCommit, sawMidUndo, sawMidRedo, sawOuterPanic := false, false, false, false
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if op.Kind == hxCmdNestedTx &&
					(op.InnerOutcome == hxInnerErrCaught || op.InnerOutcome == hxInnerPanicCaught) &&
					op.InnerSteps > 0 && (op.PreSteps+op.PostSteps) > 0 &&
					v.CmdOutcome == "commit" && !sawInnerAbortCommit {
					sawInnerAbortCommit = true
					out = append(out, "nested-tx-inner-abort-outer-commit")
				}
				if op.Kind == hxCmdUndo && op.FailSubStep >= 2 && v.CmdOutcome == "mid-undo-err" && !sawMidUndo {
					sawMidUndo = true
					out = append(out, "composite-tx-undo-midway-failure-reapplies")
				}
				if op.Kind == hxCmdRedo && op.FailSubStep >= 2 && v.CmdOutcome == "mid-redo-err" && !sawMidRedo {
					sawMidRedo = true
					out = append(out, "composite-tx-redo-midway-failure-rolls-back")
				}
				if op.Kind == hxCmdNestedTx && (op.PreSteps+op.InnerSteps) >= 2 && v.CmdOutcome == "panic" && !sawOuterPanic {
					sawOuterPanic = true
					out = append(out, "outer-tx-panic-reverse-rollback")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []hxOp, observe func(int, string, hxObs)) {
			driveHistoryTransactions(env, ops, observe, false)
		},
		Check: func(_ []hxOp, trace []oracle.Record[hxObs], expected []hxObs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.CmdOrderOK {
					return oracle.Violate(rec.Step, "reverse-rollback-order", lawID,
						fmt.Sprintf("rollback or undo popped out of LIFO order: %s", formatHXObs(got)))
				}
				if !got.CmdClosedGuardOK || !got.StackClosedGuardOK {
					return oracle.Violate(rec.Step, "tx-reentrancy-and-close-guard", lawID,
						fmt.Sprintf("reentrant or post-close tx mutation was not blocked: %s", formatHXObs(got)))
				}
				if v := oracle.DiffersSlice(rec.Step, "cmd-domain-register", lawID, got.CmdReg, want.CmdReg, formatIntSliceLiteral); !v.Pass {
					return v
				}
				if v := oracle.DiffersSlice(rec.Step, "stack-tx-state", lawID, got.StackState, want.StackState, formatIntSliceLiteral); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "tx-equivalence", lawID, got, want, eqHXObs, formatHXObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[hxOp, hxObs]{
			{
				Name:            "skip-reapply-after-midway-composite-undo-failure",
				LawID:           lawID,
				ConstructedName: "composite-midway-undo-and-redo-rollback",
				MutantDriver: func(env *oracle.Env, ops []hxOp, observe func(int, string, hxObs)) {
					driveHistoryTransactions(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleHistoryTransactions(t *testing.T) {
	prop := propHistoryTransactions()
	prop.RunTest(t)
}

func FuzzOracleHistoryTransactions(f *testing.F) {
	prop := propHistoryTransactions()
	prop.RunFuzz(f)
}
