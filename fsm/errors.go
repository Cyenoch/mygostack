package fsm

import (
	"errors"
	"fmt"
)

var (
	// ErrInvalidTransition indicates no transition edge exists for the current state and event.
	ErrInvalidTransition = errors.New("fsm: invalid transition")
	// ErrGuardRejected indicates matching transition edges exist, but all guards returned false.
	ErrGuardRejected = errors.New("fsm: transition guard rejected")
	// ErrStopped indicates Send was called after the machine was stopped.
	ErrStopped = errors.New("fsm: machine is stopped")
	// ErrReentrantGuard indicates Send was called synchronously from inside a Guard callback.
	ErrReentrantGuard = errors.New("fsm: Send called inside guard")
	// ErrMaxQueuedSteps indicates synchronous reentrant Send calls exceeded the step limit.
	ErrMaxQueuedSteps = errors.New("fsm: exceeded queued transition step limit")
)

// TransitionError describes a rejected transition attempt and wraps the underlying cause
// (ErrInvalidTransition, ErrGuardRejected, or ErrStopped).
type TransitionError[S, E comparable] struct {
	From  S
	Event E
	Cause error
}

// Error formats the transition error with the source state, event, and cause.
func (e *TransitionError[S, E]) Error() string {
	return fmt.Sprintf("%v (from=%v event=%v)", e.Cause, e.From, e.Event)
}

// Unwrap returns the underlying sentinel cause for errors.Is matching.
func (e *TransitionError[S, E]) Unwrap() error {
	return e.Cause
}
