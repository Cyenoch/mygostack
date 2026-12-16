package selection

import "github.com/egoist/mygo/ui"

// Click handles a pointer click on item k with modifier keys:
//   - plain click selects k alone (in Single/Multiple) and moves focus/anchor
//   - Cmd+click toggles k in Multiple mode
//   - Shift+click extends the selection range from the anchor in Multiple mode
//     (on macOS where ui.Cmd == ui.Super, prior disjoint selections outside the
//     previous Shift span are retained; elsewhere Shift+click replaces them unless
//     Cmd is also held)
//
// Unknown or disabled keys are ignored.
func (m *Model[K]) Click(k K, mods ui.Modifiers) {
	idx, ok := m.index[k]
	if !ok || m.disabled[idx] {
		return
	}
	switch m.opts.Mode {
	case None:
		m.setFocusAt(idx)
	case Single:
		m.selectOnlyAt(idx)
	case Multiple:
		switch {
		case mods&ui.Shift != 0:
			m.extendTo(idx, mods&ui.Cmd != 0)
		case mods&ui.Cmd != 0:
			m.toggleAt(idx)
		default:
			m.selectOnlyAt(idx)
		}
	}
}

// HandleKey processes keyboard navigation and selection commands:
//   - Arrow keys (Up/Down, plus Left/Right when Columns > 1), Home/End, PageUp/PageDown
//   - Shift+navigation extends selection range from the anchor in Multiple mode
//   - Ctrl+navigation (on non-macOS platforms where ui.Cmd == ui.Ctrl) moves focus
//     without changing selection
//   - Cmd+A selects all visible enabled items in Multiple mode
//   - Space (or Ctrl+Space on non-macOS platforms) toggles the focused item
//   - Escape clears selection (returns true only when selection actually changed)
func (m *Model[K]) HandleKey(ev ui.KeyEvent) bool {
	if ev.Key == ui.KeyEscape && ev.Mods == 0 {
		if m.opts.Mode == None || m.selected.PeekLen() == 0 {
			return false
		}
		return m.clearSelection()
	}
	if m.visibleCnt.Peek() == 0 {
		return false
	}
	if ev.Key == ui.KeyA && ev.Mods == ui.Cmd {
		if m.opts.Mode != Multiple {
			return false
		}
		m.SelectAll()
		return true
	}
	if ev.Key == ui.KeySpace && (ev.Mods == 0 || (ev.Mods == ui.Ctrl && ui.Cmd == ui.Ctrl)) {
		if m.opts.Mode == None {
			return false
		}
		idx := m.syncFocusIdx()
		if idx < 0 {
			return false
		}
		m.toggleAt(idx)
		return true
	}

	const (
		navSelect = iota + 1
		navExtend
		navFocus
	)
	how := 0
	switch {
	case ev.Mods == 0:
		how = navSelect
	case ev.Mods == ui.Shift:
		if m.opts.Mode == Multiple {
			how = navExtend
		} else {
			how = navSelect
		}
	case ev.Mods == ui.Ctrl && ui.Cmd == ui.Ctrl:
		how = navFocus
	default:
		return false
	}
	if m.opts.Mode == None {
		how = navFocus
	}

	cur := m.syncFocusIdx()
	target, handled := m.navTarget(cur, ev.Key)
	if !handled {
		return false
	}
	if target < 0 {
		return true
	}
	switch how {
	case navSelect:
		m.selectOnlyAt(target)
	case navExtend:
		m.extendFromCur(cur, target)
	case navFocus:
		m.setFocusAt(target)
	}
	return true
}

// OnKey returns a ui.Element.OnKey handler that yields when the focused element
// takes text input (ui.Context.FocusTakesText), optionally invokes onActivate
// when Enter is pressed on the focused item, and delegates remaining keys to
// HandleKey.
func (m *Model[K]) OnKey(onActivate func(K)) func(ui.KeyEvent) bool {
	return func(ev ui.KeyEvent) bool {
		if ui.Current().FocusTakesText() {
			return false
		}
		if ev.Key == ui.KeyEnter && ev.Mods == 0 {
			if onActivate == nil {
				return false
			}
			if k, ok := m.focusedVisibleEnabled(); ok {
				onActivate(k)
				return true
			}
			return false
		}
		return m.HandleKey(ev)
	}
}

