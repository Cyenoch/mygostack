package action

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

func (s *Spec) primary() Chord {
	if len(s.Shortcuts) == 0 {
		return nil
	}
	return s.Shortcuts[0]
}

func (r *Registry) shown(s *Spec) bool { return r.rank(s) >= 0 && s.visible() }

// CommandItems returns the registry's cached memo for [command.Palette].
// Treat the memo and its item slice as borrowed, read-only values.
//
//	command.Palette(state, r.CommandItems(), r.PaletteChoose())
func (r *Registry) CommandItems() *ui.Memo[[]command.Item] {
	return r.items
}

// Category returns the category of the currently shown action with id, or ""
// if r is nil, id is empty or unknown, or the action is hidden or out of scope.
// It tracks registry revisions and action visibility reactively.
func (r *Registry) Category(id ID) string {
	if r == nil || id == "" {
		return ""
	}
	r.revision.Get()
	s := r.byID[id]
	if !r.shown(s) {
		return ""
	}
	return s.Category
}

func (r *Registry) commandItems() []command.Item {
	r.revision.Get()
	items := make([]command.Item, 0, len(r.order))
	for _, s := range r.order {
		if !r.shown(s) {
			continue
		}
		item := command.Item{ID: string(s.ID), Title: s.Label, Detail: s.Detail, Keywords: s.Keywords, Disabled: !s.enabled()}
		c := s.primary()
		if k, ok := c.SingleShortcut(); ok {
			item.Shortcut = k
		} else if len(c) > 1 {
			item.Detail = strings.TrimSpace(item.Detail + "  " + c.String())
		}
		items = append(items, item)
	}
	return items
}

// PaletteChoose returns a command.Palette choice handler.
func (r *Registry) PaletteChoose() func(string) {
	return func(id string) { r.Invoke(ID(id), SourcePalette) }
}

// FillMenu appends visible actions, treating empty IDs as separators.
func (r *Registry) FillMenu(m *ui.Menu, ids ...ID) { r.FillMenuGroups(m, ids) }

// FillMenuGroups inserts a separator only between nonempty groups.
func (r *Registry) FillMenuGroups(m *ui.Menu, groups ...[]ID) {
	r.revision.Get()
	hasItems := false
	for _, group := range groups {
		separate := hasItems
		for _, id := range group {
			if id == "" {
				separate = hasItems
				continue
			}
			s := r.byID[id]
			if !r.shown(s) {
				continue
			}
			if separate {
				m.Separator()
				separate = false
			}
			hasItems = true
			item := m.Item(s.Label).Subtitle(s.Detail).Icon(s.Icon).Disabled(!s.enabled())
			if s.Checked != nil {
				item.Checked(s.Checked())
			}
			if s.Danger {
				item.Danger()
			}
			if k, ok := s.primary().SingleShortcut(); ok {
				item.Shortcut(k.Mods, k.Key)
			} else if c := s.primary(); len(c) > 1 {
				item.Trailing(c.String())
			}
			item.OnClick(func() { r.Invoke(id, SourceMenu) })
		}
	}
}

// ButtonState describes an action for an application-defined button or toolbar.
type ButtonState struct {
	Label, Tooltip, ShortcutText                  string
	Visible, Enabled, Checked, HasChecked, Danger bool
}

type buttonReader struct {
	r  *Registry
	id ID
}

// Binding projects the registry and action predicates directly into the
// caller's reactive scope. Unknown IDs are hidden.
func (r *Registry) Binding(id ID) ui.Reader[ButtonState] {
	return buttonReader{r, id}
}

func (reader buttonReader) Peek() ButtonState { return ui.Untrack(reader.Get) }

func (reader buttonReader) Get() ButtonState {
	reader.r.revision.Get()
	s := reader.r.byID[reader.id]
	if !reader.r.shown(s) {
		return ButtonState{}
	}
	b := ButtonState{Label: s.Label, Tooltip: s.Label, ShortcutText: s.primary().String(), Visible: true, Enabled: s.enabled(), HasChecked: s.Checked != nil, Danger: s.Danger}
	if b.HasChecked {
		b.Checked = s.Checked()
	}
	if b.ShortcutText != "" {
		b.Tooltip += " (" + b.ShortcutText + ")"
	}
	return b
}

// CheatSheetEntry lists the platform-formatted shortcuts for one action.
type CheatSheetEntry struct {
	ID              ID
	Label, Category string
	Scopes          []Scope
	Shortcuts       []string
}

// CheatSheetGroup groups shortcuts by category in registration order.
type CheatSheetGroup struct {
	Category string
	Entries  []CheatSheetEntry
}

// CheatSheet lists visible bound actions, optionally restricted to active scopes.
func (r *Registry) CheatSheet(activeOnly bool) []CheatSheetGroup {
	r.revision.Get()
	var groups []CheatSheetGroup
	index := make(map[string]int)
	for _, s := range r.order {
		if len(s.Shortcuts) == 0 || activeOnly && r.rank(s) < 0 || !s.visible() {
			continue
		}
		i, ok := index[s.Category]
		if !ok {
			i = len(groups)
			index[s.Category] = i
			groups = append(groups, CheatSheetGroup{Category: s.Category})
		}
		entry := CheatSheetEntry{ID: s.ID, Label: s.Label, Category: s.Category, Scopes: slices.Clone(s.Scopes)}
		for _, c := range s.Shortcuts {
			entry.Shortcuts = append(entry.Shortcuts, c.String())
		}
		groups[i].Entries = append(groups[i].Entries, entry)
	}
	return groups
}
