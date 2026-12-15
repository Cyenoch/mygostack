package form

import (
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

var nextRowKey atomic.Uint64

// ArrayRow is satisfied by any row struct embedding RowScope.
type ArrayRow interface {
	comparable
	rowMeta() *RowScope
}

// RowScope gives dynamic array row structs a stable monotonic Key, field registration,
// and automatic cleanup when removed from an ArrayField.
type RowScope struct {
	key    uint64
	form   *Form
	prefix string
	nodes  []fieldNode
}

// Key returns the stable monotonic identifier for this row (for ui.For / ReorderableList).
func (r *RowScope) Key() uint64 { return r.key }

func (r *RowScope) rowMeta() *RowScope          { return r }
func (r *RowScope) rootForm() *Form             { return r.form }
func (r *RowScope) namePrefix() string          { return r.prefix }
func (r *RowScope) isScopeActive() bool         { return true }
func (r *RowScope) isScopeActiveReactive() bool { return true }

func (r *RowScope) registerNode(n fieldNode) {
	r.nodes = append(r.nodes, n)
}

func (r *RowScope) dispose() {
	for _, n := range r.nodes {
		n.disposePending()
	}
}

// ArrayOption configures an ArrayField.
type ArrayOption[R ArrayRow] func(*ArrayField[R])

// WithArrayName assigns a field prefix name (e.g. "addresses" -> "addresses[0].city").
func WithArrayName[R ArrayRow](name string) ArrayOption[R] {
	return func(af *ArrayField[R]) { af.name = name }
}

// ArrayField manages a dynamic slice of row pointers with stable keys, structural+content
// Dirty() tracking, and row-level Watch/timer/dependency cleanup on removal.
type ArrayField[R ArrayRow] struct {
	reg         Registrar
	form        *Form
	name        string
	items       *ui.Signal[[]R]
	initRowsSig *ui.Signal[[]R]
}

// NewArrayField constructs a dynamic array field initialized from initItems via buildRow.
// Safe outside any window; never calls ui.Current() or ui.Watch.
func NewArrayField[Item any, R ArrayRow](
	reg Registrar,
	initItems []Item,
	buildRow func(Item) R,
	opts ...ArrayOption[R],
) *ArrayField[R] {
	af := &ArrayField[R]{
		reg:         reg,
		form:        reg.rootForm(),
		items:       ui.NewSignalFunc([]R(nil), slices.Equal),
		initRowsSig: ui.NewSignalFunc([]R(nil), slices.Equal),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(af)
		}
	}
	rows := make([]R, len(initItems))
	for i, item := range initItems {
		rows[i] = af.initRow(buildRow(item), i)
	}
	af.initRowsSig.Set(slices.Clone(rows))
	af.items.Set(rows)
	reg.registerNode(af)
	return af
}

func (af *ArrayField[R]) initRow(row R, idx int) R {
	meta := row.rowMeta()
	if meta.key == 0 {
		meta.key = nextRowKey.Add(1)
	}
	meta.form = af.form
	meta.prefix = fmt.Sprintf("%s[%d]", af.fullName(), idx)
	for _, n := range meta.nodes {
		n.setRootForm(af.form)
		n.refreshPrefix()
	}
	return row
}

func (af *ArrayField[R]) setRootForm(fm *Form) {
	af.form = fm
	for _, r := range af.items.Peek() {
		meta := r.rowMeta()
		meta.form = fm
		for _, n := range meta.nodes {
			n.setRootForm(fm)
		}
	}
	for _, r := range af.initRowsSig.Peek() {
		meta := r.rowMeta()
		meta.form = fm
		for _, n := range meta.nodes {
			n.setRootForm(fm)
		}
	}
}

func (af *ArrayField[R]) refreshPrefix() {
	af.reprefixRows(af.items.Peek())
}

func (af *ArrayField[R]) isDisposed() bool { return false }

