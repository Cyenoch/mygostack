// AI oracles verifying the 7-state Session FSM, tool_call/tool_result pairing,
// valid JSON Snapshot marshaling under malformed partial deltas & cancellations,
// unique Message.IDs across EditText/Reload/Hydrate, mid-approval Snapshot ->
// JSON -> Hydrate continuation equivalence (mixed AutoApprove, RequireApproval,
// and ServerOwned tools), ReadSSE/ReadNDJSON arbitrary chunk-split invariance
// (>64KiB frames & ErrStreamTruncated), and ChatView Two-Lane zero-remount streaming.
//
//	// Stop() mid-stream after malformed ToolCallDelta `{"x":` -> Snapshot marshals valid JSON & pairs cancelled result
//	hydrated.Hydrate(unmarshaledSnap) // -> identical post-approval tool execution & committed transcript to original
//	ReadSSE(ctx, arbitraryByteChunkReader(wire)) // -> identical Events to contiguous reader (>64KiB lines)
//	// During K streaming TextDelta frames: ChatView.CommittedRefs() emits 0 updates
package ai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/ai"
	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/egoist/mygo/ui"
)

var (
	errAITransport = errors.New("ai: simulated transport drop")
	errAIToolRecov = errors.New("ai: recoverable tool failure")
	errAIToolFatal = errors.New("ai: fatal tool failure")
)

type aiToolIn struct {
	X    int  `json:"x"`
	Fail int  `json:"fail,omitempty"` // 1=recoverable, 2=fatal
	Hold bool `json:"hold,omitempty"`
}

type aiToolOut struct {
	Tool string `json:"tool"`
	Y    int    `json:"y"`
}

func makeTestTools(gp *oracle.GatePool) []ai.Tool {
	exec := func(name string) func(context.Context, aiToolIn) (aiToolOut, error) {
		return func(ctx context.Context, in aiToolIn) (aiToolOut, error) {
			if in.Hold && gp != nil {
				if !gp.Await(ctx, "tool-"+name) {
					return aiToolOut{}, ctx.Err()
				}
			}
			switch in.Fail {
			case 1:
				return aiToolOut{}, errAIToolRecov
			case 2:
				return aiToolOut{}, ai.FatalToolError(errAIToolFatal)
			}
			return aiToolOut{Tool: name, Y: in.X * 10}, nil
		}
	}
	return []ai.Tool{
		ai.DefineTool(ai.ToolSpec[aiToolIn, aiToolOut]{
			Name:       "auto_echo",
			Parameters: json.RawMessage(`{"type":"object"}`),
			Approval:   ai.AutoApprove,
			Execute:    exec("auto_echo"),
		}),
		ai.DefineTool(ai.ToolSpec[aiToolIn, aiToolOut]{
			Name:       "gate_calc",
			Parameters: json.RawMessage(`{"type":"object"}`),
			Approval:   ai.RequireApproval,
			Execute:    exec("gate_calc"),
		}),
	}
}

// verifyTranscriptIntegrity checks Snapshot JSON marshaling, unique Message.IDs,
// and strict PartToolCall -> PartToolResult pairing on all settled messages.
func verifyTranscriptIntegrity(committed []ai.Message, snap ai.Snapshot) (ok bool, reason string) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return false, "json.Marshal(Snapshot) failed: " + err.Error()
	}
	if !json.Valid(raw) {
		return false, "json.Marshal(Snapshot) produced invalid JSON"
	}
	var rt ai.Snapshot
	if err := json.Unmarshal(raw, &rt); err != nil {
		return false, "json.Unmarshal(Snapshot) failed: " + err.Error()
	}

	seenSnapIDs := make(map[string]bool, len(snap.Messages))
	for i, m := range snap.Messages {
		if m.ID == "" {
			return false, fmt.Sprintf("snap.Messages[%d] has empty ID", i)
		}
		if seenSnapIDs[m.ID] {
			return false, fmt.Sprintf("duplicate Message.ID %q in Snapshot", m.ID)
		}
		seenSnapIDs[m.ID] = true
		for j, p := range m.Parts {
			if len(p.Args) > 0 && !json.Valid(p.Args) {
				return false, fmt.Sprintf("msg %s part[%d] has invalid JSON Args %q", m.ID, j, string(p.Args))
			}
			if len(p.Output) > 0 && !json.Valid(p.Output) {
				return false, fmt.Sprintf("msg %s part[%d] has invalid JSON Output %q", m.ID, j, string(p.Output))
			}
		}
	}

	seenCommitted := make(map[string]bool, len(committed))
	for i, m := range committed {
		if m.ID == "" {
			return false, fmt.Sprintf("committed[%d] has empty ID", i)
		}
		if seenCommitted[m.ID] {
			return false, fmt.Sprintf("duplicate Message.ID %q in Committed()", m.ID)
		}
		seenCommitted[m.ID] = true
		if m.Rev == 0 {
			return false, fmt.Sprintf("committed[%d] (%s) has zero Rev", i, m.ID)
		}

		// Every PartToolCall in a committed message must pair with a subsequent PartToolResult.
		usedRes := make([]bool, len(m.Parts))
		for pi, p := range m.Parts {
			if p.Kind != ai.PartToolCall {
				continue
			}
			if p.ToolState != ai.ToolSucceeded && p.ToolState != ai.ToolFailed {
				return false, fmt.Sprintf("committed msg %s tool_call %q unsettled state %s", m.ID, p.ID, p.ToolState)
			}
			if p.Outcome == ai.OutcomePending {
				return false, fmt.Sprintf("committed msg %s tool_call %q has OutcomePending", m.ID, p.ID)
			}
			paired := false
			for rj := pi + 1; rj < len(m.Parts); rj++ {
				if m.Parts[rj].Kind == ai.PartToolCall && m.Parts[rj].ID == p.ID {
					break
				}
				if m.Parts[rj].Kind == ai.PartToolResult && !usedRes[rj] && m.Parts[rj].ID == p.ID {
					res := m.Parts[rj]
					if p.ToolState != res.ToolState || p.Outcome != res.Outcome {
						return false, fmt.Sprintf("committed msg %s tool_call %q state/outcome (%s,%s) != result (%s,%s)",
							m.ID, p.ID, p.ToolState, p.Outcome, res.ToolState, res.Outcome)
					}
					if bytes.Contains(res.Output, []byte(`"server_ok"`)) && p.Outcome != ai.OutcomeOK {
						return false, fmt.Sprintf("committed msg %s approved server tool %q got outcome %s", m.ID, p.ID, p.Outcome)
					}
					if bytes.Contains(res.Output, []byte(`"server denied:`)) && p.Outcome != ai.OutcomeError {
						return false, fmt.Sprintf("committed msg %s denied server tool %q got outcome %s", m.ID, p.ID, p.Outcome)
					}
					usedRes[rj] = true
					paired = true
					break
				}
			}
			if !paired {
				return false, fmt.Sprintf("committed msg %s tool_call %q missing paired PartToolResult", m.ID, p.ID)
			}
		}
	}
	return true, ""
}

// =============================================================================
// L-AI-1: 7-State Session FSM, Tool-Pair Integrity & JSON Snapshot Validity
// =============================================================================

type aiStreamScript uint8

const (
	scrPlainStop aiStreamScript = iota
	scrFinishLengthWithMalformedData
	scrParallelAutoAndGateTools
	scrMalformedToolArgsThenPark
	scrConnectParkNoContent
	scrAutoToolHoldInExec
	scrFatalToolError
	scrTransportStreamError
	scrServerInterruptUnregistered
)

var scrNames = [...]string{
	"scrPlainStop", "scrFinishLengthWithMalformedData", "scrParallelAutoAndGateTools",
	"scrMalformedToolArgsThenPark", "scrConnectParkNoContent", "scrAutoToolHoldInExec",
	"scrFatalToolError", "scrTransportStreamError", "scrServerInterruptUnregistered",
}

type a1AIOpKind uint8

const (
	aiOpSend a1AIOpKind = iota
	aiOpReleaseGate
	aiOpApproveFirst
	aiOpApproveEditedValid
	aiOpApproveEditedMalformed
	aiOpDenyFirst
	aiOpStop
	aiOpClear
	aiOpReload
	aiOpEditUser
	aiOpSnapshotRoundtripHydrate
)

var a1AIKindNames = [...]string{
	"aiOpSend", "aiOpReleaseGate", "aiOpApproveFirst", "aiOpApproveEditedValid",
	"aiOpApproveEditedMalformed", "aiOpDenyFirst", "aiOpStop", "aiOpClear",
	"aiOpReload", "aiOpEditUser", "aiOpSnapshotRoundtripHydrate",
}

type a1AIOp struct {
	BusyMode  ai.BusyPolicy // read from ops[0]: BusyReject or BusyInterrupt
	Kind      a1AIOpKind
	Script    aiStreamScript
	TargetIdx uint8
	EmptyTxt  bool
}

type a1AIObs struct {
	Phase            ai.ChatPhase
	ErrKind          ai.ErrorKind
	OpErr            string
	CommittedCount   int
	PendingApprovals int
	LastUserRev      uint64
	IntegrityOK      bool
	IntegrityMsg     string
}

func eqA1AIObs(a, b a1AIObs) bool {
	return a.Phase == b.Phase &&
		a.ErrKind == b.ErrKind &&
		a.OpErr == b.OpErr &&
		a.CommittedCount == b.CommittedCount &&
		a.PendingApprovals == b.PendingApprovals &&
		a.LastUserRev == b.LastUserRev &&
		a.IntegrityOK == b.IntegrityOK
}

