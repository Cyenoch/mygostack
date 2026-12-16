// Package selection provides a headless, zero-reflection selection, range, and
// focus reconciliation model built for Go 1.27 and MyGo's fine-grained signals.
//
// Key architectural guarantees:
//   - Zero-copy bridge to MyGo native collections: Model[K] directly owns a
//     *ui.Set[K] and *ui.Signal[K] exposed via Set() and FocusSignal(). For
//     nonzero row keys (for example, 1-based IDs, non-empty strings, or a
//     wrapper such as struct{ ID int; Valid bool } with Valid: true for rows),
//     they plug into ui.List, ui.GridView, ui.Table, and ui.Tree via
//     .SelectMany(sel.Set()).Select(sel.FocusSignal()).
//   - Zero-value key and native Select contract: Focused() distinguishes
//     (0, false) (unfocused) from (0, true) (focused on key 0), and writing
//     zero explicitly via FocusSignal().Set(0) focuses zero. Native Select
//     treats every present key, including zero, as a real row (and with
//     SelectMany, that key is the keyboard/range origin). To represent empty
//     native focus, reserve zero or map IDs to a nonzero key such as
//     struct{ ID int; Valid bool } with Valid: true for rows. For raw zero
//     keys, use IsFocused(k) for custom focus rendering and Set() for
//     membership instead of native Select. Internally, Model[K] derives a
//     unified focusState[K] memo ({key, has}) paired with
//     *ui.Selector[focusState[K]] for O(1) per-row focus updates across focus
//     appearance, clearFocus, and external ui.List clicks.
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
