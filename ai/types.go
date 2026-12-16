package ai

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Role identifies the author of a [Message].
type Role uint8

const (
	RoleSystem Role = iota
	RoleUser
	RoleAssistant
)

func (r Role) String() string {
	switch r {
	case RoleSystem:
		return "system"
	case RoleUser:
		return "user"
	case RoleAssistant:
		return "assistant"
	default:
		return "unknown"
	}
}

func (r Role) MarshalJSON() ([]byte, error) {
	return json.Marshal(r.String())
}

func (r *Role) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		var n uint8
		if nErr := json.Unmarshal(data, &n); nErr != nil {
			return err
		}
		*r = Role(n)
		return nil
	}
	switch s {
	case "system":
		*r = RoleSystem
	case "user":
		*r = RoleUser
	case "assistant":
		*r = RoleAssistant
	default:
		*r = RoleUser
	}
	return nil
}

// ChatPhase represents the mutually exclusive lifecycle state of a [Session].
type ChatPhase uint8

const (
	PhaseIdle ChatPhase = iota
	PhaseConnecting
	PhaseStreaming
	PhaseAwaitingApproval
	PhaseExecutingTools
	PhaseStopped
	PhaseFailed
)

func (p ChatPhase) String() string {
	switch p {
	case PhaseIdle:
		return "Idle"
	case PhaseConnecting:
		return "Connecting"
	case PhaseStreaming:
		return "Streaming"
	case PhaseAwaitingApproval:
		return "AwaitingApproval"
	case PhaseExecutingTools:
		return "ExecutingTools"
	case PhaseStopped:
		return "Stopped"
	case PhaseFailed:
		return "Failed"
	default:
		return "Unknown"
	}
}

// ErrorKind classifies the failure or cancellation origin on [ChatStatus].
type ErrorKind uint8

const (
	ErrorNone ErrorKind = iota
	ErrorTransport
	ErrorProtocol
	ErrorTool
	ErrorMaxSteps
	ErrorCanceled
)

func (k ErrorKind) String() string {
	switch k {
	case ErrorNone:
		return "None"
	case ErrorTransport:
		return "Transport"
	case ErrorProtocol:
		return "Protocol"
	case ErrorTool:
		return "Tool"
	case ErrorMaxSteps:
		return "MaxSteps"
	case ErrorCanceled:
		return "Canceled"
	default:
		return "Unknown"
	}
}

// ChatStatus is the single atomic comparable state stored in reactive signals,
// preventing intermediate tearing between phase, agent-loop step, and error metadata.
type ChatStatus struct {
	Phase ChatPhase
	Kind  ErrorKind
	Msg   string
	Step  int // 1-based agent loop iteration while active; 0 when Idle
}

// Busy reports whether a network stream or client tool execution is in progress.
func (s ChatStatus) Busy() bool {
	return s.Phase == PhaseConnecting || s.Phase == PhaseStreaming || s.Phase == PhaseExecutingTools
}

// CanSend reports whether the session accepts an immediate new message without queueing or interrupting.
func (s ChatStatus) CanSend() bool {
	return !s.Busy() && s.Phase != PhaseAwaitingApproval
}

// CanStop reports whether an active run or pending approval pause can be aborted.
func (s ChatStatus) CanStop() bool {
	return s.Busy() || s.Phase == PhaseAwaitingApproval
}

// PartKind discriminates the payload of a [Part] inside [Message.Parts].
type PartKind uint8

const (
	PartText PartKind = iota + 1
	PartReasoning
	PartToolCall
	PartToolResult
	PartData
	PartSource
	PartAttachment
)

func (k PartKind) String() string {
	switch k {
	case PartText:
		return "text"
	case PartReasoning:
		return "reasoning"
	case PartToolCall:
		return "tool_call"
	case PartToolResult:
		return "tool_result"
	case PartData:
		return "data"
	case PartSource:
		return "source"
	case PartAttachment:
		return "attachment"
	default:
		return "unknown"
	}
}

// ToolState tracks the lifecycle of a [PartToolCall].
type ToolState uint8

const (
	ToolStreamingArgs ToolState = iota + 1
	ToolArgsReady
	ToolAwaitingApproval
	ToolRunning
	ToolSucceeded
	ToolFailed
)