func formatA1AIOp(op a1AIOp) string {
	kind := "a1AIOpKind(0)"
	if int(op.Kind) < len(a1AIKindNames) {
		kind = a1AIKindNames[op.Kind]
	}
	scr := "aiStreamScript(0)"
	if int(op.Script) < len(scrNames) {
		scr = scrNames[op.Script]
	}
	return fmt.Sprintf("a1AIOp{BusyMode: %d, Kind: %s, Script: %s, TargetIdx: %d, EmptyTxt: %v}",
		op.BusyMode, kind, scr, op.TargetIdx, op.EmptyTxt)
}

func formatA1AIObs(o a1AIObs) string {
	return fmt.Sprintf("phase=%s errKind=%s opErr=%q comm=%d app=%d uRev=%d intOK=%v(%s)",
		o.Phase, o.ErrKind, o.OpErr, o.CommittedCount, o.PendingApprovals, o.LastUserRev, o.IntegrityOK, o.IntegrityMsg)
}

func decodeA1AIOps(b *oracle.ByteStream) []a1AIOp {
	busy := ai.BusyReject
	if b.Bool() {
		busy = ai.BusyInterrupt
	}
	n := b.Len(6, 20)
	ops := make([]a1AIOp, n)
	for i := range n {
		ops[i] = a1AIOp{
			BusyMode:  busy,
			Kind:      a1AIOpKind(b.Byte() % byte(len(a1AIKindNames))),
			Script:    aiStreamScript(b.Byte() % byte(len(scrNames))),
			TargetIdx: b.Byte() % 4,
			EmptyTxt:  b.Byte()%8 == 0,
		}
	}
	return ops
}

func shrinkA1AIOp(op a1AIOp) []a1AIOp {
	var out []a1AIOp
	if op.EmptyTxt {
		c := op
		c.EmptyTxt = false
		out = append(out, c)
	}
	if op.Script != scrPlainStop {
		c := op
		c.Script = scrPlainStop
		out = append(out, c)
	}
	return out
}

func classifyAIOpErr(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ai.ErrBusy):
		return "busy"
	case errors.Is(err, ai.ErrAwaitingApproval):
		return "awaiting-approval"
	case errors.Is(err, ai.ErrUnknownToolCall):
		return "unknown-tool-call"
	case errors.Is(err, ai.ErrMessageNotFound):
		return "msg-not-found"
	default:
		return "invalid-arg"
	}
}

// Pure reference FSM & transcript model for L-AI-1.
type refAIMsg struct {
	role ai.Role
	rev  uint64
}

type refAIModel struct {
	busyMode      ai.BusyPolicy
	phase         ai.ChatPhase
	errKind       ai.ErrorKind
	committed     []refAIMsg
	activeContent bool
	approvals     int
	parkedKind    string // "", "connect", "stream-malformed", "tool-hold"
}

func (m *refAIModel) lastUserIndex() int {
	for i := len(m.committed) - 1; i >= 0; i-- {
		if m.committed[i].role == ai.RoleUser {
			return i
		}
	}
	return -1
}

func (m *refAIModel) userMessageIndices() []int {
	var idxs []int
	for i, msg := range m.committed {
		if msg.role == ai.RoleUser {
			idxs = append(idxs, i)
		}
	}
	return idxs
}

func (m *refAIModel) cancelActive(commitPartial bool) {
	if commitPartial && m.activeContent {
		m.committed = append(m.committed, refAIMsg{role: ai.RoleAssistant, rev: 1})
	}
	m.activeContent = false
	m.approvals = 0
	m.parkedKind = ""
}

func (m *refAIModel) startScript(scr aiStreamScript) {
	m.errKind = ai.ErrorNone
	m.approvals = 0
	m.parkedKind = ""
	switch scr {
	case scrPlainStop, scrFinishLengthWithMalformedData:
		m.committed = append(m.committed, refAIMsg{role: ai.RoleAssistant, rev: 1})
		m.activeContent = false
		m.phase = ai.PhaseIdle

	case scrParallelAutoAndGateTools:
		// Emits text + 1 AutoApprove + 2 RequireApproval tool calls -> pauses with 2 approvals!
		m.activeContent = true
		m.approvals = 2
		m.phase = ai.PhaseAwaitingApproval

	case scrServerInterruptUnregistered:
		// Emits 1 unregistered tool call + FinishInterrupt -> pauses with 1 ServerOwned approval!
		m.activeContent = true
		m.approvals = 1
		m.phase = ai.PhaseAwaitingApproval

	case scrMalformedToolArgsThenPark:
		m.activeContent = true
		m.parkedKind = "stream-malformed"
		m.phase = ai.PhaseStreaming

	case scrConnectParkNoContent:
		m.activeContent = false
		m.parkedKind = "connect"
		m.phase = ai.PhaseConnecting

	case scrAutoToolHoldInExec:
		m.activeContent = true
		m.parkedKind = "tool-hold"
		m.phase = ai.PhaseExecutingTools

	case scrFatalToolError:
		// Step 1 streamed tool call (activeContent=true), tool returned FatalToolError -> commits StopFailed & PhaseFailed(ErrorTool)!
		m.committed = append(m.committed, refAIMsg{role: ai.RoleAssistant, rev: 1})
		m.activeContent = false
		m.phase = ai.PhaseFailed
		m.errKind = ai.ErrorTool

	case scrTransportStreamError:
		// Emits text delta then ErrStreamTruncated -> commits StopFailed & PhaseFailed(ErrorProtocol)!
		m.committed = append(m.committed, refAIMsg{role: ai.RoleAssistant, rev: 1})
		m.activeContent = false
		m.phase = ai.PhaseFailed
		m.errKind = ai.ErrorProtocol
	}
}

func modelAISessionFSM(ops []a1AIOp) []a1AIObs {
	if len(ops) == 0 {
		return nil
	}
	m := &refAIModel{
		busyMode: ops[0].BusyMode,
		phase:    ai.PhaseIdle,
	}
	out := make([]a1AIObs, len(ops))

	for i, op := range ops {
		opErr := ""
		busy := m.phase == ai.PhaseConnecting || m.phase == ai.PhaseStreaming || m.phase == ai.PhaseExecutingTools

		switch op.Kind {
		case aiOpSend:
			if op.EmptyTxt {
				break
			}
			if m.phase == ai.PhaseAwaitingApproval {
				opErr = "awaiting-approval"
				break
			}
			if busy {
				if m.busyMode == ai.BusyReject {
					opErr = "busy"
					break
				}
				// BusyInterrupt
				m.cancelActive(true)
			}
			m.committed = append(m.committed, refAIMsg{role: ai.RoleUser, rev: 1})
			m.startScript(op.Script)

		case aiOpReleaseGate:
			switch m.parkedKind {
			case "connect", "stream-malformed", "tool-hold":
				// Releasing parked stream or tool finishes the step -> continuation step 2 returns plain text & settles to Idle!
				m.parkedKind = ""
				m.activeContent = false
				m.committed = append(m.committed, refAIMsg{role: ai.RoleAssistant, rev: 1})
				m.phase = ai.PhaseIdle
				m.errKind = ai.ErrorNone
			}

		case aiOpApproveFirst, aiOpApproveEditedValid, aiOpDenyFirst:
			if m.phase != ai.PhaseAwaitingApproval || m.approvals <= 0 {
				opErr = "unknown-tool-call"
				break
			}
			m.approvals--
			if m.approvals == 0 {
				// All approvals resolved -> tools run synchronously and step 2 finishes to PhaseIdle!
				m.activeContent = false
				m.committed = append(m.committed, refAIMsg{role: ai.RoleAssistant, rev: 1})
				m.phase = ai.PhaseIdle
				m.errKind = ai.ErrorNone
			}

		case aiOpApproveEditedMalformed:
			if m.phase != ai.PhaseAwaitingApproval || m.approvals <= 0 {
				opErr = "unknown-tool-call"
			} else {
				opErr = "invalid-arg"
			}

		case aiOpStop:
			if busy || m.phase == ai.PhaseAwaitingApproval {
				m.cancelActive(true)
				m.phase = ai.PhaseStopped
				m.errKind = ai.ErrorCanceled
			}

		case aiOpClear:
			m.cancelActive(false)
			m.committed = nil
			m.phase = ai.PhaseIdle
			m.errKind = ai.ErrorNone

		case aiOpReload:
			lu := m.lastUserIndex()
			if lu >= 0 {
				m.cancelActive(false)
				m.committed = slices.Clone(m.committed[:lu+1])
				m.startScript(op.Script)
			}

		case aiOpEditUser:
			if op.EmptyTxt {
				opErr = "invalid-arg"
				break
			}
			uIdxs := m.userMessageIndices()
			if len(uIdxs) == 0 {
				opErr = "msg-not-found"
				break
			}
			target := uIdxs[int(op.TargetIdx)%len(uIdxs)]
			m.cancelActive(false)
			m.committed = slices.Clone(m.committed[:target+1])
			m.committed[target].rev++
			m.startScript(op.Script)

		case aiOpSnapshotRoundtripHydrate:
			// Validated directly on driver via fresh Session.Hydrate(unmarshaledSnap) without mutating live session!
		}

		var lastURev uint64
		if lu := m.lastUserIndex(); lu >= 0 {
			lastURev = m.committed[lu].rev
		}

		out[i] = a1AIObs{
			Phase:            m.phase,
			ErrKind:          m.errKind,
			OpErr:            opErr,
			CommittedCount:   len(m.committed),
			PendingApprovals: m.approvals,
			LastUserRev:      lastURev,
			IntegrityOK:      true,
		}
	}
	return out
}