// SelectOnly selects k alone (if visible and enabled) and sets anchor and focus
// to k. In Mode None it moves focus to k without modifying selection.
func (m *Model[K]) SelectOnly(k K) {
	idx, ok := m.index[k]
	if !ok || m.disabled[idx] {
		return
	}
	if m.opts.Mode == None {
		m.setFocusAt(idx)
		return
	}
	m.selectOnlyAt(idx)
}

// Toggle toggles selection of k (if visible and enabled) and moves focus and
// anchor to k. Respects Mode and DisallowEmpty.
func (m *Model[K]) Toggle(k K) {
	idx, ok := m.index[k]
	if !ok || m.disabled[idx] {
		return
	}
	if m.opts.Mode == None {
		m.setFocusAt(idx)
		return
	}
	m.toggleAt(idx)
}

// SelectRange adds all enabled items between from and to (inclusive) to the
// selection in Multiple mode, sets anchor to from and moves focus to to. In
// Single mode it selects to (or from if to is disabled).
func (m *Model[K]) SelectRange(from, to K) {
	i1, ok1 := m.index[from]
	i2, ok2 := m.index[to]
	if !ok1 || !ok2 {
		return
	}
	switch m.opts.Mode {
	case None:
		if !m.disabled[i2] {
			m.setFocusAt(i2)
		}
	case Single:
		if !m.disabled[i2] {
			m.selectOnlyAt(i2)
		} else if !m.disabled[i1] {
			m.selectOnlyAt(i1)
		}
	case Multiple:
		lo, hi := min(i1, i2), max(i1, i2)
		m.addRange(lo, hi)

		focusTarget := i2
		if m.disabled[i2] {
			focusTarget = m.nearestEnabledInRange(i2, i1)
		}
		if !m.disabled[i1] {
			m.anchor = from
			m.hasAnchor = true
		} else if first := m.nearestEnabledInRange(i1, i2); first >= 0 {
			m.anchor = m.keys[first]
			m.hasAnchor = true
		}
		m.rangeSpan = 0
		m.hasRangeSpan = false
		if focusTarget >= 0 {
			m.setFocusAt(focusTarget)
		}
	}
}

// Select adds each valid, enabled key in keys to the selection. In Single mode,
// the last valid enabled key becomes the sole selection.
func (m *Model[K]) Select(keys ...K) {
	if m.opts.Mode == None || len(keys) == 0 {
		return
	}
	if m.opts.Mode == Single {
		var last K
		found := false
		for _, k := range keys {
			if idx, ok := m.index[k]; ok && !m.disabled[idx] {
				last = k
				found = true
			}
		}
		if found {
			m.SelectOnly(last)
		}
		return
	}
	if len(keys) == 1 {
		k := keys[0]
		if idx, ok := m.index[k]; ok && !m.disabled[idx] {
			m.selected.Add(k)
			m.rangeSpan = 0
			m.hasRangeSpan = false
		}
		return
	}
	added := false
	m.buf = m.buf[:0]
	if m.selected.PeekLen() > 0 {
		m.buf = append(m.buf, m.selected.PeekKeys()...)
	}
	for _, k := range keys {
		if idx, ok := m.index[k]; ok && !m.disabled[idx] && !m.selected.PeekHas(k) {
			m.buf = append(m.buf, k)
			added = true
		}
	}
	if !added {
		return
	}
	m.rangeSpan = 0
	m.hasRangeSpan = false
	m.setReplace(m.buf)
}

// Replace atomically selects only the visible, enabled keys without moving
// focus. The first such key starts the next range and is the sole selection
// in Single mode. With no valid keys, Replace follows Clear's DisallowEmpty rule.
func (m *Model[K]) Replace(keys ...K) {
	if m.opts.Mode == None {
		return
	}
	m.buf = m.buf[:0]
	for _, k := range keys {
		if m.isVisibleEnabled(k) {
			m.buf = append(m.buf, k)
			if m.opts.Mode == Single {
				break
			}
		}
	}
	if len(m.buf) == 0 {
		m.Clear()
		return
	}
	m.syncFocusIdx()
	m.anchor = m.buf[0]
	m.hasAnchor = true
	m.rangeSpan = 0
	m.hasRangeSpan = false
	m.setReplace(m.buf)
}

