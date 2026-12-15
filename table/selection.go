package table

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// RowSelection enables stable string key selection.
func RowSelection() Feature { return func(c *config) { c.selection = true } }

// Selection is a tri-state header value. Empty scopes report None.
type Selection uint8

const (
	None Selection = iota
	Some
	All
)

// Selected returns the set shared with ui.Table.SelectMany. For grouped
// tables, bind Header(Row[T].IsGroup) so native selection skips group rows.
func (g *Table[T]) Selected() *ui.Set[string] { return g.selected }

// PageSelection summarizes original rows on the visible page.
func (g *Table[T]) PageSelection() Selection { return g.selection(true) }

// FilteredSelection summarizes matches across loaded pages, including hidden children.
func (g *Table[T]) FilteredSelection() Selection { return g.selection(false) }

func (g *Table[T]) selection(page bool) Selection {
	g.selected.Len()
	var chosen, missing bool
	for id := range g.scope(page) {
		if g.selected.PeekHas(id) {
			chosen = true
		} else {
			missing = true
		}
		if chosen && missing {
			return Some
		}
	}
	if chosen {
		return All
	}
	return None
}

func (g *Table[T]) scope(page bool) func(func(string) bool) {
	return func(yield func(string) bool) {
		if page {
			for _, r := range g.Rows() {
				if r.index >= 0 && !yield(r.ID()) {
					return
				}
			}
			return
		}
		m := g.filtered.Get()
		for _, i := range m.indices {
			if !yield(m.keys[i]) {
				return
			}
		}
	}
}

// SelectPage changes only original rows on this page.
func (g *Table[T]) SelectPage(selected bool) { g.selectScope(true, selected) }

// SelectFiltered changes all loaded matches, preserving unrelated keys.
func (g *Table[T]) SelectFiltered(selected bool) { g.selectScope(false, selected) }

func (g *Table[T]) selectScope(page, selected bool) {
	// A set restored from an older binding may contain synthetic group IDs.
	if !selected && len(g.config.groups) > 0 {
		for _, id := range g.selected.PeekKeys() {
			if strings.HasPrefix(id, groupPrefix) {
				g.selected.Delete(id)
			}
		}
	}
	ui.Untrack(func() bool {
		for id := range g.scope(page) {
			g.selected.Set(id, selected)
		}
		return selected
	})
}
