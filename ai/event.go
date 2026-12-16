package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"slices"
)

var (
	// ErrBusy indicates Send was called while a run was active and BusyReject is configured.
	ErrBusy = errors.New("ai: session is busy")
	// ErrAwaitingApproval indicates new user input was sent while tool approvals are pending.
	ErrAwaitingApproval = errors.New("ai: pending tool approval must be resolved first")
	// ErrUnknownToolCall indicates an approval decision targeted an unknown or settled call ID.
	ErrUnknownToolCall = errors.New("ai: unknown or already-resolved tool call ID")
	// ErrMessageNotFound indicates Edit targeted an unknown or non-user message ID.
	ErrMessageNotFound = errors.New("ai: target user message not found")
	// ErrStreamTruncated indicates an SSE or NDJSON stream hit EOF mid-frame without cancellation.
	ErrStreamTruncated = errors.New("ai: stream ended with unterminated frame")
	// ErrMaxStepsExceeded indicates the multi-step tool loop hit SessionOptions.MaxSteps.
	ErrMaxStepsExceeded = errors.New("ai: agent loop exceeded MaxSteps")
	// ErrClosed indicates an operation was attempted after Session.Close.
	ErrClosed = errors.New("ai: session is closed")
)

// EventKind discriminates stream events yielded by a [Transport].
type EventKind uint8

const (
	EventRunStart EventKind = iota + 1
	EventReasoningDelta
	EventReasoningDone
	EventTextStart
	EventTextDelta
	EventTextDone
	EventToolCallStart
	EventToolCallDelta
	EventToolCallDone
	EventToolResult
	EventData
	EventSource
	EventAttachment
	EventUsage
	EventRunFinish
)

func (k EventKind) String() string {
	switch k {
	case EventRunStart:
		return "run_start"
	case EventReasoningDelta:
		return "reasoning_delta"
	case EventReasoningDone:
		return "reasoning_done"
	case EventTextStart:
		return "text_start"
	case EventTextDelta:
		return "text_delta"
	case EventTextDone:
		return "text_done"
	case EventToolCallStart:
		return "tool_call_start"
	case EventToolCallDelta:
		return "tool_call_delta"
	case EventToolCallDone:
		return "tool_call_done"
	case EventToolResult:
		return "tool_result"
	case EventData:
		return "data"
	case EventSource:
		return "source"
	case EventAttachment:
		return "attachment"
	case EventUsage:
		return "usage"
	case EventRunFinish:
		return "run_finish"
	default:
		return "unknown"
	}
}

func (k EventKind) MarshalJSON() ([]byte, error) {
	s := k.String()
	if s == "unknown" {
		return nil, errors.New("ai: cannot marshal unknown EventKind")
	}
	return json.Marshal(s)
}

func (k *EventKind) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		var n uint8
		if nErr := json.Unmarshal(data, &n); nErr != nil {
			return err
		}
		ek := EventKind(n)
		if ek.String() == "unknown" {
			return errors.New("ai: unknown numeric EventKind")
		}
		*k = ek
		return nil
	}
	ek, ok := parseEventKindString(s)
	if !ok {
		return errors.New("ai: unknown event kind: " + s)
	}
	*k = ek
	return nil
}

// Event is a stack-allocated value yielded by [Transport.Stream] without interface boxing.
type Event struct {
	Kind      EventKind       `json:"kind"`
	RunID     string          `json:"run_id,omitempty"`
	MessageID string          `json:"message_id,omitempty"`
	EventID   string          `json:"event_id,omitempty"`
	PartID    string          `json:"part_id,omitempty"`
	ToolName  string          `json:"tool_name,omitempty"`
	Title     string          `json:"title,omitempty"`
	URL       string          `json:"url,omitempty"`
	MediaType string          `json:"media_type,omitempty"`
	Data      []byte          `json:"data,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Redacted  bool            `json:"redacted,omitempty"`
	Delta     string          `json:"delta,omitempty"`
	Raw       json.RawMessage `json:"raw,omitempty"`
	Finish    FinishReason    `json:"finish,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Usage     Usage           `json:"usage,omitempty"`
}

// RunStart constructs an [EventRunStart] event.
func RunStart(runID, messageID string) Event {
	return Event{Kind: EventRunStart, RunID: runID, MessageID: messageID}
}

// TextStart constructs an [EventTextStart] event marking a new prose segment boundary.
func TextStart(messageID string) Event {
	return Event{Kind: EventTextStart, MessageID: messageID}
}

// TextDelta constructs an [EventTextDelta] event carrying an incremental token fragment.
func TextDelta(delta string) Event {
	return Event{Kind: EventTextDelta, Delta: delta}
}

