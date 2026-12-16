package table

import (
	"cmp"
	"maps"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
)

// ColumnLayout enables native width and order state plus visibility and pinning.
// It is required by UIColumns and SetWidth. Unpinned columns with zero width
// share the remaining space in ui.Table.
func ColumnLayout() Feature { return func(c *config) { c.layout = true } }

// Header sets presentation options. The field determines ID and sortability.
func (c Column[T]) Header(header ui.TableColumn) Column[T] {
	header.ID = c.header.ID
	if header.Title == "" {
		header.Title = header.ID
	}
	header.Sortable = c.compare != nil && !header.RowHeader
	if !validWidth(header.MinWidth) || !validWidth(header.MaxWidth) || !validWidth(header.Width) || header.MaxWidth > 0 && header.MaxWidth < header.MinWidth {
		panic("table: invalid column dimensions for " + header.ID)
	}
	c.header = header
	return c
}

// Pin specifies the fixed side of a column.
type Pin uint8

const (
	Unpinned Pin = iota
	Left
	Right
)

// PositionedColumn has an offset in DIPs from its pinned edge.
type PositionedColumn struct {
	ui.TableColumn
	Offset float32
}

// Layout partitions visible columns while preserving order within each side.
type Layout struct {
	Left, Center, Right []PositionedColumn
	native              []ui.TableColumn
}

type columnOrder struct {
	preferred []string
	published []string
}

// Layout shares the effective visible order and widths with ui.Table.Columns.
// Pinned flex columns use the exported header width without a saved override.
// Use RestoreLayout to replace all preferences, including omitted widths.
func (g *Table[T]) Layout() *ui.Signal[ui.TableLayout] { return g.layout }

type reader[T any] struct {
	s *ui.Signal[T]
}

func (r reader[T]) Get() T  { return r.s.Get() }
func (r reader[T]) Peek() T { return r.s.Peek() }

// ColumnsVersion requires ColumnLayout and returns a read-only signal that
// increments only when column visibility, pin side, or visible order changes.
// Plain width changes do not increment it.
func (g *Table[T]) ColumnsVersion() ui.Reader[uint64] {
	if g.colVer == nil {
		return nil
	}
	return reader[uint64]{g.colVer}
}

// SetOrder sets the preferred column order, placing columns first followed by
// any omitted columns in their previous order. Pin partitions still group
// visible columns into Left, Unpinned, and Right.
func (g *Table[T]) SetOrder(columns ...ColumnRef) {
	if g.layout == nil {
		panic("table: layout unavailable")
	}
	requested := make([]string, len(columns))
	for i, col := range columns {
		requested[i] = g.layoutHeader(col).ID
	}
	g.setPreferredOrder(requested)
	visible := g.publishOrder()
	l := g.layout.Peek()
	if !slices.Equal(l.Order, visible) {
		l.Order = visible
		g.layout.Set(l)
	}
}

// RestoreLayout applies saved order and widths before returning. It records
// the preferred order even when it matches the current pinned partitions.
// An omitted width restores the declared default even when a pin masks a
// flex preference. For resizable unpinned columns, Layout publishes that
// reset as an explicit width so a mounted table also drops its old width.
func (g *Table[T]) RestoreLayout(saved ui.TableLayout) {
	// MyGo falls back to the header copied at mount for missing overrides.
	pins := g.pins.Peek()
	widths := copyWidths(saved.Widths)
	for id := range g.layout.Peek().Widths {
		if _, ok := widths[id]; ok || pins[id] != Unpinned {
			continue
		}
		if c, ok := g.columns[id]; ok && !c.header.Fixed {
			widths[id] = columnWidth(c.header, c.header.Width, Unpinned)
		}
	}
	clear(g.pinnedFlex)
	g.setPreferredOrder(saved.Order)
	g.layout.Set(ui.TableLayout{Order: g.publishOrder(), Widths: widths})
}

// VisibleColumns tracks layout changes and returns a read-only snapshot for custom renderers.
func (g *Table[T]) VisibleColumns() *Layout { return g.positions.Get() }