func (s ToolState) String() string {
	switch s {
	case ToolStreamingArgs:
		return "StreamingArgs"
	case ToolArgsReady:
		return "ArgsReady"
	case ToolAwaitingApproval:
		return "AwaitingApproval"
	case ToolRunning:
		return "Running"
	case ToolSucceeded:
		return "Succeeded"
	case ToolFailed:
		return "Failed"
	default:
		return "Unknown"
	}
}

// ToolOutcome records why a completed or failed tool call settled.
type ToolOutcome uint8

const (
	OutcomePending ToolOutcome = iota
	OutcomeOK
	OutcomeError
	OutcomeDenied
	OutcomeCancelled
)

func (o ToolOutcome) String() string {
	switch o {
	case OutcomePending:
		return "Pending"
	case OutcomeOK:
		return "OK"
	case OutcomeError:
		return "Error"
	case OutcomeDenied:
		return "Denied"
	case OutcomeCancelled:
		return "Cancelled"
	default:
		return "Unknown"
	}
}

// FinishReason reports why a model generation step terminated.
type FinishReason uint8

const (
	FinishStop FinishReason = iota
	FinishToolCalls
	FinishLength
	FinishContentFilter
	FinishInterrupt
)

func (f FinishReason) String() string {
	switch f {
	case FinishStop:
		return "stop"
	case FinishToolCalls:
		return "tool_calls"
	case FinishLength:
		return "length"
	case FinishContentFilter:
		return "content_filter"
	case FinishInterrupt:
		return "interrupt"
	default:
		return "unknown"
	}
}

func (f FinishReason) MarshalJSON() ([]byte, error) {
	return json.Marshal(f.String())
}

func (f *FinishReason) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		var n uint8
		if nErr := json.Unmarshal(data, &n); nErr != nil {
			return err
		}
		*f = FinishReason(n)
		return nil
	}
	*f = parseFinishReasonString(s)
	return nil
}

// StopReason records whether a committed assistant [Message] settled nominally, aborted, or failed.
type StopReason uint8

const (
	StopNominal StopReason = iota
	StopAborted
	StopFailed
)

