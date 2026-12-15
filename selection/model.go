package selection

import "github.com/egoist/mygo/ui"

type focusState[K comparable] struct {
	key K
	has bool
}

// Model coordinates multi-selection, range anchor, disabled-item skipping,
// focus tracking, and list reconciliation on top of MyGo's native reactive
// primitives (*ui.Set[K] and *ui.Signal[K]).
type Model[K comparable] struct {
	opts Options

	selected   *ui.Set[K]
	focusSig   *ui.Signal[K]
	focusVer   *ui.Signal[uint64]
	focusMemo  *ui.Memo[focusState[K]]
	focusSel   *ui.Selector[focusState[K]]
	visibleCnt *ui.Signal[int]
	listGen    *ui.Signal[int]

	// Reconciled deduplicated list snapshot, reused across Sync calls.
	keys     []K
	disabled []bool
	index    map[K]int

	focusIdx         int
	modelFocusActive bool
	modelFocusKey    K
	modelFocusVer    uint64
	syncedFocus      focusState[K]
	selfSetVer       uint64

	anchor       K
	hasAnchor    bool
	rangeSpan    int
	hasRangeSpan bool

	// Scratch buffer reused by bulk selection mutations to batch into Replace.
	buf []K
}

// Set returns the underlying fine-grained reactive set for direct zero-copy
// bridging to MyGo native collections (.SelectMany(sel.Set())).
func (m *Model[K]) Set() *ui.Set[K] { return m.selected }

// FocusSignal returns the underlying focus key signal for direct zero-copy
// bridging to MyGo native collections (.Select(sel.FocusSignal())).
func (m *Model[K]) FocusSignal() *ui.Signal[K] { return m.focusSig }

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
// subscribing reactively to focus changes.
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
		m.visibleCnt.Set(vis)
		m.listGen.Update(func(v int) int { return v + 1 })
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
		m.setClear()
		return
	}
	n := m.selected.PeekLen()
	if n == 0 {
		return
	}
	existing := m.selected.PeekKeys()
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
		m.modelFocusActive = false
		m.syncedFocus = focusState[K]{}
		return
	}
	if idx, ok := m.index[st.key]; ok && !m.disabled[idx] {
		m.focusIdx = idx
		m.modelFocusActive = true
		m.modelFocusKey = st.key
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
		m.setAdd(k)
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
		return -1
	}
	if m.focusIdx >= 0 && m.focusIdx < len(m.keys) && m.keys[m.focusIdx] == st.key && !m.disabled[m.focusIdx] {
		return m.focusIdx
	}
	if idx, ok := m.index[st.key]; ok && !m.disabled[idx] {
		m.focusIdx = idx
		return idx
	}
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
	k := m.keys[idx]
	m.focusIdx = idx
	target := focusState[K]{key: k, has: true}
	m.syncedFocus = target
	if m.modelFocusActive && m.modelFocusKey == k && m.focusMemo.Peek() == target {
		return
	}
	m.modelFocusActive = true
	m.modelFocusKey = k
	m.modelFocusVer++
	m.focusSig.Set(k)
	m.focusVer.Set(m.modelFocusVer)
}

func (m *Model[K]) clearFocus() {
	m.focusIdx = -1
	m.syncedFocus = focusState[K]{}
	if !m.modelFocusActive && !m.focusMemo.Peek().has {
		return
	}
	m.modelFocusActive = false
	var zero K
	m.modelFocusKey = zero
	m.modelFocusVer++
	m.focusVer.Set(m.modelFocusVer)
}

func (m *Model[K]) setAdd(k K) bool {
	if m.selected.PeekHas(k) {
		return false
	}
	m.selfSetVer++
	return m.selected.Set(k, true)
}

func (m *Model[K]) setDelete(k K) bool {
	if !m.selected.PeekHas(k) {
		return false
	}
	m.selfSetVer++
	return m.selected.Set(k, false)
}

func (m *Model[K]) setClear() bool {
	if m.selected.PeekLen() == 0 {
		return false
	}
	m.selfSetVer++
	return m.selected.Clear()
}

func (m *Model[K]) setReplace(keys []K) {
	if len(keys) == 0 {
		m.setClear()
		return
	}
	m.selfSetVer++
	m.selected.Replace(keys...)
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