func (af *ArrayField[R]) collectArrayNameMap(dst map[string]fieldNode) map[string]fieldNode {
	if !af.isActive() {
		return dst
	}
	if dst == nil {
		dst = make(map[string]fieldNode)
	}
	af.visitActiveLeaves(func(leaf fieldNode) bool {
		if name := leaf.fullName(); name != "" {
			dst[name] = leaf
		}
		return true
	})
	return dst
}

// WithName assigns a field prefix name (e.g. "addresses" -> "addresses[0].city").
func (af *ArrayField[R]) WithName(name string) *ArrayField[R] {
	af.name = name
	af.reprefixRows(af.items.Peek())
	return af
}

// Items returns the reactive slice signal of rows (compatible with ui.For and ReorderableList).
func (af *ArrayField[R]) Items() *ui.Signal[[]R] { return af.items }

// PeekItems returns the current row slice without subscribing.
func (af *ArrayField[R]) PeekItems() []R { return af.items.Peek() }

// Append adds row to the end of the array.
func (af *ArrayField[R]) Append(row R) R {
	cur := slices.Clone(af.items.Peek())
	r := af.initRow(row, len(cur))
	cur = append(cur, r)
	af.items.Set(cur)
	if af.form != nil {
		af.form.onFieldEdited()
	}
	return r
}

// Remove deletes the row with key, disposes its pending timers/contexts/dependencies,
// and updates indices.
func (af *ArrayField[R]) Remove(key uint64) {
	cur := af.items.Peek()
	idx := slices.IndexFunc(cur, func(r R) bool { return r.rowMeta().key == key })
	if idx < 0 {
		return
	}
	removed := cur[idx]
	next := slices.Delete(slices.Clone(cur), idx, idx+1)
	af.reprefixRows(next)
	af.items.Set(next)
	removed.rowMeta().dispose()
	if af.form != nil {
		af.form.onFieldEdited()
		af.form.onFieldSettled()
	}
}

// MoveMany reorders rows using fn (e.g. ui.MoveItems) while preserving row pointer identity.
func (af *ArrayField[R]) MoveMany(fn func([]R) []R) {
	if fn == nil {
		return
	}
	next := fn(slices.Clone(af.items.Peek()))
	af.reprefixRows(next)
	af.items.Set(next)
	if af.form != nil {
		af.form.onFieldEdited()
	}
}

// IndexOf returns a concrete *ui.Memo[int] for row's 0-based position (directly usable by ui.Textf),
// owned by the caller's current reactive.Owner.
func (af *ArrayField[R]) IndexOf(row R) *ui.Memo[int] {
	k := row.rowMeta().key
	return ui.NewMemo(func() int {
		rows := af.items.Get()
		for i, r := range rows {
			if r.rowMeta().key == k {
				return i
			}
		}
		return -1
	})
}

func (af *ArrayField[R]) reprefixRows(rows []R) {
	p := af.fullName()
	for i, r := range rows {
		meta := r.rowMeta()
		meta.prefix = fmt.Sprintf("%s[%d]", p, i)
		for _, n := range meta.nodes {
			n.refreshPrefix()
		}
	}
}

func (af *ArrayField[R]) fullName() string {
	p := af.reg.namePrefix()
	if p == "" {
		return af.name
	}
	if af.name == "" {
		return p
	}
	return p + "." + af.name
}

func (af *ArrayField[R]) isActive() bool         { return af.reg.isScopeActive() }
func (af *ArrayField[R]) isActiveReactive() bool { return af.reg.isScopeActiveReactive() }

func (af *ArrayField[R]) visitActiveLeaves(fn func(fieldNode) bool) bool {
	if !af.isActive() {
		return true
	}
	for _, r := range af.items.Peek() {
		for _, n := range r.rowMeta().nodes {
			if !n.visitActiveLeaves(fn) {
				return false
			}
		}
	}
	return true
}

func (af *ArrayField[R]) peekDirty() bool {
	rows := af.items.Peek()
	initRows := af.initRowsSig.Peek()
	if len(rows) != len(initRows) {
		return true
	}
	for i, r := range rows {
		m := r.rowMeta()
		if m.key != initRows[i].rowMeta().key {
			return true
		}
		for _, n := range m.nodes {
			if n.peekDirty() {
				return true
			}
		}
	}
	return false
}

