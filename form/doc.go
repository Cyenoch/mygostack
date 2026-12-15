// Package form provides a pure, windowless, zero-reflection typed form state machine
// built for Go 1.27 and MyGo's fine-grained reactive signals.
//
// Key architectural guarantees:
//   - *Form, *Field[T], Scope, and ArrayField[R] never call ui.Current() or mount
//     ui.Watch during construction or event callbacks (OnClick), making them safe
//     in headless Go unit tests and free of Watch leaks on dynamic add/remove.
//   - View-side binding helpers (BindField / FormField) attach ui.Watch and lazily
//     capture ui.Current() inside the component or ui.For row reactive.Owner,
//     automatically cleaning up timers, async contexts, and watches on unmount.
//   - Field lifecycle and error state are packed into a single comparable signal
//     *ui.Signal[FieldStatus] (Phase, Source, Msg) for tear-free atomic updates.
//   - Dirty() is derived from value != baseline (never cached as stale bool), with
//     signalized baseline supporting Reset, ResetTo, and Rebase.
//   - Default InitialMode=ValidateOnBlur / RevalidateMode=ValidateOnChange with
//     main-thread c.After debouncing, context+generation async race guards, and
//     strongly-typed WithListenTo dependencies.
//   - Explicit FormPhase FSM locks FormSubmitting by default against accidental
//     keystroke cancellation, recognizes FieldErrors via errors.As without ever
//     entering FormSubmitted on validation failures, and supports FocusFirstError.
package form
