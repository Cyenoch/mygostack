// Package selection provides a headless, zero-reflection selection, range, and
// focus reconciliation model built for Go 1.27 and MyGo's fine-grained signals.
//
// Key architectural guarantees:
//   - Zero-copy bridge to MyGo native collections: Model[K] directly owns a
//     *ui.Set[K] and *ui.Signal[K] exposed via Set() and FocusSignal(), which
//     plug straight into ui.List, ui.GridView, ui.Table, and ui.Tree via
//     .SelectMany(sel.Set()).Select(sel.FocusSignal()) with zero state drift.
//   - Zero-value key disambiguation: Model[K] derives a unified focusState[K]
//     memo ({key, has}) paired with *ui.Selector[focusState[K]], so key 0 or ""
//     never collides with "no focus" while keeping O(1) per-row focus updates
//     even on focus appearance, clearFocus, and external ui.List clicks.
//   - List reconciliation: Sync, SyncDisabled, and allocation-free SyncItems
//     handle filtering, sorting, insertions, deletions, and disabled items with
//     explicit PrunePolicy (PruneMissing / KeepMissing), FocusRepair
//     (RepairNearest / RepairClear), and DisallowEmpty enforcement.
//   - Complete pointer and keyboard semantics: Click (plain, Cmd-toggle,
//     Shift-range), HandleKey (1D lists and 2D Columns grids, Home/End,
//     PageUp/PageDown, Shift-extend, Cmd+A, Space, Esc), OnKey (guarding
//     ui.Context.FocusTakesText and Enter activation), and reactive CheckState
//     for tri-state "Select All" headers.
package selection
