// Package history provides headless undo/redo state management with savepoint
// dirty tracking, merge-window coalescing, and atomic transactions for MyGo.
//
// Two complementary models are provided:
//
//   - Stack[S]: immutable snapshot history with optional defensive cloning,
//     equality deduplication, cursor jumping, and automatic transaction rollback.
//   - Commands: command-pattern history supporting forward execution, recording
//     already-applied edits, zero-reflection MergeableCommand coalescing, and
//     composite transactions with joined rollback errors.
//
// Both models track dirty state via monotonic revision numbers so savepoints
// remain exact across undo/redo, branch truncation, and capacity eviction, and
// expose atomic Meta, ui.BoolValue-compatible methods (CanUndo, CanRedo,
// IsDirty), and read-only ui.Reader signals for reactive UI bindings (for
// example, pass s.IsDirty or s.DirtySignal().Get to ui.Show).
//
// Like MyGo signals, Stack and Commands are intended for single-goroutine / UI
// thread use; marshal background updates onto the UI thread with (*ui.Context).Post.
package history