// TextDone constructs an [EventTextDone] event closing the current prose segment.
func TextDone() Event {
	return Event{Kind: EventTextDone}
}

// ReasoningDelta constructs an [EventReasoningDelta] event.
func ReasoningDelta(delta string) Event {
	return Event{Kind: EventReasoningDelta, Delta: delta}
}

// ReasoningDone constructs an [EventReasoningDone] event with an optional opaque signature.
func ReasoningDone(signature string, redacted bool) Event {
	return Event{Kind: EventReasoningDone, Signature: signature, Redacted: redacted}
}

// ToolCallStart constructs an [EventToolCallStart] event.
func ToolCallStart(callID, toolName string) Event {
	return Event{Kind: EventToolCallStart, PartID: callID, ToolName: toolName}
}

// ToolCallDelta constructs an [EventToolCallDelta] event carrying partial JSON arguments.
func ToolCallDelta(callID, jsonDelta string) Event {
	return Event{Kind: EventToolCallDelta, PartID: callID, Delta: jsonDelta}
}

// ToolCallDone constructs an [EventToolCallDone] event with optional authoritative raw JSON arguments.
func ToolCallDone(callID string, fullArgs json.RawMessage) Event {
	return Event{Kind: EventToolCallDone, PartID: callID, Raw: fullArgs}
}

// ToolResultEvent constructs an [EventToolResult] event for server-executed tools.
func ToolResultEvent(callID, toolName string, output json.RawMessage, isErr bool) Event {
	return Event{Kind: EventToolResult, PartID: callID, ToolName: toolName, Raw: output, IsError: isErr}
}

// DataEvent constructs an [EventData] structured output chunk or complete payload.
func DataEvent(mediaType string, raw json.RawMessage) Event {
	return Event{Kind: EventData, MediaType: mediaType, Raw: raw}
}

// DataDelta constructs an incremental [EventData] JSON fragment.
func DataDelta(mediaType, delta string) Event {
	return Event{Kind: EventData, MediaType: mediaType, Delta: delta}
}

// SourceEvent constructs an [EventSource] grounding citation event.
func SourceEvent(id, title, url, snippet string) Event {
	return Event{Kind: EventSource, PartID: id, Title: title, URL: url, Delta: snippet}
}

// AttachmentEvent constructs an [EventAttachment] event.
func AttachmentEvent(title, mediaType, url string, data []byte) Event {
	return Event{Kind: EventAttachment, Title: title, MediaType: mediaType, URL: url, Data: data}
}

// UsageEvent constructs an [EventUsage] token accounting update.
func UsageEvent(u Usage) Event {
	return Event{Kind: EventUsage, Usage: u}
}

// RunFinish constructs a terminal [EventRunFinish] event for the current model step.
func RunFinish(reason FinishReason, usage Usage) Event {
	return Event{Kind: EventRunFinish, Finish: reason, Usage: usage}
}

// ToolSchema advertises a registered tool's name, description, and JSON Schema in [Request.Tools].
type ToolSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// ApprovalDecision communicates resolved server-owned tool approvals on continuation steps.
type ApprovalDecision struct {
	CallID   string          `json:"call_id"`
	ToolName string          `json:"tool_name"`
	Approved bool            `json:"approved"`
	Args     json.RawMessage `json:"args,omitempty"`
	Reason   string          `json:"reason,omitempty"`
}

// Clone returns a deep copy of d.
func (d ApprovalDecision) Clone() ApprovalDecision {
	d.Args = slices.Clone(d.Args)
	return d
}

// Equal reports whether d and other are identical.
func (d ApprovalDecision) Equal(other ApprovalDecision) bool {
	return d.CallID == other.CallID &&
		d.ToolName == other.ToolName &&
		d.Approved == other.Approved &&
		d.Reason == other.Reason &&
		bytes.Equal(d.Args, other.Args)
}

// Request is the input passed to [Transport.Stream] on each agent-loop step.
type Request struct {
	ThreadID    string
	RunID       string
	Step        int
	Model       string
	System      string
	Messages    []Message
	Tools       []ToolSchema
	Approvals   []ApprovalDecision
	LastEventID string
	Params      map[string]any
}

// Transport is the single seam connecting [Session] to any local, HTTP, or WASM LLM backend.
type Transport interface {
	Stream(ctx context.Context, req Request) iter.Seq2[Event, error]
}

// TransportFunc adapts a function to [Transport].
type TransportFunc func(ctx context.Context, req Request) iter.Seq2[Event, error]

// Stream implements [Transport].
func (f TransportFunc) Stream(ctx context.Context, req Request) iter.Seq2[Event, error] {
	return f(ctx, req)
}