// Deselect removes each key in keys from the selection while respecting
// DisallowEmpty (at least one visible enabled item remains selected when the
// visible list has enabled items).
func (m *Model[K]) Deselect(keys ...K) {
	if m.opts.Mode == None || len(keys) == 0 || m.selected.PeekLen() == 0 {
		return
	}
	if len(keys) == 1 {
		k := keys[0]
		if !m.selected.PeekHas(k) {
			return
		}
		if m.opts.DisallowEmpty && !m.canDeselect(k) {
			return
		}
		m.rangeSpan = 0
		m.hasRangeSpan = false
		m.selected.Delete(k)
		return
	}

	drop := make(map[K]struct{}, len(keys))
	hasCandidate := false
	for _, k := range keys {
		if m.selected.PeekHas(k) {
			drop[k] = struct{}{}
			hasCandidate = true
		}
	}
	if !hasCandidate {
		return
	}

	visSel := 0
	if m.opts.DisallowEmpty && m.visibleCnt.Peek() > 0 {
		visSel = m.visibleSelectedCountPeek()
	}

	existing := m.selected.PeekKeys()
	m.buf = m.buf[:0]
	changed := false
	for _, k := range existing {
		if _, wantDrop := drop[k]; !wantDrop {
			m.buf = append(m.buf, k)
			continue
		}
		if m.opts.DisallowEmpty && m.isVisibleEnabled(k) {
			if visSel <= 1 {
				m.buf = append(m.buf, k)
				continue
			}
			visSel--
		}
		changed = true
	}
	if !changed {
		return
	}
	m.rangeSpan = 0
	m.hasRangeSpan = false
	m.setReplace(m.buf)
}

// SelectAll selects all visible enabled keys in Multiple mode without
// removing hidden off-list keys when KeepMissing is configured.
func (m *Model[K]) SelectAll() {
	if m.opts.Mode != Multiple {
		return
	}
	vis := m.visibleCnt.Peek()
	if vis == 0 || (m.visibleSelectedCountPeek() == vis && m.allSelectedClean(vis)) {
		return
	}
	m.buf = m.buf[:0]
	if m.opts.Prune == KeepMissing && m.selected.PeekLen() > 0 {
		for _, k := range m.selected.PeekKeys() {
			if _, in := m.index[k]; !in {
				m.buf = append(m.buf, k)
			}
		}
	}
	for i, k := range m.keys {
		if !m.disabled[i] {
			m.buf = append(m.buf, k)
		}
	}
	m.rangeSpan = 0
	m.hasRangeSpan = false
	m.setReplace(m.buf)
}

// ToggleAllVisible toggles the selection of all visible enabled items in
// Multiple mode: if all visible enabled items are selected (Checked), they are
// deselected (retaining one if DisallowEmpty, and retaining off-list keys in
// KeepMissing); otherwise all visible enabled items are selected.
func (m *Model[K]) ToggleAllVisible() {
	if m.opts.Mode != Multiple {
		return
	}
	vis := m.visibleCnt.Peek()
	if vis == 0 {
		return
	}
	if m.visibleSelectedCountPeek() < vis {
		m.SelectAll()
		return
	}
	if m.opts.DisallowEmpty && vis == 1 && m.allSelectedClean(1) {
		return
	}

	m.buf = m.buf[:0]
	if m.opts.Prune == KeepMissing && m.selected.PeekLen() > 0 {
		for _, k := range m.selected.PeekKeys() {
			if _, in := m.index[k]; !in {
				m.buf = append(m.buf, k)
			}
		}
	}
	if m.opts.DisallowEmpty {
		if fk, ok := m.focusedVisibleEnabled(); ok {
			m.buf = append(m.buf, fk)
		} else if first := m.firstEnabled(); first >= 0 {
			m.buf = append(m.buf, m.keys[first])
		}
	}
	m.rangeSpan = 0
	m.hasRangeSpan = false
	m.setReplace(m.buf)
}

