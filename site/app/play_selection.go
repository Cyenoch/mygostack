package app

import (
	"fmt"
	"slices"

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
		{ID: 0, Name: "Key 0 · Auth Gateway", Role: "Edge"},
		{ID: 1, Name: "Key 1 · Query Cache", Role: "Core"},
		{ID: 2, Name: "Key 2 · Router Guard", Role: "Core"},
		{ID: 3, Name: "Key 3 · Form Validator", Role: "Core"},
		{ID: 4, Name: "Key 4 · Legacy Cron (Disabled)", Role: "Batch", Disabled: true},
		{ID: 5, Name: "Key 5 · Event Stream", Role: "Data"},
		{ID: 6, Name: "Key 6 · Fuzzy Matcher", Role: "DX"},
		{ID: 7, Name: "Key 7 · Action Trie", Role: "DX"},
		{ID: 8, Name: "Key 8 · History Stack", Role: "DX"},
		{ID: 9, Name: "Key 9 · Pace Queuer", Role: "DX"},
	}
}

func renderSelectionPlayground(state *SiteState) {
	tokens := kit.CurrentTokens()

	multiMode := ui.NewSignal(true)
	repairNearest := ui.NewSignal(true)
	logs := newLogBuffer("Initialized selection.New[int] with 0-based keys + BindFocus(-1)")

	type modelConfig struct {
		multi   bool
		nearest bool
	}
	cfgReader := func() modelConfig {
		return modelConfig{multi: multiMode.Get(), nearest: repairNearest.Get()}
	}

	ui.DynamicOn(cfgReader, func(cfg modelConfig) {
		mode := selection.Single
		modeLabel := "Single"
		if cfg.multi {
			mode = selection.Multiple
			modeLabel = "Multiple"
		}
		repair := selection.RepairClear
		repairLabel := "RepairClear"
		if cfg.nearest {
			repair = selection.RepairNearest
			repairLabel = "RepairNearest"
		}

		itemsSig := ui.NewSignalFunc(defaultSelItems(), slices.Equal)
		sel := selection.New[int](selection.Options{
			Mode:        mode,
			FocusRepair: repair,
		})

		ui.WatchFunc(itemsSig.Get, func(next, _ []selItem) {
			selection.SyncItems(sel, next, func(it selItem) int { return it.ID }, func(it selItem) bool { return it.Disabled })
		}, slices.Equal)

		focusLabel := func() string {
			k, ok := sel.Focused()
			if !ok {
				return "None (unfocused)"
			}
			return fmt.Sprintf("Key %d", k)
		}

		playgroundSplit(
			func() {
				surfaceCard(
					"0-Based Selection & BindFocus(-1)",
					"Key 0 starts unfocused ('None (unfocused)'), never mis-focusing row 0. Use Click, Shift-Range, or arrow keys.",
					func() {
						kit.BadgeWith(modeLabel+" · "+repairLabel, kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true})
					},
					func() {
						// Policy toggles
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(12)).Children(func() {
							kit.Switch(multiMode, "Multiple Mode", kit.CheckOptions{})
							kit.Switch(repairNearest, "RepairNearest (off = RepairClear)", kit.CheckOptions{})
						})

						// Action toolbar
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
							kit.Button("Focus Key 0", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).
								OnClick(func() {
									sel.Focus(0)
									logs.Add("Focus(0) -> Focused()=(0, true)")
								})

							kit.Button("Toggle Key 0", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
								OnClick(func() {
									sel.Toggle(0)
									logs.Add("Toggle(0)")
								})

							kit.Button("Shift Range 1..5", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
								Disabled(func() bool { return !cfg.multi }).
								OnClick(func() {
									sel.SelectRange(1, 5)
									logs.Add("SelectRange(1, 5)")
								})

							kit.Button("Select All", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
								Disabled(func() bool { return !cfg.multi }).
								OnClick(func() {
									sel.SelectAll()
									logs.Add("SelectAll() (skips disabled Key 4)")
								})

							kit.Button("Replace(1,3,5)", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
								OnClick(func() {
									sel.Replace(1, 3, 5)
									logs.Add("Replace(1, 3, 5) preserving focus")
								})

							kit.Button("Clear", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
								OnClick(func() {
									sel.Clear()
									logs.Add("Clear() selection")
								})

							kit.Button("ClearFocus()", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
								OnClick(func() {
									sel.ClearFocus()
									logs.Add("ClearFocus() -> Focused()=(0, false)")
								})

							kit.Button("Remove Focused", kit.ButtonOptions{Variant: kit.Danger, Size: kit.Small}).
								OnClick(func() {
									type focusSnap struct {
										k  int
										ok bool
									}
									snap := ui.Untrack(func() focusSnap {
										k, ok := sel.Focused()
										return focusSnap{k: k, ok: ok}
									})
									fk, ok := snap.k, snap.ok
									if !ok {
										logs.Add("Remove Focused ignored: no focused key")
										return
									}
									cur := itemsSig.Peek()
									next := make([]selItem, 0, len(cur))
									for _, it := range cur {
										if it.ID != fk {
											next = append(next, it)
										}
									}
									itemsSig.Set(next)
									logs.Add(fmt.Sprintf("Removed Key %d -> SyncItems(%s)", fk, repairLabel))
								})

							kit.Button("Reset(items)", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
								OnClick(func() {
									base := defaultSelItems()
									itemsSig.Set(base)
									keys := make([]int, len(base))
									for i, it := range base {
										keys[i] = it.ID
									}
									sel.Reset(keys)
									logs.Add("Reset(items) restored 10 rows and cleared focus")
								})
						})

						// Native ui.List bound with SelectMany(sel.Set()) + Select(sel.BindFocus(-1))
						ui.Column().
							BaseStyle(s.Width(s.Fill), s.Height(280), s.Radius(12), s.BorderWidth(1), s.Overflow(s.Clip)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.Border))
							})).
							OnKey(sel.OnKey(func(k int) {
								logs.Add(fmt.Sprintf("Activated Key %d via keyboard", k))
							})).
							Children(func() {
								list := ui.List(itemsSig.Get, func(it selItem) int { return it.ID }, func(it selItem, _ ui.ListRow) {
									item := it
									isSel := func() bool { return sel.IsSelected(item.ID) }
									isFoc := func() bool { return sel.IsFocused(item.ID) }
									ui.Row().
										BaseStyle(
											s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween),
											s.Width(s.Fill), s.Padding(8, 12), s.Gap(8),
										).
										Style(s.Dynamic(func() s.Attr {
											t := tokens()
											bg := s.Transparent
											fg := t.Foreground
											if item.Disabled {
												fg = t.TextMuted
											} else if isSel() {
												bg = t.AccentSubtle
											}
											if isFoc() {
												return s.Of(s.Background(bg), s.TextColor(fg), s.BorderWidth(0, 0, 0, 3), s.BorderColor(t.Accent))
											}
											return s.Of(s.Background(bg), s.TextColor(fg))
										})).
										Children(func() {
											ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
												kit.BadgeWith(fmt.Sprintf("%d", item.ID), kit.BadgeOptions{Tone: kit.BadgeNeutral, Size: kit.Small})
												ui.Text(item.Name).BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight))
											})
											ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
												ui.Show(isFoc, func() {
													kit.BadgeWith("Focused", kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small, Pill: true})
												})
												ui.Show(isSel, func() {
													kit.BadgeWith("Selected", kit.BadgeOptions{Tone: kit.BadgeSuccess, Size: kit.Small, Pill: true})
												})
											})
										})
								})
								list.Select(sel.BindFocus(-1)).RowLabel(func(it selItem) string { return it.Name }).BaseStyle(s.Width(s.Fill), s.Grow(1))
								if cfg.multi {
									list.SelectMany(sel.Set())
								}
							})
					},
				)
			},
			func() {
				inspectorPanel("Runtime Inspector", "Live selection.Model[int] state", func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
						metricTile("Focused()", focusLabel)
						metricTile("Count()", func() string { return fmt.Sprintf("%d", sel.Count()) })
						metricTile("CheckState", func() string { return sel.CheckState().String() })
						metricTile("Mode", func() string { return modeLabel })
					})

					ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Text("Selected Keys (in order)").BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight)).
							Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
						ui.Show(func() bool { return sel.Count() == 0 }, func() {
							ui.Text("No items selected").BaseStyle(s.FontSize(kit.TypeScale.XS)).
								Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
						})
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(6)).Children(func() {
							ui.For(sel.SelectedInOrder, func(k int) int { return k }, func(k int) {
								kit.BadgeWith(fmt.Sprintf("Key %d", k), kit.BadgeOptions{Tone: kit.BadgeSuccess, Size: kit.Small, Pill: true})
							})
						})
					})
				}, logs)
			},
		)
	})
	_ = state
}
