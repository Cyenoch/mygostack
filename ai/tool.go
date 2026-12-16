package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
)

// SchemaProvider may be implemented by a tool's input struct (including structs
// annotated with `//mygostack:tool`) so [DefineTool] discovers its JSON Schema
// at registration time without runtime reflection.
type SchemaProvider interface {
	ToolSchema() json.RawMessage
}

// ToolDescriber may be implemented by a tool's input struct (including structs
// annotated with `//mygostack:tool`) to supply default tool metadata when omitted
// in [ToolSpec].
type ToolDescriber interface {
	ToolMetadata() (name, description string)
}

// ApprovalPolicy controls whether a client tool runs automatically or pauses in
// [PhaseAwaitingApproval] for explicit user confirmation.
type ApprovalPolicy uint8

const (
	AutoApprove ApprovalPolicy = iota
	RequireApproval
)

// Tool is the type-erased execution and schema contract registered on a [Session].
type Tool interface {
	Name() string
	Description() string
	Schema() json.RawMessage
	RequiresApproval(rawArgs json.RawMessage) (bool, error)
	ExecuteRaw(ctx context.Context, rawArgs json.RawMessage) (json.RawMessage, error)
}

// ToolSpec defines a compile-time typed client tool for [DefineTool].
type ToolSpec[In, Out any] struct {
	Name          string
	Description   string
	Parameters    json.RawMessage
	Approval      ApprovalPolicy
	NeedsApproval func(input In) bool
	Unmarshal     func([]byte) (In, error)
	Marshal       func(Out) ([]byte, error)
	Execute       func(ctx context.Context, input In) (Out, error)
}

// ToolOption customizes a [Tool] constructed by [DefineTool].
type ToolOption func(*toolConfig)

type toolConfig struct {
	description string
	hasDesc     bool
	schema      json.RawMessage
	hasSchema   bool
	approval    ApprovalPolicy
	hasApproval bool
}

// WithSchema overrides or supplies the JSON Schema advertised for a [Tool].
func WithSchema(schema json.RawMessage) ToolOption {
	return func(c *toolConfig) {
		c.schema = slices.Clone(schema)
		c.hasSchema = true
	}
}

// WithDescription overrides the tool description advertised to the model.
func WithDescription(description string) ToolOption {
	return func(c *toolConfig) {
		c.description = description
		c.hasDesc = true
	}
}

// WithApprovalPolicy overrides the static [ApprovalPolicy] on a [Tool].
func WithApprovalPolicy(policy ApprovalPolicy) ToolOption {
	return func(c *toolConfig) {
		c.approval = policy
		c.hasApproval = true
	}
}

type typedTool[In, Out any] struct {
	name          string
	description   string
	schema        json.RawMessage
	approval      ApprovalPolicy
	needsApproval func(In) bool
	unmarshal     func([]byte) (In, error)
	marshal       func(Out) ([]byte, error)
	execute       func(context.Context, In) (Out, error)
}

// DefineTool constructs a zero-reflection [Tool] from spec and optional overrides.
// If In (or *In) implements [SchemaProvider] or [ToolDescriber], its generated
// JSON Schema, name, and description are adopted automatically unless overridden.
// DefineTool panics if the resolved tool Name is empty or Execute is nil.
func DefineTool[In, Out any](spec ToolSpec[In, Out], opts ...ToolOption) Tool {
	var zero In
	name := spec.Name
	desc := spec.Description
	schema := slices.Clone(spec.Parameters)

	if td, ok := any(zero).(ToolDescriber); ok {
		genName, genDesc := td.ToolMetadata()
		if name == "" {
			name = genName
		}
		if desc == "" {
			desc = genDesc
		}
	} else if td, ok := any(&zero).(ToolDescriber); ok {
		genName, genDesc := td.ToolMetadata()
		if name == "" {
			name = genName
		}
		if desc == "" {
			desc = genDesc
		}
	}

	if len(schema) == 0 {
		if sp, ok := any(zero).(SchemaProvider); ok {
			schema = slices.Clone(sp.ToolSchema())
		} else if sp, ok := any(&zero).(SchemaProvider); ok {
			schema = slices.Clone(sp.ToolSchema())
		}
	}

	cfg := toolConfig{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.hasDesc {
		desc = cfg.description
	}
	if cfg.hasSchema {
		schema = cfg.schema
	}
	approval := spec.Approval
	if cfg.hasApproval {
		approval = cfg.approval
	}

	if name == "" {
		panic("ai.DefineTool: tool Name must not be empty")
	}
	if spec.Execute == nil {
		panic("ai.DefineTool: tool Execute function must not be nil")
	}

	unmarshalFn := spec.Unmarshal
	if unmarshalFn == nil {
		unmarshalFn = defaultUnmarshalToolInput[In]
	}
	marshalFn := spec.Marshal
	if marshalFn == nil {
		marshalFn = func(out Out) ([]byte, error) {
			return json.Marshal(out)
		}
	}

	return &typedTool[In, Out]{
		name:          name,
		description:   desc,
		schema:        schema,
		approval:      approval,
		needsApproval: spec.NeedsApproval,
		unmarshal:     unmarshalFn,
		marshal:       marshalFn,
		execute:       spec.Execute,
	}
}

func defaultUnmarshalToolInput[In any](raw []byte) (In, error) {
	var in In
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	if err := json.Unmarshal(trimmed, &in); err != nil {
		// If raw was empty and In is a non-object scalar/slice, retry with JSON null.
		if len(bytes.TrimSpace(raw)) == 0 {
			var zero In
			if nErr := json.Unmarshal([]byte("null"), &zero); nErr == nil {
				return zero, nil
			}
		}
		return in, err
	}
	return in, nil
}

func (t *typedTool[In, Out]) Name() string               { return t.name }
func (t *typedTool[In, Out]) Description() string        { return t.description }
func (t *typedTool[In, Out]) Schema() json.RawMessage    { return slices.Clone(t.schema) }

func (t *typedTool[In, Out]) RequiresApproval(rawArgs json.RawMessage) (bool, error) {
	if t.approval == RequireApproval {
		return true, nil
	}
	if t.needsApproval == nil {
		return false, nil
	}
	in, err := t.unmarshal(rawArgs)
	if err != nil {
		return false, err
	}
	return t.needsApproval(in), nil
}

func (t *typedTool[In, Out]) ExecuteRaw(ctx context.Context, rawArgs json.RawMessage) (json.RawMessage, error) {
	in, err := t.unmarshal(rawArgs)
	if err != nil {
		return nil, err
	}
	out, err := t.execute(ctx, in)
	if err != nil {
		return nil, err
	}
	encoded, err := t.marshal(out)
	if err != nil {
		return nil, err
	}
	if len(encoded) > 0 && !json.Valid(encoded) {
		return nil, errors.New("ai: tool Marshal returned invalid JSON")
	}
	return json.RawMessage(encoded), nil
}

type fatalToolError struct {
	err error
}

func (e fatalToolError) Error() string { return e.err.Error() }
func (e fatalToolError) Unwrap() error { return e.err }

// FatalToolError wraps err so [Session] aborts into [PhaseFailed] with [ErrorTool]
// rather than returning the error message to the model as a recoverable [PartToolResult].
func FatalToolError(err error) error {
	if err == nil {
		return nil
	}
	return fatalToolError{err: err}
}

// IsFatalToolError reports whether err was marked fatal via [FatalToolError].
func IsFatalToolError(err error) bool {
	var target fatalToolError
	return errors.As(err, &target)
}