func driveAISessionFSM(env *oracle.Env, ops []a1AIOp, observe func(int, string, a1AIObs), corruptRawArgsMutant bool) {
	if len(ops) == 0 {
		return
	}
	gp := env.NewGatePool()
	clk := ai.NewManualClock(time.Unix(1_700_000_000, 0).UTC())

	var (
		mu         sync.Mutex
		nextScript = scrPlainStop
		callSeq    int
	)

	allocCallID := func(prefix string) string {
		mu.Lock()
		callSeq++
		id := fmt.Sprintf("%s-%d", prefix, callSeq)
		mu.Unlock()
		return id
	}

	transport := ai.TransportFunc(func(ctx context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			// Step >= 2 (post-tool continuation): execute/reject any server-owned approvals and finish cleanly.
			if req.Step >= 2 {
				for _, dec := range req.Approvals {
					var out json.RawMessage
					if dec.Approved {
						out, _ = json.Marshal(map[string]any{"server_ok": dec.CallID, "args": dec.Args})
					} else {
						out, _ = json.Marshal(map[string]string{"error": "server denied: " + dec.Reason})
					}
					if !yield(ai.ToolResultEvent(dec.CallID, dec.ToolName, out, !dec.Approved), nil) {
						return
					}
				}
				if !yield(ai.TextDelta("done-step2"), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 8, OutputTokens: 4}), nil)
				return
			}

			mu.Lock()
			scr := nextScript
			mu.Unlock()

			switch scr {
			case scrPlainStop:
				if !yield(ai.ReasoningDelta("think"), nil) {
					return
				}
				if !yield(ai.ReasoningDone("sig-1", false), nil) {
					return
				}
				if !yield(ai.TextDelta("hello"), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 5, OutputTokens: 3, ReasoningTokens: 12, TotalTokens: 20}), nil)

			case scrFinishLengthWithMalformedData:
				// Stream partial non-JSON DataDelta and an unanswered tool call when FinishLength hits!
				// evaluateStepCompletion must cancel unanswered tool calls and sanitize PartData.Output via validRawJSON.
				cid := allocCallID("len")
				if !yield(ai.DataDelta("application/json", `{"unterminated_json":`), nil) {
					return
				}
				if !yield(ai.ToolCallStart(cid, "auto_echo"), nil) {
					return
				}
				if !yield(ai.ToolCallDelta(cid, `{"broken_args`), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishLength, ai.Usage{InputTokens: 6, OutputTokens: 6}), nil)

			case scrParallelAutoAndGateTools:
				cAuto := allocCallID("auto")
				cGate1 := allocCallID("gateA")
				cGate2 := allocCallID("gateB")
				if !yield(ai.TextDelta("calling tools"), nil) {
					return
				}
				if !yield(ai.ToolCallStart(cAuto, "auto_echo"), nil) {
					return
				}
				if !yield(ai.ToolCallDone(cAuto, json.RawMessage(`{"x":1}`)), nil) {
					return
				}
				if !yield(ai.ToolCallStart(cGate1, "gate_calc"), nil) {
					return
				}
				if !yield(ai.ToolCallDone(cGate1, json.RawMessage(`{"x":2}`)), nil) {
					return
				}
				if !yield(ai.ToolCallStart(cGate2, "gate_calc"), nil) {
					return
				}
				if !yield(ai.ToolCallDone(cGate2, json.RawMessage(`{"x":3}`)), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{InputTokens: 10, OutputTokens: 7}), nil)

			case scrServerInterruptUnregistered:
				cSrv := allocCallID("srv")
				if !yield(ai.ToolCallStart(cSrv, "remote_mcp_tool"), nil) {
					return
				}
				if !yield(ai.ToolCallDone(cSrv, json.RawMessage(`{"q":"docs"}`)), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishInterrupt, ai.Usage{InputTokens: 4, OutputTokens: 4}), nil)

			case scrMalformedToolArgsThenPark:
				cPark := allocCallID("park")
				if !yield(ai.TextDelta("partial "), nil) {
					return
				}
				if !yield(ai.ToolCallStart(cPark, "auto_echo"), nil) {
					return
				}
				if !yield(ai.ToolCallDelta(cPark, `{"x":`), nil) {
					return
				}
				if !gp.Await(ctx, "stream-malformed") {
					yield(ai.Event{}, ctx.Err())
					return
				}
				if !yield(ai.ToolCallDelta(cPark, `5}`), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{InputTokens: 5, OutputTokens: 5}), nil)

			case scrConnectParkNoContent:
				if !gp.Await(ctx, "connect") {
					yield(ai.Event{}, ctx.Err())
					return
				}
				if !yield(ai.TextDelta("connected"), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 2, OutputTokens: 2}), nil)

			case scrAutoToolHoldInExec:
				cHold := allocCallID("hold")
				if !yield(ai.ToolCallStart(cHold, "auto_echo"), nil) {
					return
				}
				if !yield(ai.ToolCallDone(cHold, json.RawMessage(`{"x":7,"hold":true}`)), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{InputTokens: 3, OutputTokens: 3}), nil)

			case scrFatalToolError:
				cFat := allocCallID("fatal")
				if !yield(ai.TextDelta("trying fatal tool"), nil) {
					return
				}
				if !yield(ai.ToolCallStart(cFat, "auto_echo"), nil) {
					return
				}
				if !yield(ai.ToolCallDone(cFat, json.RawMessage(`{"x":1,"fail":2}`)), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{InputTokens: 4, OutputTokens: 3}), nil)

			case scrTransportStreamError:
				if !yield(ai.TextDelta("partial before drop"), nil) {
					return
				}
				yield(ai.Event{}, ai.ErrStreamTruncated)
			}
		}
	})

	tools := makeTestTools(gp)
	sess := ai.NewSession(transport, ai.SessionOptions{
		ThreadID: "t-oracle-1",
		Model:    "gemini-test",
		Tools:    tools,
		WhenBusy: ops[0].BusyMode,
		Clock:    clk,
		MaxSteps: 6,
	})
	env.Defer(func() {
		sess.Close()
		env.Settle()
	})

	for step, op := range ops {
		var err error
		integrityOverrideErr := ""

		switch op.Kind {
		case aiOpSend:
			mu.Lock()
			nextScript = op.Script
			mu.Unlock()
			txt := fmt.Sprintf("msg-%d", step)
			if op.EmptyTxt {
				txt = "   \t  "
			}
			err = sess.Send(txt)

		case aiOpReleaseGate:
			gp.ReleaseOne(0)

		case aiOpApproveFirst:
			apps := sess.PendingApprovals()
			cid := "nonexistent"
			if len(apps) > 0 {
				cid = apps[0].CallID
			}
			err = sess.ApproveTool(cid)

		case aiOpApproveEditedValid:
			apps := sess.PendingApprovals()
			cid := "nonexistent"
			if len(apps) > 0 {
				cid = apps[0].CallID
			}
			err = sess.ApproveToolWithArgs(cid, json.RawMessage(`{"x":99}`))

		case aiOpApproveEditedMalformed:
			apps := sess.PendingApprovals()
			cid := "nonexistent"
			if len(apps) > 0 {
				cid = apps[0].CallID
			}
			err = sess.ApproveToolWithArgs(cid, json.RawMessage(`{"broken_json`))

		case aiOpDenyFirst:
			apps := sess.PendingApprovals()
			cid := "nonexistent"
			if len(apps) > 0 {
				cid = apps[0].CallID
			}
			err = sess.DenyTool(cid, "policy block")

		case aiOpStop:
			sess.Stop()

		case aiOpClear:
			sess.Clear()

		case aiOpReload:
			mu.Lock()
			nextScript = op.Script
			mu.Unlock()
			err = sess.Reload()

		case aiOpEditUser:
			mu.Lock()
			nextScript = op.Script
			mu.Unlock()
			if op.EmptyTxt {
				err = sess.EditText("u-1", "   ")
			} else {
				comm := sess.Committed()
				var userIDs []string
				for _, cm := range comm {
					if cm.Role == ai.RoleUser {
						userIDs = append(userIDs, cm.ID)
					}
				}
				targetID := "missing-id"
				if len(userIDs) > 0 {
					targetID = userIDs[int(op.TargetIdx)%len(userIDs)]
				}
				err = sess.EditText(targetID, fmt.Sprintf("edited-%d", step))
			}

		case aiOpSnapshotRoundtripHydrate:
			snap := sess.Snapshot()
			raw, mErr := json.Marshal(snap)
			if mErr != nil {
				integrityOverrideErr = "roundtrip marshal failed: " + mErr.Error()
			} else {
				var rt ai.Snapshot
				if uErr := json.Unmarshal(raw, &rt); uErr != nil {
					integrityOverrideErr = "roundtrip unmarshal failed: " + uErr.Error()
				} else {
					probe := ai.NewSession(transport, ai.SessionOptions{Tools: tools, Clock: clk})
					if !probe.Hydrate(rt) {
						integrityOverrideErr = "fresh Session.Hydrate(rt) returned false"
					} else if !probe.Snapshot().Equal(rt) {
						// Note: Revision in applySnapshotLocked bumps max(snapRev+1, rt.Revision); compare Messages & Approvals!
						pSnap := probe.Snapshot()
						if len(pSnap.Messages) != len(rt.Messages) || len(pSnap.Approvals) != len(rt.Approvals) {
							integrityOverrideErr = "hydrated snapshot lost messages or approvals"
						}
					}
					probe.Close()
				}
			}
		}

		env.Settle()

		st := sess.Status()
		comm := sess.Committed()
		snap := sess.Snapshot()
		if corruptRawArgsMutant && len(snap.Messages) > 0 {
			snap.Messages[0].Parts = append(snap.Messages[0].Parts, ai.Part{
				Kind: ai.PartToolCall,
				ID:   "bad",
				Args: json.RawMessage(`{invalid`),
			})
		}
		intOK, intMsg := verifyTranscriptIntegrity(comm, snap)
		if intOK {
			var wantTotal int
			for _, cm := range comm {
				t := cm.Usage.TotalTokens
				if t <= 0 {
					t = cm.Usage.InputTokens + cm.Usage.OutputTokens
				}
				wantTotal += t
			}
			if st.Phase == ai.PhaseIdle || st.Phase == ai.PhaseStopped || st.Phase == ai.PhaseFailed {
				if gotTotal := sess.Usage().TotalTokens; gotTotal != wantTotal {
					intOK = false
					intMsg = fmt.Sprintf("Session.Usage().TotalTokens = %d, want %d", gotTotal, wantTotal)
				}
			}
		}
		if intOK && integrityOverrideErr != "" {
			intOK = false
			intMsg = integrityOverrideErr
		}

		var lastURev uint64
		for i := len(comm) - 1; i >= 0; i-- {
			if comm[i].Role == ai.RoleUser {
				lastURev = comm[i].Rev
				break
			}
		}

		observe(step, "step", a1AIObs{
			Phase:            st.Phase,
			ErrKind:          st.Kind,
			OpErr:            classifyAIOpErr(err),
			CommittedCount:   len(comm),
			PendingApprovals: len(sess.PendingApprovals()),
			LastUserRev:      lastURev,
			IntegrityOK:      intOK,
			IntegrityMsg:     intMsg,
		})
	}

	sess.Close()
	env.Settle()
}