// UIColumns requires ColumnLayout and borrows the read-only native headers
// for mounting without subscribing the caller to layout changes.
// It preserves Width == 0 for unpinned columns so ui.Table can size them.
// Rebuild the table subtree on visibility or pin changes. Native Frozen
// supports the leading edge only.
func (g *Table[T]) UIColumns() []ui.TableColumn { return g.positions.Peek().native }

func (g *Table[T]) layoutHeader(column ColumnRef) ui.TableColumn {
	id := columnID(column)
	c, ok := g.LookupColumn(id)
	if !ok || g.layout == nil {
		panic("table: layout unavailable for " + id)
	}
	return c.header
}

// SetVisible shows or hides a column without losing its width and pin.
func (g *Table[T]) SetVisible(column ColumnRef, visible bool) {
	id := g.layoutHeader(column).ID
	g.hidden.Set(id, !visible)
}

// SetPin moves a column into a fixed partition or back to the center.
func (g *Table[T]) SetPin(column ColumnRef, pin Pin) {
	id := g.layoutHeader(column).ID
	if pin > Right {
		panic("table: invalid pin for " + id)
	}
	pins := maps.Clone(g.pins.Peek())
	if pin == Unpinned {
		delete(pins, id)
	} else {
		pins[id] = pin
	}
	g.pins.Set(pins)
}

func validWidth(v float32) bool { return v >= 0 && v <= math.MaxFloat32 }

func columnWidth(c ui.TableColumn, w float32, pin Pin) float32 {
	if w == 0 {
		if pin == Unpinned {
			return 0
		}
		w = cmp.Or(c.Width, c.MinWidth, 60) // MyGo's minimum flex width is 60 DIPs.
	}
	if !validWidth(w) {
		panic("table: invalid width for " + c.ID)
	}
	if c.MaxWidth > 0 {
		w = min(w, c.MaxWidth)
	}
	if pin != Unpinned {
		w = max(w, 16) // MyGo renders sized columns at least 16 DIPs wide.
	}
	return max(w, c.MinWidth)
}

// SetWidth requires ColumnLayout and clamps positive widths to the column limits.
// Zero requests flex sizing, even with a declared width. While pinned, flex
// columns use their declared width, minimum width, or 60 DIPs in that order.
// Rebuild the table to apply changes to native Fixed headers or to reset a
// pinned column mounted with a user-supplied width.
func (g *Table[T]) SetWidth(column ColumnRef, width float32) {
	c := g.layoutHeader(column)
	l := g.layout.Peek()
	l.Widths = copyWidths(l.Widths)
	if width != 0 {
		width = columnWidth(c, width, g.pins.Peek()[c.ID])
	}
	l.Widths[c.ID] = width
	g.layout.Set(l)
}

func copyWidths(widths map[string]float32) map[string]float32 {
	if widths == nil {
		return make(map[string]float32)
	}
	return maps.Clone(widths)
}

