// Package pace provides headless, deterministic flow-control primitives for Go
// and MyGo reactive UIs: debouncing, throttling, rate limiting, ordered async
// task queuing, and batching.
//
// Core architectural guarantees:
//   - All time-dependent primitives accept a Clock interface: RealClock() for
//     production headless use, NewManualClock() for deterministic unit tests,
//     and ContextClock(c) for UI-thread timers driven by ui.Tester.Advance.
//   - Debouncer and Throttler model lifecycles with explicit phase state
//     machines, and Debouncer, Throttler, and Batcher zero retained generic
//     values upon flush or cancel.
//   - AsyncQueuer supports bounded/unbounded FIFO & LIFO queues, DropPolicies
//     (DropNone, DropOldest, DropNewest), StalePolicies (KeepAll,
//     CancelOlderInFlight, DiscardOlderResults), minimum start spacing (Wait),
//     single-struct atomic QueueStatus signals, and UIContext.Post marshaling
//     so callbacks, signal writes, and ContextClock scheduling stay on the UI
//     thread.
//   - Owner-aware Use* hooks bind ContextClock(ui.Current()) and ui.OnCleanup
//     automatically while keeping Tester.Untracked, OwnedWrites, and
//     StaticEffects empty.
package pace
