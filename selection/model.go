package selection

import "github.com/egoist/mygo/ui"

type focusState[K comparable] struct {
	key K
	has bool
}

// Key wraps a comparable key K so valid row keys never equal the zero value
// of Key[K]. Use [KeyOf] with selection.New[selection.Key[K]]() when row IDs
// include 0 or "" and you bind native ui.List / ui.GridView / ui.Table .Select.
type Key[K comparable] struct {
	Value K
	Valid bool
}

// KeyOf wraps k as a valid non-zero [Key].
func KeyOf[K comparable](k K) Key[K] { return Key[K]{Value: k, Valid: true} }

// Model coordinates multi-selection, range anchor, disabled-item skipping,
// focus tracking, and list reconciliation on top of MyGo's native reactive
// primitives (*ui.Set[K] and *ui.Signal[K]).
type Model[K comparable] struct {
	opts Options

	selected   *ui.Set[K]
	focusSig   *ui.Signal[K]
	focusMemo  *ui.Memo[focusState[K]]
	focusSel   *ui.Selector[focusState[K]]
	visibleCnt *ui.Signal[int]
	listGen    *ui.Store[int]

	// Reconciled deduplicated list snapshot, reused across Sync calls.
	keys     []K
	disabled []bool
	index    map[K]int

	focusIdx     int
	clearPending bool
	syncedFocus  focusState[K]

	sentinel     K
	sentinelRefs int

	anchor       K
	hasAnchor    bool
	rangeSpan    int
	hasRangeSpan bool

	// Scratch for bulk mutations. The native list can also write to selected.
	buf      []K
	want     map[K]struct{}
	previous []K
}

// Set returns the underlying fine-grained reactive set for direct zero-copy
// bridging to MyGo native collections (.SelectMany(sel.Set())).
func (m *Model[K]) Set() *ui.Set[K] { return m.selected }

// FocusSignal returns the underlying focus key signal for direct zero-copy
// bridging to MyGo native collections (.Select(sel.FocusSignal()), assuming
// nonzero row keys).
//
// FocusSignal holds the zero value of K when unfocused; writing zero explicitly
// focuses zero. Native Select treats every present key, including zero, as a
// real row (and with SelectMany, that key is the keyboard/range origin). When row
// keys include 0 or "", use [Model.BindFocus] with a non-zero unfocused sentinel
// (such as -1) or wrap keys with [Key] / [KeyOf] instead of passing FocusSignal
// to native Select. For custom rendering without native Select, use [Model.IsFocused]
// and [Model.Focused] to distinguish (0, false) from (0, true).
func (m *Model[K]) FocusSignal() *ui.Signal[K] { return m.focusSig }

// BindFocus returns a native *ui.Signal[K] suitable for ui.List.Select,
// ui.GridView.Select, ui.Table.Select, or ui.Tree.Select when K includes
// zero-value row keys such as 0 or "". Unfocused state is represented by
// unfocused (which must be non-zero and must not appear in Sync keys) so row 0
// or "" is never silently misfocused.
//
// For key domains without a spare sentinel value, wrap keys with [Key] and
// [KeyOf] instead and bind [Model.FocusSignal] directly.
func (m *Model[K]) BindFocus(unfocused K) *ui.Signal[K] {
	var zero K
	if unfocused == zero {
		panic("selection: BindFocus requires a non-zero unfocused sentinel")
	}
	if _, clash := m.index[unfocused]; clash {
		panic("selection: BindFocus sentinel collides with synced key")
	}
	if m.sentinelRefs > 0 && m.sentinel != unfocused {
		panic("selection: BindFocus called with conflicting sentinels")
	}
	if m.sentinelRefs == 0 {
		m.sentinel = unfocused
	}
	m.sentinelRefs++

	initVal := unfocused
	if st := m.focusMemo.Peek(); st.has {
		initVal = st.key
	}
	sig := ui.NewSignal(initVal)
	ui.Watch(m.focusMemo.Get, func(st, _ focusState[K]) {
		target := unfocused
		if st.has {
			target = st.key
		}
		if sig.Peek() != target {
			sig.Set(target)
		}
	})
	ui.Watch(sig.Get, func(k, _ K) {
		st := m.focusMemo.Peek()
		if k == unfocused {
			if st.has {
				m.clearFocus()
			}
			return
		}
		if !st.has || st.key != k {
			m.focusSig.Set(k)
		}
	})
	ui.OnCleanup(func() {
		m.sentinelRefs--
		if m.sentinelRefs == 0 {
			m.sentinel = zero
		}
	})
	return sig
}