// Clear clears the selection. When DisallowEmpty is enabled and at least one
// visible enabled item exists, one visible enabled item remains selected.
func (m *Model[K]) Clear() {
	m.clearSelection()
}

func (m *Model[K]) allSelectedClean(wantVis int) bool {
	if m.selected.PeekLen() == wantVis {
		return true
	}
	if m.opts.Prune != KeepMissing {
		return false
	}
	for i, k := range m.keys {
		if m.disabled[i] && m.selected.PeekHas(k) {
			return false
		}
	}
	return true
}

func (m *Model[K]) clearSelection() bool {
	m.hasAnchor = false
	m.rangeSpan = 0
	m.hasRangeSpan = false
	if m.opts.Mode == None {
		return m.selected.Clear()
	}
	if m.opts.DisallowEmpty && m.visibleCnt.Peek() > 0 {
		visSel := m.visibleSelectedCountPeek()
		if visSel == 1 && m.selected.PeekLen() == 1 {
			return false
		}
		var keep K
		hasKeep := false
		if fk, ok := m.focusedVisibleEnabled(); ok && (visSel == 0 || m.selected.PeekHas(fk)) {
			keep = fk
			hasKeep = true
		} else if visSel > 0 {
			for i, k := range m.keys {
				if !m.disabled[i] && m.selected.PeekHas(k) {
					keep = k
					hasKeep = true
					break
				}
			}
		} else if first := m.firstEnabled(); first >= 0 {
			keep = m.keys[first]
			hasKeep = true
		}
		if hasKeep {
			return m.keepOnlyKey(keep)
		}
	}
	return m.selected.Clear()
}

// Focus moves focus to k if k is present and enabled, reporting whether focus
// moved. Selection is not modified.
func (m *Model[K]) Focus(k K) bool {
	idx, ok := m.index[k]
	if !ok || m.disabled[idx] {
		return false
	}
	m.setFocusAt(idx)
	return true
}

// MoveFocus moves focus by delta enabled/index steps (skipping disabled items
// and honoring Wrap for single-step moves). When extend is true in Multiple mode,
// selection is extended from the anchor to the new focused item; in Single mode
// with extend true, the new focused item is selected alone.
func (m *Model[K]) MoveFocus(delta int, extend bool) bool {
	if m.visibleCnt.Peek() == 0 {
		return false
	}
	cur := m.syncFocusIdx()
	if delta == 0 {
		return cur >= 0
	}
	var target int
	if cur < 0 {
		if delta > 0 {
			target = m.firstEnabled()
		} else {
			target = m.lastEnabled()
		}
	} else {
		target = m.stepDelta(cur, delta)
	}
	if target < 0 || target == cur {
		return false
	}
	if extend {
		switch m.opts.Mode {
		case Multiple:
			m.extendFromCur(cur, target)
		case Single:
			m.selectOnlyAt(target)
		default:
			m.setFocusAt(target)
		}
		return true
	}
	m.setFocusAt(target)
	return true
}

func (m *Model[K]) selectOnlyAt(idx int) {
	k := m.keys[idx]
	m.keepOnlyKey(k)
	m.anchor = k
	m.hasAnchor = true
	m.rangeSpan = 0
	m.hasRangeSpan = false
	m.setFocusAt(idx)
}

func (m *Model[K]) keepOnlyKey(k K) bool {
	n := m.selected.PeekLen()
	if n == 1 && m.selected.PeekHas(k) {
		return false
	}
	if n == 0 {
		return m.selected.Set(k, true)
	}
	m.buf = append(m.buf[:0], k)
	m.setReplace(m.buf)
	return true
}

func (m *Model[K]) toggleAt(idx int) {
	k := m.keys[idx]
	if m.opts.Mode == Single {
		if m.selected.PeekHas(k) {
			if !m.opts.DisallowEmpty {
				m.selected.Delete(k)
			}
		} else {
			m.keepOnlyKey(k)
		}
	} else {
		if m.selected.PeekHas(k) {
			if !m.opts.DisallowEmpty || m.canDeselect(k) {
				m.selected.Delete(k)
			}
		} else {
			m.selected.Add(k)
		}
	}
	m.anchor = k
	m.hasAnchor = true
	m.rangeSpan = 0
	m.hasRangeSpan = false
	m.setFocusAt(idx)
}