func (r StopReason) String() string {
	switch r {
	case StopNominal:
		return "nominal"
	case StopAborted:
		return "aborted"
	case StopFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// Usage tracks per-message and cumulative session token consumption.
type Usage struct {
	InputTokens     int `json:"input_tokens,omitempty"`
	OutputTokens    int `json:"output_tokens,omitempty"`
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
	CachedTokens    int `json:"cached_tokens,omitempty"`
	TotalTokens     int `json:"total_tokens,omitempty"`
}

func effectiveTotalTokens(u Usage) int {
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.InputTokens + u.OutputTokens
}

// Add returns the component-wise sum of u and other.
func (u Usage) Add(other Usage) Usage {
	return Usage{
		InputTokens:     u.InputTokens + other.InputTokens,
		OutputTokens:    u.OutputTokens + other.OutputTokens,
		ReasoningTokens: u.ReasoningTokens + other.ReasoningTokens,
		CachedTokens:    u.CachedTokens + other.CachedTokens,
		TotalTokens:     effectiveTotalTokens(u) + effectiveTotalTokens(other),
	}
}

// Part is an element of [Message.Parts] discriminated by [Part.Kind].
type Part struct {
	Kind      PartKind        `json:"kind"`
	ID        string          `json:"id,omitempty"`
	Text      string          `json:"text,omitempty"`
	Title     string          `json:"title,omitempty"`
	URL       string          `json:"url,omitempty"`
	MediaType string          `json:"media_type,omitempty"`
	Data      []byte          `json:"data,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Redacted  bool            `json:"redacted,omitempty"`
	ToolName  string          `json:"tool_name,omitempty"`
	Args      json.RawMessage `json:"args,omitempty"`
	Output    json.RawMessage `json:"output,omitempty"`
	ToolState ToolState       `json:"tool_state,omitempty"`
	Outcome   ToolOutcome     `json:"outcome,omitempty"`
	Duration  time.Duration   `json:"duration_ns,omitempty"`
}

// TextPart constructs a [PartText] part.
func TextPart(text string) Part {
	return Part{Kind: PartText, Text: text}
}

// ReasoningPart constructs a [PartReasoning] part.
func ReasoningPart(text string) Part {
	return Part{Kind: PartReasoning, Text: text}
}

// DataPart constructs a [PartData] structured JSON or artifact part.
func DataPart(mediaType string, raw json.RawMessage) Part {
	return Part{Kind: PartData, MediaType: mediaType, Output: slices.Clone(raw)}
}

// SourcePart constructs a [PartSource] citation or grounding reference part.
func SourcePart(id, title, url, snippet string) Part {
	return Part{Kind: PartSource, ID: id, Title: title, URL: url, Text: snippet}
}

// AttachmentPart constructs an inline binary [PartAttachment] part.
func AttachmentPart(title, mediaType string, data []byte) Part {
	return Part{Kind: PartAttachment, Title: title, MediaType: mediaType, Data: slices.Clone(data)}
}

// AttachmentURLPart constructs a URI-referenced [PartAttachment] part.
func AttachmentURLPart(title, mediaType, url string) Part {
	return Part{Kind: PartAttachment, Title: title, MediaType: mediaType, URL: url}
}

// Clone returns a deep copy of p.
func (p Part) Clone() Part {
	p.Data = slices.Clone(p.Data)
	p.Args = slices.Clone(p.Args)
	p.Output = slices.Clone(p.Output)
	return p
}

// Equal reports whether p and other carry identical part values without reflection.
func (p Part) Equal(other Part) bool {
	return p.Kind == other.Kind &&
		p.ID == other.ID &&
		p.Text == other.Text &&
		p.Title == other.Title &&
		p.URL == other.URL &&
		p.MediaType == other.MediaType &&
		p.Signature == other.Signature &&
		p.Redacted == other.Redacted &&
		p.ToolName == other.ToolName &&
		p.ToolState == other.ToolState &&
		p.Outcome == other.Outcome &&
		p.Duration == other.Duration &&
		bytes.Equal(p.Data, other.Data) &&
		bytes.Equal(p.Args, other.Args) &&
		bytes.Equal(p.Output, other.Output)
}

// Message represents one committed turn in a conversation transcript.
type Message struct {
	ID         string       `json:"id"`
	Rev        uint64       `json:"rev"`
	Role       Role         `json:"role"`
	Model      string       `json:"model,omitempty"`
	Parts      []Part       `json:"parts"`
	CreatedAt  time.Time    `json:"created_at,omitempty"`
	Finish     FinishReason `json:"finish,omitempty"`
	StopReason StopReason   `json:"stop_reason,omitempty"`
	Usage      Usage        `json:"usage,omitempty"`
}

// Text concatenates all [PartText] segments in m.
func (m Message) Text() string {
	return joinPartsByKind(m.Parts, PartText)
}

// Reasoning concatenates all [PartReasoning] segments in m.
func (m Message) Reasoning() string {
	return joinPartsByKind(m.Parts, PartReasoning)
}

func joinPartsByKind(parts []Part, kind PartKind) string {
	var first string
	count := 0
	for i := range parts {
		if parts[i].Kind == kind && parts[i].Text != "" {
			if count == 0 {
				first = parts[i].Text
			}
			count++
		}
	}
	if count == 0 {
		return ""
	}
	if count == 1 {
		return first
	}
	var b strings.Builder
	for i := range parts {
		if parts[i].Kind == kind {
			b.WriteString(parts[i].Text)
		}
	}
	return b.String()
}

// Clone returns a deep copy of m.
func (m Message) Clone() Message {
	if len(m.Parts) > 0 {
		cp := make([]Part, len(m.Parts))
		for i := range m.Parts {
			cp[i] = m.Parts[i].Clone()
		}
		m.Parts = cp
	} else {
		m.Parts = nil
	}
	return m
}

// Equal reports whether m and other are identical without reflection.
func (m Message) Equal(other Message) bool {
	if m.ID != other.ID ||
		m.Rev != other.Rev ||
		m.Role != other.Role ||
		m.Model != other.Model ||
		!m.CreatedAt.Equal(other.CreatedAt) ||
		m.Finish != other.Finish ||
		m.StopReason != other.StopReason ||
		m.Usage != other.Usage ||
		len(m.Parts) != len(other.Parts) {
		return false
	}
	for i := range m.Parts {
		if !m.Parts[i].Equal(other.Parts[i]) {
			return false
		}
	}
	return true
}

// MessageRef is a comparable handle for zero-reflection ui.For list reconciliation.
type MessageRef struct {
	ID   string
	Rev  uint64
	Role Role
}

// Key returns r.ID for direct use as a ui.For key selector.
func (r MessageRef) Key() string { return r.ID }

// PartSlot is a comparable descriptor for an in-flight streaming part in [ChatView.ActiveSlots].
type PartSlot struct {
	Turn  uint64
	Index int
	Kind  PartKind
	ID    string
}

// Key returns s itself for zero-allocation ui.For key reconciliation.
func (s PartSlot) Key() PartSlot { return s }

// ToolCallView is the reactive snapshot of an active tool call slot.
type ToolCallView struct {
	CallID   string
	ToolName string
	RawArgs  string
	Output   json.RawMessage
	ErrText  string
	State    ToolState
	Outcome  ToolOutcome
	Duration time.Duration
}

// Equal reports whether a and b hold identical values.
func (a ToolCallView) Equal(b ToolCallView) bool {
	return a.CallID == b.CallID &&
		a.ToolName == b.ToolName &&
		a.RawArgs == b.RawArgs &&
		a.ErrText == b.ErrText &&
		a.State == b.State &&
		a.Outcome == b.Outcome &&
		a.Duration == b.Duration &&
		bytes.Equal(a.Output, b.Output)
}

// ApprovalRequest describes a tool call paused in [PhaseAwaitingApproval].
type ApprovalRequest struct {
	CallID      string          `json:"call_id"`
	MessageID   string          `json:"message_id"`
	ToolName    string          `json:"tool_name"`
	Args        json.RawMessage `json:"args"`
	ServerOwned bool            `json:"server_owned,omitempty"`
}

// Clone returns a deep copy of a.
func (a ApprovalRequest) Clone() ApprovalRequest {
	a.Args = slices.Clone(a.Args)
	return a
}

// Equal reports whether a and b are identical.
func (a ApprovalRequest) Equal(b ApprovalRequest) bool {
	return a.CallID == b.CallID &&
		a.MessageID == b.MessageID &&
		a.ToolName == b.ToolName &&
		a.ServerOwned == b.ServerOwned &&
		bytes.Equal(a.Args, b.Args)
}

// Snapshot is an immutable, JSON-serializable state record compatible with
// mygostack/db.Persist and mygostack/history.Stack without cross-package imports.
type Snapshot struct {
	Schema          int                `json:"schema"`
	Revision        uint64             `json:"revision"`
	ThreadID        string             `json:"thread_id"`
	Model           string             `json:"model,omitempty"`
	Messages        []Message          `json:"messages"`
	Approvals       []ApprovalRequest  `json:"approvals,omitempty"`
	ServerDecisions []ApprovalDecision `json:"server_decisions,omitempty"`
	Usage           Usage              `json:"usage,omitempty"`
}

// Clone returns a deep copy of s.
func (s Snapshot) Clone() Snapshot {
	if len(s.Messages) > 0 {
		msgs := make([]Message, len(s.Messages))
		for i := range s.Messages {
			msgs[i] = s.Messages[i].Clone()
		}
		s.Messages = msgs
	} else {
		s.Messages = nil
	}
	if len(s.Approvals) > 0 {
		apps := make([]ApprovalRequest, len(s.Approvals))
		for i := range s.Approvals {
			apps[i] = s.Approvals[i].Clone()
		}
		s.Approvals = apps
	} else {
		s.Approvals = nil
	}
	if len(s.ServerDecisions) > 0 {
		decs := make([]ApprovalDecision, len(s.ServerDecisions))
		for i := range s.ServerDecisions {
			decs[i] = s.ServerDecisions[i].Clone()
		}
		s.ServerDecisions = decs
	} else {
		s.ServerDecisions = nil
	}
	return s
}

// Equal reports whether a and b carry identical conversation snapshots without reflection.
func (a Snapshot) Equal(b Snapshot) bool {
	if a.Schema != b.Schema ||
		a.Revision != b.Revision ||
		a.ThreadID != b.ThreadID ||
		a.Model != b.Model ||
		a.Usage != b.Usage ||
		len(a.Messages) != len(b.Messages) ||
		len(a.Approvals) != len(b.Approvals) ||
		len(a.ServerDecisions) != len(b.ServerDecisions) {
		return false
	}
	for i := range a.Messages {
		if !a.Messages[i].Equal(b.Messages[i]) {
			return false
		}
	}
	for i := range a.Approvals {
		if !a.Approvals[i].Equal(b.Approvals[i]) {
			return false
		}
	}
	for i := range a.ServerDecisions {
		if !a.ServerDecisions[i].Equal(b.ServerDecisions[i]) {
			return false
		}
	}
	return true
}