// ClearFocus clears focus without modifying selection.
func (m *Model[K]) ClearFocus() {
	if !m.focusMemo.Peek().has {
		return
	}
	m.clearFocus()
}

// IsSelected reports whether k is currently selected, subscribing only to k.
func (m *Model[K]) IsSelected(k K) bool {
	return m.selected.Has(k)
}

// IsFocused reports whether k is currently focused, subscribing with O(1)
// per-key granularity and distinguishing zero-value keys from "no focus".
func (m *Model[K]) IsFocused(k K) bool {
	return m.focusSel.Is(focusState[K]{key: k, has: true})
}

// Focused returns the currently focused key and whether focus is present,
// distinguishing unfocused (0, false) from an explicit zero-key focus (0, true)
// and subscribing reactively to focus changes.
func (m *Model[K]) Focused() (K, bool) {
	st := m.focusMemo.Get()
	return st.key, st.has
}

// Count returns the total number of selected keys (including off-list keys when
// KeepMissing is active), subscribing reactively to the selection set.
func (m *Model[K]) Count() int {
	return m.selected.Len()
}

// VisibleSelectedCount returns the reactive count of selected enabled keys
// present in the latest reconciled list.
func (m *Model[K]) VisibleSelectedCount() int {
	m.listGen.Get()
	if m.selected.Len() == 0 {
		return 0
	}
	return m.visibleSelectedCountPeek()
}

// CheckState computes the reactive tri-state check value for a "Select All"
// header checkbox over visible enabled items.
func (m *Model[K]) CheckState() CheckState {
	vis := m.visibleCnt.Get()
	sel := m.VisibleSelectedCount()
	if vis == 0 || sel == 0 {
		return Unchecked
	}
	if sel >= vis {
		return Checked
	}
	return Indeterminate
}