func (g *Table[T]) installLayout(columns []Column[T]) {
	ids := make([]string, len(columns))
	pins := make(map[string]Pin)
	for i, c := range columns {
		ids[i] = c.header.ID
		if c.header.Frozen {
			pins[ids[i]] = Left
		}
	}
	g.pins = ui.NewSignalFunc(pins, maps.Equal[map[string]Pin, map[string]Pin])
	g.hidden = ui.NewSet[string]()
	g.layout = ui.NewSignalFunc(ui.TableLayout{}, ui.TableLayout.Equal)
	// MyGo treats a zero override as scrollable even on a frozen header.
	// Omit it while pinned so any positive override is an explicit resize.
	g.pinnedFlex = make(map[string]bool)
	ui.WatchFunc(func() ui.TableLayout {
		if len(g.pins.Get()) == 0 && len(g.pinnedFlex) == 0 {
			return ui.TableLayout{}
		}
		return g.layout.Get()
	}, func(l, prev ui.TableLayout) {
		pins := g.pins.Peek()
		flex := g.pinnedFlex
		// Native drags retain every override. Only a snapshot restore can
		// drop one, apart from the pinned zeros we omit below.
		for id, width := range prev.Widths {
			if _, ok := l.Widths[id]; !ok && !(width == 0 && flex[id]) {
				clear(flex)
				break
			}
		}
		var widths map[string]float32
		for id := range flex {
			if _, ok := l.Widths[id]; ok {
				delete(flex, id)
			} else if pins[id] == Unpinned {
				delete(flex, id)
				if widths == nil {
					widths = copyWidths(l.Widths)
				}
				widths[id] = 0
			}
		}
		for id := range pins {
			if w, ok := l.Widths[id]; ok && w == 0 {
				flex[id] = true
				if widths == nil {
					widths = maps.Clone(l.Widths)
				}
				delete(widths, id)
			}
		}
		if widths != nil {
			l.Widths = widths
			g.layout.Set(l)
		}
	}, nil)
	// Preserve the user's order across successive pin and visibility changes.
	// Only an external restore or a native drag supplies a new preference.
	order := ui.NewMemoFunc(func() []string { return g.layout.Get().Order }, slices.Equal[[]string])
	g.order = &columnOrder{preferred: ids}
	g.colVer = ui.NewSignal(uint64(0))
	prevOrder := slices.Clone(g.publishOrder())
	prevPins := visiblePins(prevOrder, pins, nil)
	ui.WatchFunc(func() []string {
		g.pins.Get()
		g.hidden.Len()
		return order.Get()
	}, func(requested, _ []string) {
		if !slices.Equal(requested, g.order.published) {
			g.setPreferredOrder(requested)
		}
		visible := g.publishOrder()
		if !slices.Equal(visible, requested) {
			l := g.layout.Peek()
			l.Order = visible
			g.layout.Set(l)
		}
		curPins := g.pins.Peek()
		if !structureEqual(visible, curPins, prevOrder, prevPins) {
			prevOrder = slices.Clone(visible)
			prevPins = visiblePins(visible, curPins, prevPins)
			g.colVer.Set(g.colVer.Peek() + 1)
		}
	}, nil)
	g.positions = ui.NewMemo(func() *Layout {
		l := g.layout.Get()
		pins := g.pins.Get()
		out := &Layout{}
		out.native = make([]ui.TableColumn, 0, len(l.Order))
		var left float32
		for _, id := range l.Order {
			h := g.columns[id].header
			h.Sortable = h.Sortable && g.sort != nil
			h.Frozen = pins[id] == Left
			width, ok := l.Widths[id]
			if !ok {
				width = h.Width
			}
			h.Width = columnWidth(h, width, pins[id])
			out.native = append(out.native, h)
			p := PositionedColumn{TableColumn: h}
			switch pins[id] {
			case Left:
				p.Offset = left
				left += h.Width
				out.Left = append(out.Left, p)
			case Right:
				out.Right = append(out.Right, p)
			case Unpinned:
				out.Center = append(out.Center, p)
			}
		}
		var right float32
		for i := len(out.Right) - 1; i >= 0; i-- {
			out.Right[i].Offset = right
			right += out.Right[i].Width
		}
		return out
	})
}

func (g *Table[T]) publishOrder() []string {
	pins := g.pins.Peek()
	visible := make([]string, 0, len(g.order.preferred))
	for _, side := range []Pin{Left, Unpinned, Right} {
		for _, id := range g.order.preferred {
			if pins[id] == side && !g.hidden.PeekHas(id) {
				visible = append(visible, id)
			}
		}
	}
	g.order.published = visible
	return visible
}

func (g *Table[T]) setPreferredOrder(requested []string) {
	ids := g.order.preferred
	seen := make(map[string]bool, len(ids))
	preferred := make([]string, 0, len(ids))
	for _, source := range [][]string{requested, ids} {
		for _, id := range source {
			if _, ok := g.columns[id]; ok && !seen[id] {
				seen[id] = true
				preferred = append(preferred, id)
			}
		}
	}
	g.order.preferred = preferred
}

func structureEqual(order []string, pins map[string]Pin, prevOrder []string, prevPins []Pin) bool {
	if !slices.Equal(order, prevOrder) {
		return false
	}
	for i, id := range order {
		if pins[id] != prevPins[i] {
			return false
		}
	}
	return true
}

func visiblePins(order []string, pins map[string]Pin, dst []Pin) []Pin {
	dst = slices.Grow(dst[:0], len(order))[:len(order)]
	for i, id := range order {
		dst[i] = pins[id]
	}
	return dst
}
