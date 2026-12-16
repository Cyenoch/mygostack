package app

import (
	"fmt"
	"slices"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/selection"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type selItem struct {
	ID       int
	Name     string
	Role     string
	Disabled bool
}

func defaultSelItems() []selItem {
	return []selItem{
		{ID: 0, Name: "Auth Gateway", Role: "Edge"},
		{ID: 1, Name: "Query Cache", Role: "Core"},
		{ID: 2, Name: "Router Guard", Role: "Core"},
		{ID: 3, Name: "Form Validator", Role: "Core"},
		{ID: 4, Name: "Legacy Cron", Role: "Batch", Disabled: true},
		{ID: 5, Name: "Event Stream", Role: "Data"},
		{ID: 6, Name: "Fuzzy Matcher", Role: "DX"},
		{ID: 7, Name: "Action Trie", Role: "DX"},
		{ID: 8, Name: "History Stack", Role: "DX"},
		{ID: 9, Name: "Pace Queuer", Role: "DX"},
	}
}

func renderSelectionPlayground(_ *SiteState) {
	tokens := kit.CurrentTokens()
	multiMode := ui.NewSignal(true)
	repairNearest := ui.NewSignal(true)
	logs := newLogBuffer("Initialized selection.New[int] with 0-based keys + BindFocus(-1)")
	items := ui.NewSignalFunc(defaultSelItems(), slices.Equal)
	cfgReader := func() selection.Options {
		var cfg selection.Options
		if !multiMode.Get() {
			cfg.Mode = selection.Single
		}
		if !repairNearest.Get() {
			cfg.FocusRepair = selection.RepairClear
		}
		return cfg
	}
	// The inspector outlives the list. Own the four immutable policies at page scope.
	models := make(map[selection.Options]*selection.Model[int])
	for _, mode := range []selection.Mode{selection.Multiple, selection.Single} {
		for _, repair := range []selection.FocusRepair{selection.RepairNearest, selection.RepairClear} {
			cfg := selection.Options{Mode: mode, FocusRepair: repair}
			models[cfg] = selection.New[int](cfg)
		}
	}
	model := ui.NewMemo(func() *selection.Model[int] { return models[cfgReader()] })
	key := func(item selItem) int { return item.ID }
	disabled := func(item selItem) bool { return item.Disabled }
	ui.Watch(model.Get, func(sel, prev *selection.Model[int]) {
		selection.SyncItems(sel, items.Peek(), key, disabled)
		if prev != nil {
			sel.Replace(prev.SelectedInOrder()...)
			sel.ClearFocus()
			if k, ok := prev.Focused(); ok {
				sel.Focus(k)
			}
		}
	})
	ui.WatchFunc(items.Get, func(next, _ []selItem) { selection.SyncItems(model.Peek(), next, key, disabled) }, slices.Equal)
	focusKey := func() int {
		if k, ok := model.Get().Focused(); ok {
			return k
		}
		return -1
	}
	focusLabel := func() string {
		if k := focusKey(); k >= 0 {
			return fmt.Sprintf("Key %d", k)
		}
		return "None (unfocused)"
	}
	playgroundSplit(func() {
		playgroundStage("0-Based Selection & BindFocus(-1)", "Click a service, Shift-select a range or use the arrow keys.", nil, func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(10)).Children(func() {
				kit.Switch(multiMode, "Multiple Mode", kit.CheckOptions{})
				kit.Switch(repairNearest, "Repair Nearest", kit.CheckOptions{}).Label("Repair Focus to Nearest")
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.DynamicOn(func() bool { return focusKey() >= 0 }, func(focused bool) {
						tone := kit.BadgeNeutral
						if focused {
							tone = kit.BadgeInfo
						}
						fixedBadge(focusLabel, 126, kit.BadgeOptions{Tone: tone, Dot: true, Pill: true, Size: kit.Small}).Style(s.Width(126))
					})
					kit.Button("Clear Focus", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
						OnClick(func() { model.Peek().ClearFocus(); logs.Add("ClearFocus() -> Focused()=(0, false)") })
				})
			})
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(4)).Children(func() {
				button := func(label string, variant kit.ButtonVariant, run func()) ui.Element {
					return kit.Button(label, kit.ButtonOptions{Variant: variant, Size: kit.Small}).Style(s.Padding(0, 5), s.FontSize(12)).OnClick(run)
				}
				hasKey := func(k int) bool {
					return slices.ContainsFunc(items.Get(), func(item selItem) bool { return item.ID == k })
				}
				noZero := func() bool { return !hasKey(0) }
				button("Focus Key 0", kit.Primary, func() { model.Peek().Focus(0); logs.Add("Focus(0) -> Focused()=(0, true)") }).Disabled(noZero)
				button("Toggle 0", kit.Secondary, func() { model.Peek().Toggle(0); logs.Add("Toggle(0)") }).Label("Toggle Key 0").Disabled(noZero)
				button("Range 1..5", kit.Secondary, func() { model.Peek().SelectRange(1, 5); logs.Add("SelectRange(1, 5)") }).Label("Shift Range 1..5").
					Disabled(func() bool {
						return !multiMode.Get() || !hasKey(1) || !hasKey(5)
					})
				button("Select All", kit.Secondary, func() { model.Peek().SelectAll(); logs.Add("SelectAll() (skips disabled Key 4)") }).
					Disabled(func() bool { return !multiMode.Get() })
				button("1, 3, 5", kit.Secondary, func() { model.Peek().Replace(1, 3, 5); logs.Add("Replace(1, 3, 5) preserving focus") }).Label("Select Keys 1, 3, 5")
				button("Remove", kit.Danger, func() {
					fk := ui.Untrack(focusKey)
					items.Set(slices.DeleteFunc(slices.Clone(items.Peek()), func(item selItem) bool { return item.ID == fk }))
					logs.Add(fmt.Sprintf("Removed Key %d -> SyncItems(%s)", fk, ui.Untrack(cfgReader).FocusRepair))
				}).Label("Remove Focused").Disabled(func() bool { return focusKey() < 0 })
				button("Clear", kit.Ghost, func() { model.Peek().Clear(); logs.Add("Clear() selection") })
				button("Reset", kit.Ghost, func() {
					model.Peek().Clear()
					model.Peek().ClearFocus()
					items.Set(defaultSelItems())
					logs.Add("Reset(items) restored 10 rows and cleared focus")
				}).Label("Reset Items")
			})
			ui.Column().
				BaseStyle(s.Width(s.Fill), s.Height(304), s.NoShrink(true), s.Radius(12), s.BorderWidth(1), s.Overflow(s.Clip)).
				Style(s.Dynamic(func() s.Attr {
					t := tokens()
					return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.Border))
				})).Children(func() {
				ui.DynamicOn(cfgReader, func(cfg selection.Options) {
					sel := models[cfg]
					list := ui.List(items.Get, key, func(item selItem, _ ui.ListRow) { renderServiceRow(item, sel, cfg.Mode) })
					focus := sel.BindFocus(-1)
					list.RowHeight(38).RowStyle(s.Padding(0)).Header(disabled).Select(focus).RowLabel(func(item selItem) string { return fmt.Sprintf("Key %d · %s", item.ID, item.Name) }).
						BaseStyle(s.Width(s.Fill), s.Height(s.Fill))
					if cfg.Mode == selection.Multiple {
						list.SelectMany(sel.Set())
					} else {
						ui.Watch(focus.Get, func(k, _ int) {
							if k >= 0 {
								sel.Replace(k)
							}
						})
					}
					list.OnActivate(func(item selItem) { logs.Add(fmt.Sprintf("Activated Key %d via keyboard", item.ID)) })
				})
			})
		})
	}, func() {
		inspectorPanel("Runtime Inspector", "Live selection.Model[int] state", func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
				metricTile("Focused()", func() string {
					if focusKey() < 0 {
						return "Unfocused"
					}
					return focusLabel()
				})
				metricTile("Count()", func() string { return fmt.Sprint(model.Get().Count()) })
				metricTile("CheckState", func() string { return model.Get().CheckState().String() })
				metricTile("Mode", func() string { return cfgReader().Mode.String() })
			})
			sectionLabel("Selected Keys · in order")
			scrollWell("Selected Keys", 56, func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(4), s.Padding(5), s.FontFeatures("tnum")).Children(func() {
					ui.Show(func() bool { return model.Get().Count() == 0 }, func() { sectionLabel("No items selected") })
					ui.For(func() []int { return model.Get().SelectedInOrder() }, func(k int) int { return k }, func(k int) {
						kit.BadgeWith(fmt.Sprintf("Key %d", k), kit.BadgeOptions{Tone: kit.BadgeSuccess, Size: kit.Small, Pill: true})
					})
				})
			})
		}, logs)
	})
}