// SelectedInOrder returns the currently visible enabled selected keys in their
// reconciled display order, subscribing reactively to list and selection changes.
func (m *Model[K]) SelectedInOrder() []K {
	m.listGen.Get()
	n := m.selected.Len()
	if n == 0 {
		return nil
	}
	out := make([]K, 0, min(n, len(m.keys)))
	for i, k := range m.keys {
		if !m.disabled[i] && m.selected.PeekHas(k) {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Sync reconciles the selection and focus state against a new ordered key list
// with no disabled items. Duplicate keys are deduplicated, keeping first occurrence.
func (m *Model[K]) Sync(keys []K) {
	m.SyncDisabled(keys, nil)
}

// Reset starts a new list with no focus, range or prior selection, even under
// KeepMissing. DisallowEmpty selects the first new item when applicable.
func (m *Model[K]) Reset(items []K) {
	m.listGen.Update(func(_ *int) {
		m.selected.Clear()
		m.clearFocus()
		m.hasAnchor = false
		m.rangeSpan = 0
		m.hasRangeSpan = false
		m.Sync(items)
	})
}

// SyncDisabled reconciles the selection and focus state against a new ordered
// key list where disabled reports whether item i with key k is non-selectable.
// Duplicate keys are deduplicated, keeping first occurrence.
func (m *Model[K]) SyncDisabled(keys []K, disabled func(i int, k K) bool) {
	m.syncFocusIdx()
	n := len(keys)
	changed := m.resizeBuffers(n)
	for i, k := range keys {
		dis := disabled != nil && disabled(i, k)
		if !changed && (m.keys[i] != k || m.disabled[i] != dis) {
			changed = true
		}
		m.keys[i] = k
		m.disabled[i] = dis
	}
	m.reconcile(changed)
}

// SyncItems reconciles m directly from an arbitrary item slice without
// allocating an intermediate []K slice. Duplicate keys are deduplicated,
// keeping first occurrence.
func SyncItems[T any, K comparable](m *Model[K], items []T, key func(T) K, disabled func(T) bool) {
	m.syncFocusIdx()
	n := len(items)
	changed := m.resizeBuffers(n)
	for i := range items {
		k := key(items[i])
		dis := disabled != nil && disabled(items[i])
		if !changed && (m.keys[i] != k || m.disabled[i] != dis) {
			changed = true
		}
		m.keys[i] = k
		m.disabled[i] = dis
	}
	m.reconcile(changed)
}

func (m *Model[K]) resizeBuffers(n int) bool {
	changed := len(m.keys) != n
	if cap(m.keys) < n {
		m.keys = make([]K, n)
	} else {
		m.keys = m.keys[:n]
	}
	if cap(m.disabled) < n {
		m.disabled = make([]bool, n)
	} else {
		m.disabled = m.disabled[:n]
	}
	return changed
}

func (m *Model[K]) reconcile(changed bool) {
	if changed {
		clear(m.index)
		w := 0
		vis := 0
		for i, k := range m.keys {
			if _, dup := m.index[k]; dup {
				continue
			}
			m.index[k] = w
			dis := m.disabled[i]
			m.keys[w] = k
			m.disabled[w] = dis
			if !dis {
				vis++
			}
			w++
		}
		m.keys = m.keys[:w]
		m.disabled = m.disabled[:w]
		if m.sentinelRefs > 0 {
			if _, clash := m.index[m.sentinel]; clash {
				panic("selection: BindFocus sentinel collides with synced key")
			}
		}
		m.visibleCnt.Set(vis)
		m.listGen.Update(func(v *int) { *v++ })
		m.rangeSpan = 0
		m.hasRangeSpan = false
	}

	m.reconcileSelection()
	m.reconcileFocus()
	m.reconcileAnchor()
	m.enforceDisallowEmpty()
}

func (m *Model[K]) reconcileSelection() {
	if m.opts.Mode == None {
		m.selected.Clear()
		return
	}
	n := m.selected.PeekLen()
	if n == 0 {
		return
	}
	existing := m.selected.PeekKeys()
	// After a filter change, native selections may only be known here.
	m.previous = append(m.previous[:0], existing...)
	m.buf = m.buf[:0]
	dropped := false
	for _, k := range existing {
		idx, ok := m.index[k]
		if !ok {
			if m.opts.Prune == PruneMissing {
				dropped = true
				continue
			}
			m.buf = append(m.buf, k)
			continue
		}
		if m.disabled[idx] {
			dropped = true
			continue
		}
		m.buf = append(m.buf, k)
	}
	if m.opts.Mode == Single && len(m.buf) > 1 {
		keep := m.pickSingleSurviving(m.buf)
		m.buf = append(m.buf[:0], keep)
		dropped = true
	}
	if !dropped {
		return
	}
	m.setReplace(m.buf)
}

func (m *Model[K]) pickSingleSurviving(candidates []K) K {
	if st := m.focusMemo.Peek(); st.has {
		if idx, in := m.index[st.key]; in && !m.disabled[idx] && m.selected.PeekHas(st.key) {
			return st.key
		}
	}
	for i, k := range m.keys {
		if !m.disabled[i] && m.selected.PeekHas(k) {
			return k
		}
	}
	return candidates[0]
}

func (m *Model[K]) reconcileFocus() {
	st := m.focusMemo.Peek()
	if !st.has {
		m.focusIdx = -1
		m.syncedFocus = focusState[K]{}
		return
	}
	if idx, ok := m.index[st.key]; ok && !m.disabled[idx] {
		m.focusIdx = idx
		m.syncedFocus = st
		return
	}
	if m.opts.FocusRepair == RepairClear || m.visibleCnt.Peek() == 0 {
		m.clearFocus()
		return
	}
	if nearest := m.nearestEnabled(m.focusIdx); nearest >= 0 {
		m.setFocusAt(nearest)
		return
	}
	m.clearFocus()
}

func (m *Model[K]) reconcileAnchor() {
	if !m.hasAnchor {
		return
	}
	if idx, ok := m.index[m.anchor]; ok && !m.disabled[idx] {
		return
	}
	if st := m.focusMemo.Peek(); st.has && m.focusIdx >= 0 && m.focusIdx < len(m.keys) && !m.disabled[m.focusIdx] {
		m.anchor = st.key
		m.rangeSpan = 0
		m.hasRangeSpan = false
		return
	}
	m.hasAnchor = false
	m.rangeSpan = 0
	m.hasRangeSpan = false
}

func (m *Model[K]) enforceDisallowEmpty() {
	if !m.opts.DisallowEmpty || m.opts.Mode == None || m.visibleCnt.Peek() == 0 {
		return
	}
	if m.visibleSelectedCountPeek() > 0 {
		return
	}
	idx := m.syncFocusIdx()
	if idx < 0 {
		idx = m.firstEnabled()
	}
	if idx < 0 {
		return
	}
	k := m.keys[idx]
	if m.opts.Mode == Single {
		m.keepOnlyKey(k)
	} else {
		m.selected.Add(k)
	}
	if !m.hasAnchor {
		m.anchor = k
		m.hasAnchor = true
		m.rangeSpan = 0
		m.hasRangeSpan = false
	}
}

// syncFocusIdx resolves the current focused index against m.focusMemo.Peek() so
// external updates from ui.List.Select are reflected and anchor stays synced.
func (m *Model[K]) syncFocusIdx() int {
	st := m.focusMemo.Peek()
	if !st.has {
		m.focusIdx = -1
		m.syncedFocus = focusState[K]{}
		return -1
	}
	if st != m.syncedFocus {
		m.syncedFocus = st
		if idx, ok := m.index[st.key]; ok && !m.disabled[idx] {
			m.focusIdx = idx
			m.anchor = st.key
			m.hasAnchor = true
			m.rangeSpan = 0
			m.hasRangeSpan = false
			return idx
		}
		m.focusIdx = -1
		return -1
	}
	if m.focusIdx >= 0 && m.focusIdx < len(m.keys) && m.keys[m.focusIdx] == st.key && !m.disabled[m.focusIdx] {
		return m.focusIdx
	}
	if idx, ok := m.index[st.key]; ok && !m.disabled[idx] {
		m.focusIdx = idx
		return idx
	}
	m.focusIdx = -1
	return -1
}

func (m *Model[K]) focusedVisibleEnabled() (K, bool) {
	if idx := m.syncFocusIdx(); idx >= 0 {
		return m.keys[idx], true
	}
	var zero K
	return zero, false
}

func (m *Model[K]) setFocusAt(idx int) {
	m.focusIdx = idx
	m.syncedFocus = focusState[K]{key: m.keys[idx], has: true}
	if m.focusMemo.Peek() != m.syncedFocus {
		m.focusSig.Set(m.syncedFocus.key)
	}
}

func (m *Model[K]) clearFocus() {
	m.focusIdx = -1
	m.syncedFocus = focusState[K]{}
	m.clearPending = true
	m.focusSig.Set(m.syncedFocus.key)
	// Consume the clear before another Set(0) in the same event batch.
	m.focusMemo.Peek()
}

func (m *Model[K]) setReplace(keys []K) {
	if len(keys) == 0 {
		m.selected.Clear()
		return
	}
	old := m.selected.PeekLen()
	kept := 0
	if old > 0 {
		clear(m.want)
		for _, k := range keys {
			if _, duplicate := m.want[k]; duplicate {
				continue
			}
			m.want[k] = struct{}{}
			if m.selected.PeekHas(k) {
				kept++
			}
		}
		if kept == old && kept == len(m.want) {
			return
		}
	}
	// Batch the exact changes without allocating a new set on each swap.
	m.listGen.Update(func(_ *int) {
		if old > 0 && kept == 0 {
			m.selected.Clear()
		} else if kept < old {
			m.removeUnwanted(m.previous, kept)
			// Native list edits may also select rows outside the last replacement.
			m.removeUnwanted(m.keys, kept)
		}
		m.previous = append(m.previous[:0], keys...)
		if m.selected.PeekLen() > kept {
			// Only the set can enumerate externally inserted off-list keys.
			m.selected.Replace(keys...)
			return
		}
		for _, k := range keys {
			if kept == 0 || !m.selected.PeekHas(k) {
				m.selected.Add(k)
			}
		}
	})
}

func (m *Model[K]) removeUnwanted(candidates []K, kept int) {
	for _, k := range candidates {
		if m.selected.PeekLen() == kept {
			return
		}
		if _, keep := m.want[k]; !keep && m.selected.PeekHas(k) {
			m.selected.Delete(k)
		}
	}
}

func (m *Model[K]) visibleSelectedCountPeek() int {
	if m.selected.PeekLen() == 0 {
		return 0
	}
	cnt := 0
	for i, k := range m.keys {
		if !m.disabled[i] && m.selected.PeekHas(k) {
			cnt++
		}
	}
	return cnt
}

func (m *Model[K]) hasOtherVisibleSelected(excluded K) bool {
	for i, k := range m.keys {
		if !m.disabled[i] && k != excluded && m.selected.PeekHas(k) {
			return true
		}
	}
	return false
}

func (m *Model[K]) firstEnabled() int {
	for i := range m.keys {
		if !m.disabled[i] {
			return i
		}
	}
	return -1
}

func (m *Model[K]) lastEnabled() int {
	for i := len(m.keys) - 1; i >= 0; i-- {
		if !m.disabled[i] {
			return i
		}
	}
	return -1
}

func (m *Model[K]) nearestEnabled(from int) int {
	n := len(m.keys)
	if n == 0 {
		return -1
	}
	if from < 0 {
		from = 0
	} else if from >= n {
		from = n - 1
	}
	for d := 0; from+d < n || from-d >= 0; d++ {
		if j := from + d; j < n && !m.disabled[j] {
			return j
		}
		if j := from - d; d > 0 && j >= 0 && !m.disabled[j] {
			return j
		}
	}
	return -1
}
