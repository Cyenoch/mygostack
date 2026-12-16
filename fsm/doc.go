// Package fsm provides a minimal, reflection-free, type-safe finite state machine
// integrated with MyGo's fine-grained reactive signals and state-scoped contexts.
//
// Events are comparable transition keys. The entire value participates in matching.
// Use enum constants for events and keep typed data in a per-machine model captured
// by guards and actions. Guards only read. Stage synchronous input on the owner
// thread before Send and commit it in the accepted action.
//
// Machine.Run and Transition.Run send a worker's returned event only while its
// state entry is current. For other async work use the OnEnter context. Transition.PostSend
// posts a generation-checked UI event. For a result, post to the owning window,
// check the entry context before staging, then call SendIfGen with the captured
// generation and discard rejected data. Headless workers use synchronized storage
// and SendIfGen outside callbacks. A shared Def shares its captured closures.
//
// Key guarantees:
//   - Declarative definitions (*Def[S, E]) are validated once at Build() time for
//     undeclared targets and duplicate unguarded edges, and are immutable and safe
//     to share concurrently across machine instances.
//   - Leaving a state or calling Stop() immediately cancels the active state's
//     context.Context and stops any pending After() timer before OnExit runs.
//   - Transition.PostSend and Machine.SendIfGen bind async completions to a
//     monotonic state-entry generation (Gen), silently discarding stale events.
//   - State() returns a read-only ui.Reader[S] (never a mutable *ui.Signal[S]) so
//     callers cannot bypass transitions or desynchronize context cancellation.
//   - Machine.Is(s) uses ui.Selector[S] for O(1) reactive fanout, and Machine.Can(ev)
//     reactively tracks both the current state and any signals read inside Guard().
//   - Synchronous Send() inside Guard() is rejected with ErrReentrantGuard;
//     synchronous Send() inside Action/OnEnter/OnExit is queued in a bounded FIFO
//     Run-to-Completion micro-queue guarded by ErrMaxQueuedSteps.
package fsm