func (m *Model[K]) isVisibleEnabled(k K) bool {
	idx, ok := m.index[k]
	return ok && !m.disabled[idx]
}

func (m *Model[K]) canDeselect(k K) bool {
	if m.visibleCnt.Peek() == 0 || !m.isVisibleEnabled(k) {
		return true
	}
	return m.hasOtherVisibleSelected(k)
}

func (m *Model[K]) addRange(lo, hi int) {
	added := false
	for j := lo; j <= hi; j++ {
		if !m.disabled[j] && !m.selected.PeekHas(m.keys[j]) {
			added = true
			break
		}
	}
	if !added {
		return
	}
	if m.selected.PeekLen() == 0 && lo == hi {
		m.selected.Add(m.keys[lo])
		return
	}
	m.buf = m.buf[:0]
	if m.selected.PeekLen() > 0 {
		m.buf = append(m.buf, m.selected.PeekKeys()...)
	}
	for j := lo; j <= hi; j++ {
		if !m.disabled[j] && !m.selected.PeekHas(m.keys[j]) {
			m.buf = append(m.buf, m.keys[j])
		}
	}
	m.setReplace(m.buf)
}

func (m *Model[K]) extendFromCur(cur, target int) {
	if !m.hasAnchor {
		anchorIdx := cur
		if anchorIdx < 0 {
			anchorIdx = target
		}
		m.anchor = m.keys[anchorIdx]
		m.hasAnchor = true
		m.rangeSpan = 0
		m.hasRangeSpan = false
	}
	m.extendTo(target, false)
}

func (m *Model[K]) extendTo(idx int, keep bool) {
	if !m.hasAnchor {
		m.selectOnlyAt(idx)
		return
	}
	p, ok := m.index[m.anchor]
	if !ok || m.disabled[p] {
		m.selectOnlyAt(idx)
		return
	}
	n := len(m.keys)
	lo, hi := min(p, idx), max(p, idx)

	m.buf = m.buf[:0]
	changed := false

	switch {
	case keep || ui.Cmd == ui.Super:
		rLo, rHi := -1, -1
		if m.hasRangeSpan {
			last := max(0, min(p+m.rangeSpan, n-1))
			rLo, rHi = min(p, last), max(p, last)
		}
		if m.selected.PeekLen() > 0 {
			for _, k := range m.selected.PeekKeys() {
				if kIdx, in := m.index[k]; in {
					if rLo >= 0 && kIdx >= rLo && kIdx <= rHi && (kIdx < lo || kIdx > hi) {
						changed = true
						continue
					}
				}
				m.buf = append(m.buf, k)
			}
		}
	default:
		if m.selected.PeekLen() > 0 {
			for _, k := range m.selected.PeekKeys() {
				kIdx, in := m.index[k]
				if !in {
					if m.opts.Prune == KeepMissing {
						m.buf = append(m.buf, k)
					} else {
						changed = true
					}
					continue
				}
				if kIdx < lo || kIdx > hi {
					changed = true
					continue
				}
				m.buf = append(m.buf, k)
			}
		}
	}

	for j := lo; j <= hi; j++ {
		if !m.disabled[j] && !m.selected.PeekHas(m.keys[j]) {
			m.buf = append(m.buf, m.keys[j])
			changed = true
		}
	}
	if changed {
		m.setReplace(m.buf)
	}
	m.rangeSpan = idx - p
	m.hasRangeSpan = true
	m.setFocusAt(idx)
}