func renderServiceRow(item selItem, sel *selection.Model[int], mode selection.Mode) {
	tokens := kit.CurrentTokens()
	selected := func() bool { return sel.IsSelected(item.ID) }
	focused := func() bool { return sel.IsFocused(item.ID) }
	ui.Row().
		BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.Height(38), s.Padding(0, 8), s.Gap(6), s.BorderWidth(0, 0, 0, 3)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			bg, fg, border := t.SurfaceMuted, t.Foreground, s.Transparent
			if item.Disabled {
				fg = t.TextMuted
			} else if selected() {
				bg = t.AccentSubtle
			}
			if focused() {
				border = t.Accent
			}
			return s.Of(s.Background(bg), s.TextColor(fg), s.BorderColor(border))
		})).Children(func() {
		ui.Icon(func() *ui.SVG {
			if item.Disabled {
				return lucide.Ban()
			}
			if mode == selection.Single {
				if selected() {
					return lucide.CircleDot()
				}
				return lucide.Circle()
			}
			if selected() {
				return lucide.SquareCheck()
			}
			return lucide.Square()
		}).BaseStyle(s.Size(15), s.NoShrink(true)).AccessHidden(true)
		ui.Text(fmt.Sprintf("%02d", item.ID)).
			BaseStyle(s.Width(28), s.NoShrink(true), s.FontSize(12), s.Font("monospace"), s.FontFeatures("tnum"), s.SingleLine(true), s.TextAlign(s.Center), s.Radius(4)).
			Style(s.Background(func() s.Color { return tokens().SurfaceRaised }))
		ui.Text(item.Name).BaseStyle(s.FontSize(13), s.FontWeight(s.Semibold), s.MinWidth(0), s.Grow(1), s.SingleLine(true)).Tooltip(item.Name)
		sectionLabel(item.Role).Hidden(isPhone)
		for _, slot := range []struct {
			label  string
			tone   kit.BadgeTone
			active func() bool
		}{{"Focused", kit.BadgeInfo, focused}, {"Selected", kit.BadgeSuccess, selected}} {
			ui.Box().BaseStyle(s.Width(68), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Show(slot.active, func() { fixedBadge(slot.label, 68, kit.BadgeOptions{Tone: slot.tone, Size: kit.Small, Pill: true}) })
			})
		}
	})
}