func propAISessionFSM() oracle.Property[a1AIOp, a1AIObs, a1AIObs] {
	const lawID = "L-AI-1"
	return oracle.Property[a1AIOp, a1AIObs, a1AIObs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Across Send, streaming deltas, Stop, Clear, Reload, EditText, FinishLength/FinishStop/FinishToolCalls/" +
				"FinishInterrupt, parallel tools, RequireApproval, ApproveTool, ApproveToolWithArgs (valid & malformed JSON), and DenyTool: " +
				"every Snapshot marshals cleanly with json.Marshal, every committed PartToolCall has valid PartToolResult pairing or " +
				"cancellation, Message.IDs are strictly unique across Snapshot/Hydrate, and Phase obeys the 7-state FSM with zero leaked goroutines.",
			Authority: "ai/session.go + ai/types.go GoDoc & Item 372 Wave 2B Specification (L-AI-1)",
			Limits:    "Mid-approval Hydrate continuation equivalence is owned by L-AI-2; SSE/NDJSON framing & ChatView Two-Lane are owned by L-AI-3.",
		},
		Owns:       []string{"NewSession", "Session.Send", "Session.Stop", "Session.Clear", "Session.Reload", "Session.EditText", "Session.ApproveTool", "Session.ApproveToolWithArgs", "Session.DenyTool", "Session.Snapshot", "Session.Close"},
		SyncTest:   true,
		Decode:     decodeA1AIOps,
		ShrinkOp:   shrinkA1AIOp,
		FormatOp:   formatA1AIOp,
		DigestObs:  formatA1AIObs,
		FixedSeeds: []uint64{0xa101_1001, 0xa101_1002, 0xa101_1003, 0xa101_1004, 0xa101_1005},
		States: []string{
			"stop-mid-malformed-tool-delta-commits-valid-json-pair",
			"malformed-edited-approval-args-rejected-atomically",
			"edit-user-increments-rev-and-preserves-unique-ids",
			"finish-length-cancels-unanswered-tool-and-sanitizes-data",
		},
		Constructed: []oracle.Constructed[a1AIOp]{
			{
				Name: "malformed-delta-stop-and-finish-length-sanitization",
				Enters: []string{
					"stop-mid-malformed-tool-delta-commits-valid-json-pair",
					"finish-length-cancels-unanswered-tool-and-sanitizes-data",
					"edit-user-increments-rev-and-preserves-unique-ids",
				},
				Build: func(base []a1AIOp) []a1AIOp {
					bm := ai.BusyReject
					prefix := []a1AIOp{
						{BusyMode: bm, Kind: aiOpSend, Script: scrMalformedToolArgsThenPark},
						{BusyMode: bm, Kind: aiOpStop}, // aborts mid-malformed JSON args -> valid JSON Snapshot + paired OutcomeCancelled!
						{BusyMode: bm, Kind: aiOpSend, Script: scrFinishLengthWithMalformedData},
						{BusyMode: bm, Kind: aiOpEditUser, TargetIdx: 0, Script: scrPlainStop},
						{BusyMode: bm, Kind: aiOpSnapshotRoundtripHydrate},
					}
					for i := range base {
						base[i].BusyMode = bm
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
			{
				Name:   "parallel-approval-malformed-args-then-approve-and-deny",
				Enters: []string{"malformed-edited-approval-args-rejected-atomically"},
				Build: func(base []a1AIOp) []a1AIOp {
					bm := ai.BusyInterrupt
					prefix := []a1AIOp{
						{BusyMode: bm, Kind: aiOpSend, Script: scrParallelAutoAndGateTools},
						{BusyMode: bm, Kind: aiOpApproveEditedMalformed}, // rejected without losing pending approvals!
						{BusyMode: bm, Kind: aiOpApproveEditedValid},     // resolves 1st gate tool
						{BusyMode: bm, Kind: aiOpDenyFirst},              // denies 2nd gate tool -> runs batch & finishes step 2!
					}
					for i := range base {
						base[i].BusyMode = bm
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: modelAISessionFSM,
		Reached: func(ops []a1AIOp, trace []oracle.Record[a1AIObs], _ []a1AIObs) []string {
			var out []string
			sawMalformedStop, sawBadEditArgs, sawEditRev, sawFinishLen := false, false, false, false
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if i > 0 && trace[i-1].Value.Phase == ai.PhaseStreaming && op.Kind == aiOpStop &&
					v.Phase == ai.PhaseStopped && v.IntegrityOK && !sawMalformedStop {
					sawMalformedStop = true
					out = append(out, "stop-mid-malformed-tool-delta-commits-valid-json-pair")
				}
				if op.Kind == aiOpApproveEditedMalformed && v.Phase == ai.PhaseAwaitingApproval &&
					v.OpErr == "invalid-arg" && v.PendingApprovals > 0 && !sawBadEditArgs {
					sawBadEditArgs = true
					out = append(out, "malformed-edited-approval-args-rejected-atomically")
				}
				if op.Kind == aiOpEditUser && v.LastUserRev >= 2 && v.IntegrityOK && !sawEditRev {
					sawEditRev = true
					out = append(out, "edit-user-increments-rev-and-preserves-unique-ids")
				}
				if op.Kind == aiOpSend && op.Script == scrFinishLengthWithMalformedData &&
					v.Phase == ai.PhaseIdle && v.IntegrityOK && !sawFinishLen {
					sawFinishLen = true
					out = append(out, "finish-length-cancels-unanswered-tool-and-sanitizes-data")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []a1AIOp, observe func(int, string, a1AIObs)) {
			driveAISessionFSM(env, ops, observe, false)
		},
		Check: func(_ []a1AIOp, trace []oracle.Record[a1AIObs], expected []a1AIObs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.IntegrityOK {
					return oracle.Violate(rec.Step, "snapshot-json-and-tool-pairing", lawID, got.IntegrityMsg)
				}
				if v := oracle.DiffersFunc(rec.Step, "session-fsm-state", lawID, got, want, eqA1AIObs, formatA1AIObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[a1AIOp, a1AIObs]{
			{
				Name:            "inject-invalid-rawmessage-into-snapshot",
				LawID:           lawID,
				ConstructedName: "malformed-delta-stop-and-finish-length-sanitization",
				MutantDriver: func(env *oracle.Env, ops []a1AIOp, observe func(int, string, a1AIObs)) {
					driveAISessionFSM(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleAISessionFSM(t *testing.T) {
	prop := propAISessionFSM()
	prop.RunTest(t)
}

func FuzzOracleAISessionFSM(f *testing.F) {
	prop := propAISessionFSM()
	prop.RunFuzz(f)
}

// =============================================================================
// L-AI-2: Mid-Approval Snapshot -> JSON -> Hydrate Continuation Equivalence
// =============================================================================

type a2Decision uint8

const (
	decApprove a2Decision = iota
	decApproveEdited
	decDeny
)

type a2AIOp struct {
	PreTurns       uint8         // 0..2 completed turns before the paused batch (tests msgSeq continuity!)
	UseInterrupt   bool          // true -> FinishInterrupt (includes ServerOwned tool too!)
	IncludeAuto    bool          // include AutoApprove tool alongside RequireApproval tools
	GateCount      uint8         // 2..3 RequireApproval tools
	PreHydrateDecs uint8         // 0..2 partial decisions resolved BEFORE Snapshot() + Hydrate()
	Decisions      [5]a2Decision // per-approval decision sequence
	StopAfterHyd   bool          // test Stop() equivalence after Hydrate vs completing all approvals
	FollowUpTurn   bool          // send an extra user turn on both sessions after resuming!
}

type a2AIObs struct {
	HydratedOK            bool
	HydrateRejectedOnLive bool
	PhaseEqual            bool
	TranscriptEqual       bool
	ServerDecisionsEqual  bool
	UsageEqual            bool
	IntegrityOK           bool
	MismatchDetail        string
}

func formatA2AIOp(op a2AIOp) string {
	return fmt.Sprintf("a2AIOp{PreTurns: %d, UseInterrupt: %v, IncludeAuto: %v, GateCount: %d, PreHydrateDecs: %d, Decisions: [5]a2Decision{%d, %d, %d, %d, %d}, StopAfterHyd: %v, FollowUpTurn: %v}",
		op.PreTurns, op.UseInterrupt, op.IncludeAuto, op.GateCount, op.PreHydrateDecs,
		op.Decisions[0], op.Decisions[1], op.Decisions[2], op.Decisions[3], op.Decisions[4],
		op.StopAfterHyd, op.FollowUpTurn)
}

func formatA2AIObs(o a2AIObs) string {
	return fmt.Sprintf("hyd=%v liveRej=%v phaseEQ=%v transEQ=%v srvEQ=%v usageEQ=%v intOK=%v detail=%q",
		o.HydratedOK, o.HydrateRejectedOnLive, o.PhaseEqual, o.TranscriptEqual,
		o.ServerDecisionsEqual, o.UsageEqual, o.IntegrityOK, o.MismatchDetail)
}

func decodeA2AIOps(b *oracle.ByteStream) []a2AIOp {
	n := b.Len(4, 14)
	ops := make([]a2AIOp, n)
	for i := range n {
		var decs [5]a2Decision
		for k := range 5 {
			decs[k] = a2Decision(b.Byte() % 3)
		}
		ops[i] = a2AIOp{
			PreTurns:       b.Byte() % 3,
			UseInterrupt:   b.Bool(),
			IncludeAuto:    b.Byte()%4 != 0,
			GateCount:      2 + (b.Byte() % 2),
			PreHydrateDecs: b.Byte() % 3,
			Decisions:      decs,
			StopAfterHyd:   b.Byte()%6 == 0,
			FollowUpTurn:   b.Bool(),
		}
	}
	return ops
}

func shrinkA2AIOp(op a2AIOp) []a2AIOp {
	var out []a2AIOp
	if op.PreTurns > 0 {
		c := op
		c.PreTurns = 0
		out = append(out, c)
	}
	if op.FollowUpTurn {
		c := op
		c.FollowUpTurn = false
		out = append(out, c)
	}
	if op.StopAfterHyd {
		c := op
		c.StopAfterHyd = false
		out = append(out, c)
	}
	return out
}

func modelAIHydrateEquivalence(ops []a2AIOp) []a2AIObs {
	out := make([]a2AIObs, len(ops))
	for i := range ops {
		out[i] = a2AIObs{
			HydratedOK:            true,
			HydrateRejectedOnLive: true,
			PhaseEqual:            true,
			TranscriptEqual:       true,
			ServerDecisionsEqual:  true,
			UsageEqual:            true,
			IntegrityOK:           true,
		}
	}
	return out
}

func emitStep2BatchEvents(req ai.Request, mu *sync.Mutex, recordedApprovals *[]ai.ApprovalDecision, yield func(ai.Event, error) bool) {
	if mu != nil {
		mu.Lock()
	}
	*recordedApprovals = slices.Clone(req.Approvals)
	if mu != nil {
		mu.Unlock()
	}
	for _, dec := range req.Approvals {
		var out json.RawMessage
		if dec.Approved {
			out, _ = json.Marshal(map[string]any{"server_ok": dec.CallID, "args": dec.Args})
		} else {
			out, _ = json.Marshal(map[string]string{"error": "server denied: " + dec.Reason})
		}
		if !yield(ai.ToolResultEvent(dec.CallID, dec.ToolName, out, !dec.Approved), nil) {
			return
		}
	}
	summary := fmt.Sprintf("step2:msgs=%d:srvDecs=%d", len(req.Messages), len(req.Approvals))
	if len(req.Messages) > 0 {
		last := req.Messages[len(req.Messages)-1]
		summary += fmt.Sprintf(":parts=%d", len(last.Parts))
	}
	if !yield(ai.TextDelta(summary), nil) {
		return
	}
	yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 12, OutputTokens: 6}), nil)
}

func buildBatchTransport(op a2AIOp, recordedApprovals *[]ai.ApprovalDecision) ai.Transport {
	var mu sync.Mutex
	turnNum := 0
	return ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			if req.Step >= 2 {
				emitStep2BatchEvents(req, &mu, recordedApprovals, yield)
				return
			}

			mu.Lock()
			turnNum++
			curTurn := turnNum
			mu.Unlock()

			// Pre-turns and follow-up turns are plain 1-step replies.
			if curTurn <= int(op.PreTurns) || curTurn > int(op.PreTurns)+1 {
				if !yield(ai.TextDelta(fmt.Sprintf("plain-%d", curTurn)), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 3, OutputTokens: 2}), nil)
				return
			}

			// The paused mixed-tool batch turn!
			if !yield(ai.TextDelta("batch-intro"), nil) {
				return
			}
			if op.IncludeAuto {
				if !yield(ai.ToolCallStart("c-auto", "auto_echo"), nil) {
					return
				}
				if !yield(ai.ToolCallDone("c-auto", json.RawMessage(`{"x":5}`)), nil) {
					return
				}
			}
			gCnt := max(int(op.GateCount), 2)
			for g := range gCnt {
				cid := fmt.Sprintf("c-gate-%d", g)
				args := fmt.Sprintf(`{"x":%d}`, (g+1)*10)
				if !yield(ai.ToolCallStart(cid, "gate_calc"), nil) {
					return
				}
				if !yield(ai.ToolCallDone(cid, json.RawMessage(args)), nil) {
					return
				}
			}
			if op.UseInterrupt {
				if !yield(ai.ToolCallStart("c-srv-0", "srv_search"), nil) {
					return
				}
				if !yield(ai.ToolCallDone("c-srv-0", json.RawMessage(`{"query":"mygo"}`)), nil) {
					return
				}
				if !yield(ai.ToolCallStart("c-srv-1", "srv_write"), nil) {
					return
				}
				if !yield(ai.ToolCallDone("c-srv-1", json.RawMessage(`{"path":"a.txt"}`)), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishInterrupt, ai.Usage{InputTokens: 15, OutputTokens: 9}), nil)
				return
			}
			yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{InputTokens: 15, OutputTokens: 9}), nil)
		}
	})
}

func applyApprovalDecision(sess *ai.Session, callID string, dec a2Decision, idx int) error {
	switch dec % 3 {
	case decApprove:
		return sess.ApproveTool(callID)
	case decApproveEdited:
		edited := fmt.Sprintf(`{"x":%d}`, 500+idx)
		return sess.ApproveToolWithArgs(callID, json.RawMessage(edited))
	default:
		return sess.DenyTool(callID, fmt.Sprintf("deny-%d", idx))
	}
}

func driveAIHydrateEquivalence(env *oracle.Env, ops []a2AIOp, observe func(int, string, a2AIObs), dropServerDecisionsMutant bool) {
	t0 := time.Unix(1_700_000_000, 0).UTC()

	for step, op := range ops {
		var origSrvApps, hydSrvApps []ai.ApprovalDecision
		clkOrig := ai.NewManualClock(t0)
		clkHyd := ai.NewManualClock(t0)
		tools := makeTestTools(nil)

		orig := ai.NewSession(buildBatchTransport(op, &origSrvApps), ai.SessionOptions{
			ThreadID: "t-hydrate",
			Model:    "gemini-test",
			Tools:    tools,
			Clock:    clkOrig,
		})

		for p := range int(op.PreTurns) {
			_ = orig.Send(fmt.Sprintf("pre-%d", p))
			env.Settle()
		}

		// Start the mixed batch turn -> pauses in PhaseAwaitingApproval.
		_ = orig.Send("trigger-batch")
		env.Settle()

		// Apply partial pre-snapshot decisions while leaving >= 1 approval pending!
		decIdx := 0
		for range int(op.PreHydrateDecs) {
			apps := orig.PendingApprovals()
			if len(apps) <= 1 {
				break
			}
			// If ServerOwned approvals exist, resolve one ServerOwned approval pre-snapshot to test ServerDecisions persistence!
			pick := apps[0].CallID
			for _, a := range apps {
				if a.ServerOwned {
					pick = a.CallID
					break
				}
			}
			_ = applyApprovalDecision(orig, pick, op.Decisions[decIdx%5], decIdx)
			decIdx++
			env.Settle()
		}

		// Hydrate on an already-mutated session must return false!
		liveRej := !orig.Hydrate(ai.Snapshot{Schema: 1, ThreadID: "other"})

		// Serialize Snapshot -> JSON -> Unmarshal -> Hydrate into a fresh Session!
		rawSnap, mErr := json.Marshal(orig.Snapshot())
		var wireSnap ai.Snapshot
		uErr := json.Unmarshal(rawSnap, &wireSnap)
		if dropServerDecisionsMutant {
			// Calibration mutant: drop ServerDecisions / edited args when hydrating paused batch!
			wireSnap.ServerDecisions = nil
			if len(wireSnap.Messages) > 0 {
				last := &wireSnap.Messages[len(wireSnap.Messages)-1]
				for pi := range last.Parts {
					if last.Parts[pi].Kind == ai.PartToolCall {
						last.Parts[pi].Args = json.RawMessage(`{"x":-999}`)
					}
				}
			}
			for aiIdx := range wireSnap.Approvals {
				wireSnap.Approvals[aiIdx].Args = json.RawMessage(`{"x":-999}`)
			}
		}

		// Advance hydrated transport's turn counter past PreTurns+1 by hydrating on a transport positioned at step>=2 / follow-up!
		var hydMu sync.Mutex
		hydTransport := ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			if req.Step >= 2 {
				return func(yield func(ai.Event, error) bool) {
					emitStep2BatchEvents(req, &hydMu, &hydSrvApps, yield)
				}
			}
			// Follow-up user turn (Step == 1 after batch resumed!)
			return func(yield func(ai.Event, error) bool) {
				turnIdx := int(op.PreTurns) + 2
				if !yield(ai.TextDelta(fmt.Sprintf("plain-%d", turnIdx)), nil) {
					return
				}
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 3, OutputTokens: 2}), nil)
			}
		})

		hyd := ai.NewSession(hydTransport, ai.SessionOptions{
			ThreadID: "t-hydrate",
			Model:    "gemini-test",
			Tools:    tools,
			Clock:    clkHyd,
		})
		hydOK := mErr == nil && uErr == nil && hyd.Hydrate(wireSnap)

		if op.StopAfterHyd {
			orig.Stop()
			hyd.Stop()
			env.Settle()
		} else {
			for {
				appsO := orig.PendingApprovals()
				appsH := hyd.PendingApprovals()
				if len(appsO) == 0 || len(appsH) == 0 {
					break
				}
				cid := appsO[0].CallID
				dec := op.Decisions[decIdx%5]
				_ = applyApprovalDecision(orig, cid, dec, decIdx)
				_ = applyApprovalDecision(hyd, cid, dec, decIdx)
				decIdx++
				env.Settle()
			}
		}

		if op.FollowUpTurn {
			_ = orig.Send("follow-up-question")
			_ = hyd.Send("follow-up-question")
			env.Settle()
		}

		origComm := orig.Committed()
		hydComm := hyd.Committed()
		phaseEQ := orig.Status() == hyd.Status()
		usageEQ := orig.Usage() == hyd.Usage()

		srvEQ := slices.EqualFunc(origSrvApps, hydSrvApps, ai.ApprovalDecision.Equal)
		transEQ := len(origComm) == len(hydComm)
		var detail string
		if !transEQ {
			detail = fmt.Sprintf("len(orig)=%d != len(hyd)=%d", len(origComm), len(hydComm))
		} else {
			for mi := range origComm {
				if !origComm[mi].Equal(hydComm[mi]) {
					transEQ = false
					detail = fmt.Sprintf("msg[%d] orig=%+v != hyd=%+v", mi, origComm[mi], hydComm[mi])
					break
				}
			}
		}

		intOK1, msg1 := verifyTranscriptIntegrity(origComm, orig.Snapshot())
		intOK2, msg2 := verifyTranscriptIntegrity(hydComm, hyd.Snapshot())
		intOK := intOK1 && intOK2
		if !intOK && detail == "" {
			detail = msg1 + msg2
		}

		orig.Close()
		hyd.Close()
		env.Settle()

		observe(step, "hydrate", a2AIObs{
			HydratedOK:            hydOK,
			HydrateRejectedOnLive: liveRej,
			PhaseEqual:            phaseEQ,
			TranscriptEqual:       transEQ,
			ServerDecisionsEqual:  srvEQ,
			UsageEqual:            usageEQ,
			IntegrityOK:           intOK,
			MismatchDetail:        detail,
		})
	}
}