func (m *Model[K]) navTarget(cur int, key ui.Key) (int, bool) {
	cols := m.opts.Columns
	if cols <= 1 {
		switch key {
		case ui.KeyDown:
			if cur < 0 {
				return m.firstEnabled(), true
			}
			return m.stepOne(cur, 1), true
		case ui.KeyUp:
			if cur < 0 {
				return m.lastEnabled(), true
			}
			return m.stepOne(cur, -1), true
		case ui.KeyHome:
			return m.firstEnabled(), true
		case ui.KeyEnd:
			return m.lastEnabled(), true
		case ui.KeyPageDown:
			if cur < 0 {
				return m.firstEnabled(), true
			}
			return m.stepDelta(cur, m.opts.PageSize), true
		case ui.KeyPageUp:
			if cur < 0 {
				return m.lastEnabled(), true
			}
			return m.stepDelta(cur, -m.opts.PageSize), true
		default:
			return -1, false
		}
	}

	switch key {
	case ui.KeyRight:
		if cur < 0 {
			return m.firstEnabled(), true
		}
		return m.stepOne(cur, 1), true
	case ui.KeyLeft:
		if cur < 0 {
			return m.lastEnabled(), true
		}
		return m.stepOne(cur, -1), true
	case ui.KeyDown:
		if cur < 0 {
			return m.firstEnabled(), true
		}
		return m.stepGridVertical(cur, 1, cols), true
	case ui.KeyUp:
		if cur < 0 {
			return m.lastEnabled(), true
		}
		return m.stepGridVertical(cur, -1, cols), true
	case ui.KeyHome:
		return m.firstEnabled(), true
	case ui.KeyEnd:
		return m.lastEnabled(), true
	case ui.KeyPageDown:
		if cur < 0 {
			return m.firstEnabled(), true
		}
		step := max(cols, (m.opts.PageSize/cols)*cols)
		return m.stepDelta(cur, step), true
	case ui.KeyPageUp:
		if cur < 0 {
			return m.lastEnabled(), true
		}
		step := max(cols, (m.opts.PageSize/cols)*cols)
		return m.stepDelta(cur, -step), true
	default:
		return -1, false
	}
}

func (m *Model[K]) stepOne(cur, dir int) int {
	n := len(m.keys)
	for j := cur + dir; j >= 0 && j < n; j += dir {
		if !m.disabled[j] {
			return j
		}
	}
	if !m.opts.Wrap {
		return -1
	}
	start := 0
	if dir < 0 {
		start = n - 1
	}
	for j := start; j != cur; j += dir {
		if !m.disabled[j] {
			return j
		}
	}
	return -1
}

func (m *Model[K]) stepDelta(cur, delta int) int {
	if delta == 1 {
		return m.stepOne(cur, 1)
	}
	if delta == -1 {
		return m.stepOne(cur, -1)
	}
	n := len(m.keys)
	target := cur + delta
	if target < 0 {
		return m.firstEnabled()
	}
	if target >= n {
		return m.lastEnabled()
	}
	if !m.disabled[target] {
		return target
	}
	dir := 1
	if delta < 0 {
		dir = -1
	}
	for j := target + dir; j >= 0 && j < n; j += dir {
		if !m.disabled[j] {
			return j
		}
	}
	for j := target - dir; j != cur && j >= 0 && j < n; j -= dir {
		if !m.disabled[j] {
			return j
		}
	}
	return -1
}

func (m *Model[K]) stepGridVertical(cur, dir, cols int) int {
	n := len(m.keys)
	col := cur % cols
	if dir > 0 {
		for j := cur + cols; j < n; j += cols {
			if !m.disabled[j] {
				return j
			}
		}
		lastRow := (n - 1) / cols
		if cur/cols < lastRow {
			rowStart := lastRow * cols
			for j := n - 1; j >= rowStart; j-- {
				if !m.disabled[j] {
					return j
				}
			}
		}
		if m.opts.Wrap {
			for j := col; j < cur; j += cols {
				if !m.disabled[j] {
					return j
				}
			}
		}
		return -1
	}

	for j := cur - cols; j >= 0; j -= cols {
		if !m.disabled[j] {
			return j
		}
	}
	if m.opts.Wrap {
		lastRowStart := ((n - 1) / cols) * cols
		j := lastRowStart + col
		if j >= n {
			j -= cols
		}
		for ; j > cur; j -= cols {
			if !m.disabled[j] {
				return j
			}
		}
	}
	return -1
}

func (m *Model[K]) nearestEnabledInRange(from, to int) int {
	dir := 1
	if to < from {
		dir = -1
	}
	for j := from; ; j += dir {
		if !m.disabled[j] {
			return j
		}
		if j == to {
			return -1
		}
	}
}
