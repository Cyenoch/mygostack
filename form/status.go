package form

import (
	"context"
	"time"
)

// FieldPhase represents the mutually exclusive validation lifecycle of a field.
type FieldPhase uint8

const (
	FieldIdle FieldPhase = iota
	FieldDebouncing
	FieldValidating
	FieldValid
	FieldInvalid
)

func (p FieldPhase) String() string {
	switch p {
	case FieldIdle:
		return "Idle"
	case FieldDebouncing:
		return "Debouncing"
	case FieldValidating:
		return "Validating"
	case FieldValid:
		return "Valid"
	case FieldInvalid:
		return "Invalid"
	default:
		return "Unknown"
	}
}

// ErrorSource identifies the origin of a field validation error.
type ErrorSource uint8

const (
	ErrorNone ErrorSource = iota
	ErrorSync
	ErrorAsync
	ErrorServer
	ErrorTransport
)

func (s ErrorSource) String() string {
	switch s {
	case ErrorNone:
		return "None"
	case ErrorSync:
		return "Sync"
	case ErrorAsync:
		return "Async"
	case ErrorServer:
		return "Server"
	case ErrorTransport:
		return "Transport"
	default:
		return "Unknown"
	}
}

// FieldStatus is the single atomic comparable state stored in *ui.Signal[FieldStatus],
// preventing intermediate state tearing between phase, source, and error message.
type FieldStatus struct {
	Phase  FieldPhase
	Source ErrorSource
	Msg    string
}

// FormPhase represents the mutually exclusive submission lifecycle of a Form.
type FormPhase uint8

const (
	FormIdle FormPhase = iota
	FormValidating
	FormSubmitting
	FormSubmitted
	FormSubmitFailed
)

func (p FormPhase) String() string {
	switch p {
	case FormIdle:
		return "Idle"
	case FormValidating:
		return "Validating"
	case FormSubmitting:
		return "Submitting"
	case FormSubmitted:
		return "Submitted"
	case FormSubmitFailed:
		return "SubmitFailed"
	default:
		return "Unknown"
	}
}

// ValidateMode controls when field validation triggers.
type ValidateMode uint8

const (
	validateModeUnset ValidateMode = iota
	ValidateOnBlur
	ValidateOnChange
	ValidateOnSubmit
	ValidateOnMount
)

// FieldErrors is an optional error interface recognized via errors.As during Form.Submit
// to automatically populate server-side field validation errors while keeping the form
// in FormSubmitFailed (never FormSubmitted).
type FieldErrors interface {
	error
	FieldErrors() map[string]string
}

// TimerClock abstracts debounce timers for headless unit tests without a UI window.
// When bound to a view via BindField/Field, fields automatically use ui.Context.After.
type TimerClock interface {
	AfterFunc(d time.Duration, fn func()) (stop func() bool)
}

// FieldInfo describes a field when reporting validation focus hooks (e.g. OnInvalid).
type FieldInfo struct {
	Name   string
	Status FieldStatus
}

// FieldHandle is a non-generic handle implemented by *Field[T] for typed WithListenTo wiring.
type FieldHandle interface {
	fieldNodeRef() fieldNode
}

// FieldBinding is the non-generic contract used by view binding helpers (BindField / Field).
type FieldBinding interface {
	fieldNodeRef() fieldNode
	Blur()
	Error() string
}

// Registrar receives fields, scopes, and arrays (*Form, *Scope, *RowScope).
type Registrar interface {
	rootForm() *Form
	namePrefix() string
	isScopeActive() bool
	isScopeActiveReactive() bool
	registerNode(n fieldNode)
}

type fieldNode interface {
	fullName() string
	isActive() bool
	isActiveReactive() bool
	visitActiveLeaves(fn func(fieldNode) bool) bool
	collectArrayNameMap(dst map[string]fieldNode) map[string]fieldNode
	setRootForm(fm *Form)
	refreshPrefix()
	isDisposed() bool
	peekDirty() bool
	dirtyReactive() bool
	statusValue() FieldStatus
	validateSyncAndFlush(immediate bool) FieldPhase
	applyServerError(msg string)
	clearIfValidOrReset()
	resetToBaseline()
	rebaseBaseline()
	captureSnapshot() any
	rebaseToSnapshot(snap any)
	disposePending()
	focusIfBound() bool
	addDependent(fn func()) (unbind func())
	attachView(win viewHost, ctrl elementRef) uint64
	detachView(token uint64)
}

type viewHost interface {
	After(d time.Duration, fn func()) (cancel func())
	Post(fn func())
}

type elementRef interface {
	Valid() bool
	Focus()
	ScrollIntoView()
}

type asyncValidator[T any] func(ctx context.Context, val T) (string, error)