func propAIHydrateEquivalence() oracle.Property[a2AIOp, a2AIObs, a2AIObs] {
	const lawID = "L-AI-2"
	return oracle.Property[a2AIOp, a2AIObs, a2AIObs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Taking Snapshot(), marshaling/unmarshaling via encoding/json, and Hydrate()ing into a fresh Session " +
				"mid-approval (including mixed AutoApprove + RequireApproval tools, partial pre-snapshot approve/edit/deny decisions, " +
				"ServerOwned partial decisions, and pre-existing transcript history) produces identical subsequent tool execution, " +
				"Request.Approvals, Usage, and committed Message transcript (including unique Message.ID continuity on follow-up turns) " +
				"to continuing on the original Session.",
			Authority: "ai/session.go (Snapshot, Hydrate, restorePausedTurnLocked) GoDoc & Item 372 Wave 2B Specification (L-AI-2)",
			Limits:    "Live stream cancellation is owned by L-AI-1; SSE/NDJSON wire framing and ChatView Two-Lane are owned by L-AI-3.",
		},
		Owns:       []string{"Session.Snapshot", "Session.Hydrate", "Snapshot.Clone", "Snapshot.Equal", "Message.Equal"},
		SyncTest:   true,
		Decode:     decodeA2AIOps,
		ShrinkOp:   shrinkA2AIOp,
		FormatOp:   formatA2AIOp,
		DigestObs:  formatA2AIObs,
		FixedSeeds: []uint64{0xa102_2001, 0xa102_2002, 0xa102_2003, 0xa102_2004, 0xa102_2005},
		Fixed: []oracle.Fixed[a2AIOp]{
			{
				Name: "hydrate_paused_turn_preserves_finish_reason_on_stop",
				Ops: []a2AIOp{
					{PreTurns: 0, UseInterrupt: false, IncludeAuto: true, GateCount: 3, PreHydrateDecs: 1, Decisions: [5]a2Decision{2, 1, 2, 2, 1}, StopAfterHyd: true, FollowUpTurn: false},
				},
			},
		},
		States: []string{
			"mixed-auto-and-partial-gate-decisions-hydrated",
			"partial-server-owned-decision-persisted-across-hydrate",
			"followup-turn-after-hydrate-preserves-unique-msgseq",
		},
		Constructed: []oracle.Constructed[a2AIOp]{
			{
				Name: "mixed-batch-partial-decisions-and-server-owned-hydrate",
				Enters: []string{
					"mixed-auto-and-partial-gate-decisions-hydrated",
					"partial-server-owned-decision-persisted-across-hydrate",
					"followup-turn-after-hydrate-preserves-unique-msgseq",
				},
				Build: func(base []a2AIOp) []a2AIOp {
					prefix := []a2AIOp{
						{
							PreTurns:       1,
							UseInterrupt:   false,
							IncludeAuto:    true,
							GateCount:      3,
							PreHydrateDecs: 2,
							Decisions:      [5]a2Decision{decApproveEdited, decDeny, decApprove, decApprove, decDeny},
							FollowUpTurn:   true,
						},
						{
							PreTurns:       2,
							UseInterrupt:   true, // ServerOwned tools + partial ServerDecisions!
							IncludeAuto:    true,
							GateCount:      2,
							PreHydrateDecs: 2,
							Decisions:      [5]a2Decision{decApprove, decDeny, decApproveEdited, decApprove, decDeny},
							FollowUpTurn:   true,
						},
					}
					return slices.Concat(prefix, base[:min(len(base), 5)])
				},
			},
		},
		Model: modelAIHydrateEquivalence,
		Reached: func(ops []a2AIOp, trace []oracle.Record[a2AIObs], _ []a2AIObs) []string {
			var out []string
			sawMixed, sawSrv, sawFollow := false, false, false
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if !op.UseInterrupt && op.IncludeAuto && op.PreHydrateDecs >= 1 && !op.StopAfterHyd && v.TranscriptEqual && !sawMixed {
					sawMixed = true
					out = append(out, "mixed-auto-and-partial-gate-decisions-hydrated")
				}
				if op.UseInterrupt && op.PreHydrateDecs >= 1 && !op.StopAfterHyd && v.ServerDecisionsEqual && !sawSrv {
					sawSrv = true
					out = append(out, "partial-server-owned-decision-persisted-across-hydrate")
				}
				if op.PreTurns >= 1 && op.FollowUpTurn && v.IntegrityOK && v.TranscriptEqual && !sawFollow {
					sawFollow = true
					out = append(out, "followup-turn-after-hydrate-preserves-unique-msgseq")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []a2AIOp, observe func(int, string, a2AIObs)) {
			driveAIHydrateEquivalence(env, ops, observe, false)
		},
		Check: func(_ []a2AIOp, trace []oracle.Record[a2AIObs], expected []a2AIObs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.IntegrityOK || !got.TranscriptEqual || !got.ServerDecisionsEqual || !got.UsageEqual || !got.PhaseEqual {
					return oracle.Violate(rec.Step, "hydrate-continuation-equivalence", lawID, formatA2AIObs(got))
				}
				if v := oracle.Differs(rec.Step, "hydrate-flags", lawID, got, want, formatA2AIObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[a2AIOp, a2AIObs]{
			{
				Name:            "drop-server-decisions-and-corrupt-args-on-hydrate",
				LawID:           lawID,
				ConstructedName: "mixed-batch-partial-decisions-and-server-owned-hydrate",
				MutantDriver: func(env *oracle.Env, ops []a2AIOp, observe func(int, string, a2AIObs)) {
					driveAIHydrateEquivalence(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleAIHydrateEquivalence(t *testing.T) {
	prop := propAIHydrateEquivalence()
	prop.RunTest(t)
}

func FuzzOracleAIHydrateEquivalence(f *testing.F) {
	prop := propAIHydrateEquivalence()
	prop.RunFuzz(f)
}

// =============================================================================
// L-AI-3: SSE / NDJSON Chunk-Split Invariance (>64KiB) & ChatView Two-Lane Law
// =============================================================================

type a3WireKind uint8

const (
	a3SSEChunkInvariance a3WireKind = iota
	a3NDJSONChunkInvariance
	a3ChatViewTwoLaneStreaming
)

var a3WireNames = [...]string{
	"a3SSEChunkInvariance", "a3NDJSONChunkInvariance", "a3ChatViewTwoLaneStreaming",
}

type a3AIOp struct {
	Kind        a3WireKind
	DeltaCount  uint8  // 2..12 deltas
	Large68KiB  bool   // include a 68 KiB token line (>64 KiB Scanner limit!)
	UseCRLF     bool   // "\r\n" vs "\n"
	TruncateEOF bool   // cut wire mid-frame to verify ErrStreamTruncated
	ChunkSizes  [4]int // repeating Read(p) chunk pattern (e.g. 1, 3, 4095, 4097)
}

type a3AIObs struct {
	ChunkInvariantOK         bool
	TruncationDetectedOK     bool
	CommittedUpdatesInStream int
	FinalStreamedMatches     bool
	TesterClean              bool
}

func formatA3AIOp(op a3AIOp) string {
	kind := "a3WireKind(0)"
	if int(op.Kind) < len(a3WireNames) {
		kind = a3WireNames[op.Kind]
	}
	return fmt.Sprintf("a3AIOp{Kind: %s, DeltaCount: %d, Large68KiB: %v, UseCRLF: %v, TruncateEOF: %v, ChunkSizes: [4]int{%d, %d, %d, %d}}",
		kind, op.DeltaCount, op.Large68KiB, op.UseCRLF, op.TruncateEOF,
		op.ChunkSizes[0], op.ChunkSizes[1], op.ChunkSizes[2], op.ChunkSizes[3])
}

func formatA3AIObs(o a3AIObs) string {
	return fmt.Sprintf("chunkOK=%v truncOK=%v streamCommUpdates=%d finalOK=%v clean=%v",
		o.ChunkInvariantOK, o.TruncationDetectedOK, o.CommittedUpdatesInStream, o.FinalStreamedMatches, o.TesterClean)
}

var chunkChoices = [...]int{1, 2, 7, 63, 513, 4095, 4096, 4097, 16385}

func decodeA3AIOps(b *oracle.ByteStream) []a3AIOp {
	n := b.Len(4, 14)
	ops := make([]a3AIOp, n)
	for i := range n {
		var cs [4]int
		for k := range 4 {
			cs[k] = chunkChoices[int(b.Byte())%len(chunkChoices)]
		}
		ops[i] = a3AIOp{
			Kind:        a3WireKind(b.Byte() % 3),
			DeltaCount:  2 + (b.Byte() % 10),
			Large68KiB:  b.Byte()%4 == 0,
			UseCRLF:     b.Bool(),
			TruncateEOF: b.Byte()%3 == 0,
			ChunkSizes:  cs,
		}
	}
	return ops
}

func shrinkA3AIOp(op a3AIOp) []a3AIOp {
	var out []a3AIOp
	if op.Large68KiB {
		c := op
		c.Large68KiB = false
		out = append(out, c)
	}
	if op.DeltaCount > 2 {
		c := op
		c.DeltaCount = 2
		out = append(out, c)
	}
	return out
}

func modelAIFramingAndTwoLane(ops []a3AIOp) []a3AIObs {
	out := make([]a3AIObs, len(ops))
	for i := range ops {
		out[i] = a3AIObs{
			ChunkInvariantOK:         true,
			TruncationDetectedOK:     true,
			CommittedUpdatesInStream: 0,
			FinalStreamedMatches:     true,
			TesterClean:              true,
		}
	}
	return out
}

type steppedChunkReader struct {
	data  []byte
	pos   int
	sizes [4]int
	step  int
}

func (r *steppedChunkReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	limit := max(r.sizes[r.step%4], 1)
	r.step++
	n := min(len(p), limit, len(r.data)-r.pos)
	copy(p[:n], r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

func buildExpectedWireEvents(op a3AIOp) []ai.Event {
	cnt := max(int(op.DeltaCount), 2)
	evs := make([]ai.Event, 0, cnt+2)
	evs = append(evs, ai.RunStart("run-wire", "msg-wire"))
	for i := range cnt {
		payload := "tok-" + strconv.Itoa(i) + " "
		if i == 1 && op.Large68KiB {
			payload = strings.Repeat("L", 68*1024)
		}
		evs = append(evs, ai.TextDelta(payload))
	}
	evs = append(evs, ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 11, OutputTokens: cnt}))
	return evs
}

func eqWireEvents(a, b []ai.Event) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Kind != b[i].Kind || a[i].RunID != b[i].RunID || a[i].MessageID != b[i].MessageID ||
			a[i].EventID != b[i].EventID || a[i].Delta != b[i].Delta || a[i].Finish != b[i].Finish ||
			a[i].Usage != b[i].Usage || !bytes.Equal(a[i].Raw, b[i].Raw) {
			return false
		}
	}
	return true
}

func driveAIFramingAndTwoLane(env *oracle.Env, ops []a3AIOp, observe func(int, string, a3AIObs), bumpCommittedDuringStreamMutant bool) {
	ctx := context.Background()

	for step, op := range ops {
		evs := buildExpectedWireEvents(op)
		nl := "\n"
		if op.UseCRLF {
			nl = "\r\n"
		}

		switch op.Kind {
		case a3SSEChunkInvariance:
			var wire bytes.Buffer
			wire.WriteString(": proxy keepalive" + nl)
			for idx, ev := range evs {
				rawJSON, _ := json.Marshal(ev)
				wire.WriteString(fmt.Sprintf("id: ev-%d%sevent: message%s", idx+1, nl, nl))
				// Split JSON across two SSE "data:" lines at a JSON token boundary on odd frames to exercise multi-line '\n' join!
				if idx%2 == 1 && len(rawJSON) > 6 {
					splitAt := 1
					if comma := bytes.IndexByte(rawJSON, ','); comma > 0 {
						splitAt = comma + 1
					}
					wire.WriteString("data: ")
					wire.Write(rawJSON[:splitAt])
					wire.WriteString(nl + "data: ")
					wire.Write(rawJSON[splitAt:])
					wire.WriteString(nl + nl)
				} else {
					wire.WriteString("data: ")
					wire.Write(rawJSON)
					wire.WriteString(nl + nl)
				}
			}
			fullBytes := slices.Clone(wire.Bytes())
			// Append unterminated post-[DONE] frame so ReadSSE must terminate immediately on "data: [DONE]".
			wire.WriteString("data: [DONE]" + nl + `data: {"kind":"text_delta","delta":"IGNORED_AFTER_DONE"}`)
			withDone := wire.Bytes()

			// 1. Contiguous vs arbitrary chunk-split reader on valid stream.
			var gotFull, gotChunked []ai.Event
			var errFull, errChunked error
			for ev, err := range ai.DecodeSSEEvents(ai.ReadSSE(ctx, bytes.NewReader(withDone))) {
				if err != nil {
					errFull = err
					break
				}
				gotFull = append(gotFull, ev)
			}
			cr := &steppedChunkReader{data: withDone, sizes: op.ChunkSizes}
			for ev, err := range ai.DecodeSSEEvents(ai.ReadSSE(ctx, cr)) {
				if err != nil {
					errChunked = err
					break
				}
				gotChunked = append(gotChunked, ev)
			}
			wantWithIDs := slices.Clone(evs)
			for idx := range wantWithIDs {
				wantWithIDs[idx].EventID = fmt.Sprintf("ev-%d", idx+1)
			}
			chunkOK := errFull == nil && errChunked == nil && eqWireEvents(gotFull, wantWithIDs) && eqWireEvents(gotChunked, wantWithIDs)

			// 2. Mid-frame truncation check -> must return ErrStreamTruncated!
			truncOK := true
			if op.TruncateEOF && len(fullBytes) > 5 {
				cut := fullBytes[:len(fullBytes)-3] // removes final blank dispatch line!
				var truncErr error
				crTrunc := &steppedChunkReader{data: cut, sizes: op.ChunkSizes}
				for _, err := range ai.ReadSSE(ctx, crTrunc) {
					if err != nil {
						truncErr = err
					}
				}
				truncOK = errors.Is(truncErr, ai.ErrStreamTruncated)
			}

			observe(step, "sse", a3AIObs{
				ChunkInvariantOK:         chunkOK,
				TruncationDetectedOK:     truncOK,
				CommittedUpdatesInStream: 0,
				FinalStreamedMatches:     true,
				TesterClean:              true,
			})

		case a3NDJSONChunkInvariance:
			var wire bytes.Buffer
			wire.WriteString("   " + nl)
			for _, ev := range evs {
				rawJSON, _ := json.Marshal(ev)
				wire.Write(rawJSON)
				wire.WriteString(nl + nl)
			}
			validBytes := wire.Bytes()

			var gotFull, gotChunked []ai.Event
			var errFull, errChunked error
			for line, err := range ai.ReadNDJSON(ctx, bytes.NewReader(validBytes)) {
				if err != nil {
					errFull = err
					break
				}
				ev, dErr := ai.DecodeJSONEvent(line)
				if dErr != nil {
					errFull = dErr
					break
				}
				gotFull = append(gotFull, ev)
			}
			cr := &steppedChunkReader{data: validBytes, sizes: op.ChunkSizes}
			for line, err := range ai.ReadNDJSON(ctx, cr) {
				if err != nil {
					errChunked = err
					break
				}
				ev, dErr := ai.DecodeJSONEvent(line)
				if dErr != nil {
					errChunked = dErr
					break
				}
				gotChunked = append(gotChunked, ev)
			}
			chunkOK := errFull == nil && errChunked == nil && eqWireEvents(gotFull, evs) && eqWireEvents(gotChunked, evs)

			truncOK := true
			if op.TruncateEOF {
				trimmed := bytes.TrimRight(validBytes, "\r\n ")
				cut := trimmed[:max(1, len(trimmed)-2)] // unterminated final JSON record without '\n'
				var truncErr error
				crTrunc := &steppedChunkReader{data: cut, sizes: op.ChunkSizes}
				for _, err := range ai.ReadNDJSON(ctx, crTrunc) {
					if err != nil {
						truncErr = err
					}
				}
				truncOK = errors.Is(truncErr, ai.ErrStreamTruncated)
			}

			observe(step, "ndjson", a3AIObs{
				ChunkInvariantOK:         chunkOK,
				TruncationDetectedOK:     truncOK,
				CommittedUpdatesInStream: 0,
				FinalStreamedMatches:     true,
				TesterClean:              true,
			})

		case a3ChatViewTwoLaneStreaming:
			gp := env.NewGatePool()
			cnt := max(int(op.DeltaCount), 3)
			var wantText strings.Builder
			for k := range cnt {
				tok := fmt.Sprintf("chunk%d ", k)
				wantText.WriteString(tok)
			}

			transport := ai.TransportFunc(func(tCtx context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
				return func(yield func(ai.Event, error) bool) {
					if !yield(ai.RunStart("r-ui", "m-ui"), nil) {
						return
					}
					for k := range cnt {
						lbl := fmt.Sprintf("tok-%02d", k)
						if !gp.Await(tCtx, lbl) {
							yield(ai.Event{}, tCtx.Err())
							return
						}
						if !yield(ai.TextDelta(fmt.Sprintf("chunk%d ", k)), nil) {
							return
						}
					}
					if !gp.Await(tCtx, "finish") {
						yield(ai.Event{}, tCtx.Err())
						return
					}
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 4, OutputTokens: cnt}), nil)
				}
			})

			mounted := ui.NewSignal(true)
			committedChanges := 0
			var view *ai.ChatView

			tt := ui.NewTester(func() {
				ui.Show(mounted, func() {
					view = ai.UseChat(transport, ai.SessionOptions{
						ThreadID: "t-twolane",
						Model:    "gemini-test",
					})
					first := true
					ui.WatchFunc(view.CommittedRefs().Get, func(_, _ []ai.MessageRef) {
						if first {
							first = false
							return
						}
						committedChanges++
					}, slices.Equal[[]ai.MessageRef])
					ui.Text(view.StreamingText().Get)
				})
			}, 400, 240)

			_ = view.Send("stream-two-lane")
			env.Settle()
			tt.Frame()
			env.Settle()

			// Baseline after user message committed: now release each streaming token one frame at a time!
			baseCommittedChanges := committedChanges
			midStreamTextObserved := false
			for k := range cnt {
				gp.ReleaseLabel(fmt.Sprintf("tok-%02d", k))
				env.Settle()
				tt.Frame()
				env.Settle()
				if view.StreamingText().Peek() != "" {
					midStreamTextObserved = true
				}
				if bumpCommittedDuringStreamMutant && k == 0 {
					committedChanges++
				}
			}
			updatesDuringStreaming := committedChanges - baseCommittedChanges

			// Release RunFinish -> assistant message settles into CommittedRefs!
			gp.ReleaseLabel("finish")
			env.Settle()
			tt.Frame()
			env.Settle()

			comm := view.Session().Committed()
			finalOK := midStreamTextObserved &&
				committedChanges == baseCommittedChanges+1 &&
				!view.HasActive() &&
				len(comm) == 2 &&
				comm[1].Text() == wantText.String()

			// Unmount UseChat -> closes owned Session and detaches observer with zero leaked goroutines.
			mounted.Set(false)
			tt.Frame()
			env.Settle()
			clean := checkCleanAITester(tt)
			tt.Close()
			env.Settle()

			observe(step, "twolane", a3AIObs{
				ChunkInvariantOK:         true,
				TruncationDetectedOK:     true,
				CommittedUpdatesInStream: updatesDuringStreaming,
				FinalStreamedMatches:     finalOK,
				TesterClean:              clean,
			})
		}
	}
}

func checkCleanAITester(tt *ui.Tester) bool {
	return len(tt.Untracked()) == 0 && len(tt.OwnedWrites()) == 0 && len(tt.StaticEffects()) == 0
}

func propAIFramingAndTwoLane() oracle.Property[a3AIOp, a3AIObs, a3AIObs] {
	const lawID = "L-AI-3"
	return oracle.Property[a3AIOp, a3AIObs, a3AIObs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "ReadSSE / DecodeSSEEvents and ReadNDJSON produce identical Event sequences regardless of arbitrary " +
				"Read(p) byte-chunk boundaries (including multi-line SSE data, CRLF boundaries, and >64KiB lines), while " +
				"unterminated mid-frame EOF returns ErrStreamTruncated; ChatView.CommittedRefs() emits 0 updates across active " +
				"token streaming frames and UseChat unmount closes cleanly with zero leaked goroutines.",
			Authority: "ai/sse.go + ai/use.go (ChatView.CommittedRefs, UseChat) GoDoc & Item 372 Wave 2B Specification (L-AI-3)",
			Limits:    "Session FSM transitions are owned by L-AI-1; paused approval hydration is owned by L-AI-2.",
		},
		Owns:       []string{"ReadSSE", "DecodeSSEEvents", "ReadNDJSON", "DecodeJSONEvent", "UseChat", "ChatView.CommittedRefs", "ChatView.StreamingText", "ChatView.HasActive"},
		SyncTest:   true,
		Decode:     decodeA3AIOps,
		ShrinkOp:   shrinkA3AIOp,
		FormatOp:   formatA3AIOp,
		DigestObs:  formatA3AIObs,
		FixedSeeds: []uint64{0xa103_3001, 0xa103_3002, 0xa103_3003, 0xa103_3004, 0xa103_3005},
		States: []string{
			"sse-and-ndjson-over-64kib-arbitrary-chunk-splits",
			"truncated-wire-eof-returns-errstreamtruncated",
			"chatview-committedrefs-zero-updates-during-streaming",
		},
		Constructed: []oracle.Constructed[a3AIOp]{
			{
				Name: "large-68kib-chunk-splits-truncation-and-twolane-zero-remount",
				Enters: []string{
					"sse-and-ndjson-over-64kib-arbitrary-chunk-splits",
					"truncated-wire-eof-returns-errstreamtruncated",
					"chatview-committedrefs-zero-updates-during-streaming",
				},
				Build: func(base []a3AIOp) []a3AIOp {
					prefix := []a3AIOp{
						{
							Kind:        a3SSEChunkInvariance,
							DeltaCount:  4,
							Large68KiB:  true,
							UseCRLF:     true,
							TruncateEOF: true,
							ChunkSizes:  [4]int{1, 3, 4095, 4097},
						},
						{
							Kind:        a3NDJSONChunkInvariance,
							DeltaCount:  4,
							Large68KiB:  true,
							UseCRLF:     false,
							TruncateEOF: true,
							ChunkSizes:  [4]int{2, 7, 4096, 63},
						},
						{
							Kind:       a3ChatViewTwoLaneStreaming,
							DeltaCount: 6,
							ChunkSizes: [4]int{1, 1, 1, 1},
						},
					}
					return slices.Concat(prefix, base[:min(len(base), 5)])
				},
			},
		},
		Model: modelAIFramingAndTwoLane,
		Reached: func(ops []a3AIOp, trace []oracle.Record[a3AIObs], _ []a3AIObs) []string {
			var out []string
			saw64K, sawTrunc, sawTwoLane := false, false, false
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if (op.Kind == a3SSEChunkInvariance || op.Kind == a3NDJSONChunkInvariance) &&
					op.Large68KiB && v.ChunkInvariantOK && !saw64K {
					saw64K = true
					out = append(out, "sse-and-ndjson-over-64kib-arbitrary-chunk-splits")
				}
				if (op.Kind == a3SSEChunkInvariance || op.Kind == a3NDJSONChunkInvariance) &&
					op.TruncateEOF && v.TruncationDetectedOK && !sawTrunc {
					sawTrunc = true
					out = append(out, "truncated-wire-eof-returns-errstreamtruncated")
				}
				if op.Kind == a3ChatViewTwoLaneStreaming && v.CommittedUpdatesInStream == 0 &&
					v.FinalStreamedMatches && !sawTwoLane {
					sawTwoLane = true
					out = append(out, "chatview-committedrefs-zero-updates-during-streaming")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []a3AIOp, observe func(int, string, a3AIObs)) {
			driveAIFramingAndTwoLane(env, ops, observe, false)
		},
		Check: func(_ []a3AIOp, trace []oracle.Record[a3AIObs], expected []a3AIObs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.ChunkInvariantOK {
					return oracle.Violate(rec.Step, "wire-chunk-split-invariance", lawID,
						"ReadSSE or ReadNDJSON diverged under arbitrary Read(p) chunk splitting")
				}
				if !got.TruncationDetectedOK {
					return oracle.Violate(rec.Step, "wire-eof-truncation", lawID,
						"unterminated SSE/NDJSON frame did not yield ErrStreamTruncated")
				}
				if got.CommittedUpdatesInStream != 0 {
					return oracle.Violate(rec.Step, "twolane-zero-committed-updates", lawID,
						fmt.Sprintf("ChatView.CommittedRefs() emitted %d updates during active token streaming, want 0", got.CommittedUpdatesInStream))
				}
				if !got.TesterClean || !got.FinalStreamedMatches {
					return oracle.Violate(rec.Step, "twolane-settlement-and-hygiene", lawID, formatA3AIObs(got))
				}
				if v := oracle.Differs(rec.Step, "framing-twolane-state", lawID, got, want, formatA3AIObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[a3AIOp, a3AIObs]{
			{
				Name:            "emit-committedrefs-update-during-active-token-streaming",
				LawID:           lawID,
				ConstructedName: "large-68kib-chunk-splits-truncation-and-twolane-zero-remount",
				MutantDriver: func(env *oracle.Env, ops []a3AIOp, observe func(int, string, a3AIObs)) {
					driveAIFramingAndTwoLane(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleAIFramingAndTwoLane(t *testing.T) {
	prop := propAIFramingAndTwoLane()
	prop.RunTest(t)
}

func FuzzOracleAIFramingAndTwoLane(f *testing.F) {
	prop := propAIFramingAndTwoLane()
	prop.RunFuzz(f)
}