func (af *ArrayField[R]) dirtyReactive() bool {
	rows := af.items.Get()
	initRows := af.initRowsSig.Get()
	dirty := len(rows) != len(initRows)
	for i, r := range rows {
		m := r.rowMeta()
		if i >= len(initRows) || m.key != initRows[i].rowMeta().key {
			dirty = true
		}
		for _, n := range m.nodes {
			if n.dirtyReactive() {
				dirty = true
			}
		}
	}
	return dirty
}

func (af *ArrayField[R]) statusValue() FieldStatus {
	for _, r := range af.items.Peek() {
		for _, n := range r.rowMeta().nodes {
			if st := n.statusValue(); st.Phase == FieldInvalid {
				return st
			}
		}
	}
	return FieldStatus{Phase: FieldIdle}
}

func (af *ArrayField[R]) validateSyncAndFlush(immediate bool) FieldPhase {
	worst := FieldValid
	for _, r := range af.items.Peek() {
		for _, n := range r.rowMeta().nodes {
			ph := n.validateSyncAndFlush(immediate)
			if ph == FieldInvalid {
				worst = FieldInvalid
			} else if (ph == FieldValidating || ph == FieldDebouncing) && worst != FieldInvalid {
				worst = ph
			}
		}
	}
	return worst
}

func (af *ArrayField[R]) applyServerError(_ string) {}
func (af *ArrayField[R]) clearIfValidOrReset()     {}

func (af *ArrayField[R]) resetToBaseline() {
	initRows := slices.Clone(af.initRowsSig.Peek())
	for _, r := range af.items.Peek() {
		if !slices.Contains(initRows, r) {
			r.rowMeta().dispose()
		}
	}
	af.reprefixRows(initRows)
	af.items.Set(initRows)
	for _, r := range initRows {
		for _, n := range r.rowMeta().nodes {
			n.resetToBaseline()
		}
	}
}

type arraySnapshot[R ArrayRow] struct {
	rows       []R
	fieldSnaps [][]any
}

func (af *ArrayField[R]) captureSnapshot() any {
	rows := slices.Clone(af.items.Peek())
	fieldSnaps := make([][]any, len(rows))
	for i, r := range rows {
		nodes := r.rowMeta().nodes
		fieldSnaps[i] = make([]any, len(nodes))
		for j, n := range nodes {
			fieldSnaps[i][j] = n.captureSnapshot()
		}
	}
	return arraySnapshot[R]{rows: rows, fieldSnaps: fieldSnaps}
}

func (af *ArrayField[R]) rebaseToSnapshot(raw any) {
	snap, ok := raw.(arraySnapshot[R])
	if !ok {
		return
	}
	af.initRowsSig.Set(slices.Clone(snap.rows))
	for i, r := range snap.rows {
		nodes := r.rowMeta().nodes
		for j, n := range nodes {
			if j < len(snap.fieldSnaps[i]) {
				n.rebaseToSnapshot(snap.fieldSnaps[i][j])
			}
		}
	}
}

func (af *ArrayField[R]) rebaseBaseline() {
	af.rebaseToSnapshot(af.captureSnapshot())
}

func (af *ArrayField[R]) disposePending() {
	for _, r := range af.items.Peek() {
		r.rowMeta().dispose()
	}
}

func (af *ArrayField[R]) focusIfBound() bool {
	for _, r := range af.items.Peek() {
		for _, n := range r.rowMeta().nodes {
			if n.statusValue().Phase == FieldInvalid && n.focusIfBound() {
				return true
			}
		}
	}
	return false
}

func (af *ArrayField[R]) addDependent(_ func()) func() { return func() {} }

func (af *ArrayField[R]) attachView(_ viewHost, _ elementRef) uint64 { return 0 }
func (af *ArrayField[R]) detachView(_ uint64)                          {}
