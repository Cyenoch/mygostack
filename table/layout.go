package table

import (
	"maps"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
)

// ColumnLayout enables native width and order state plus visibility and pinning.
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

// Layout shares the effective visible order and widths with ui.Table.Columns.
func (g *Table[T]) Layout() *ui.Signal[ui.TableLayout] { return g.layout }

// VisibleColumns returns a read-only layout snapshot for custom renderers.
func (g *Table[T]) VisibleColumns() *Layout { return g.positions.Get() }

// UIColumns exports the visible native headers. Rebuild the table subtree on
// visibility or pin changes. Native Frozen supports the leading edge only.
func (g *Table[T]) UIColumns() []ui.TableColumn { return g.VisibleColumns().native }

func (g *Table[T]) layoutHeader(id string) ui.TableColumn {
	c, ok := g.columns[id]
	if !ok || g.layout == nil {
		panic("table: layout unavailable for " + id)
	}
	return c.header
}

// SetVisible shows or hides a column without losing its width and pin.
func (g *Table[T]) SetVisible(id string, visible bool) {
	g.layoutHeader(id)
	g.hidden.Set(id, !visible)
}

// SetPin moves a column into a fixed partition or back to the center.
func (g *Table[T]) SetPin(id string, pin Pin) {
	g.layoutHeader(id)
	if pin > Right {
		panic("table: invalid pin for " + id)
	}
	pins := maps.Clone(g.pins.Peek())
	pins[id] = pin
	g.pins.Set(pins)
}

func validWidth(v float32) bool { return v >= 0 && v <= math.MaxFloat32 }

func clampWidth(c ui.TableColumn, w float32) float32 {
	if !validWidth(w) {
		panic("table: invalid width for " + c.ID)
	}
	if c.MaxWidth > 0 {
		w = min(w, c.MaxWidth)
	}
	return max(w, c.MinWidth)
}

// SetWidth clamps the new width to the column limits before publishing it.
func (g *Table[T]) SetWidth(id string, width float32) {
	c := g.layoutHeader(id)
	l := g.layout.Peek()
	l.Widths = maps.Clone(l.Widths)
	if l.Widths == nil {
		l.Widths = make(map[string]float32)
	}
	l.Widths[id] = clampWidth(c, width)
	g.layout.Set(l)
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
	// Preserve the user's order across successive pin and visibility changes.
	// Only an external restore or a native drag supplies a new preference.
	order := ui.NewMemoFunc(func() []string { return g.layout.Get().Order }, slices.Equal[[]string])
	var published []string
	ui.WatchFunc(func() []string {
		g.pins.Get()
		g.hidden.Len()
		return order.Get()
	}, func(requested, _ []string) {
		if !slices.Equal(requested, published) {
			ids = g.preferredOrder(requested, ids)
		}
		pins := g.pins.Peek()
		visible := make([]string, 0, len(ids))
		for _, side := range []Pin{Left, Unpinned, Right} {
			for _, id := range ids {
				if pins[id] == side && !g.hidden.PeekHas(id) {
					visible = append(visible, id)
				}
			}
		}
		published = visible
		if !slices.Equal(visible, requested) {
			l := g.layout.Peek()
			l.Order = visible
			g.layout.Set(l)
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
			if width, ok := l.Widths[id]; ok {
				h.Width = width
			}
			h.Width = clampWidth(h, h.Width)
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

func (g *Table[T]) preferredOrder(requested, ids []string) []string {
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
	return preferred
}
