package app

import (
	"fmt"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/history"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type cardDoc struct {
	Title, Color string
	Count        int
	Rounded      bool
}

type timelineStep struct {
	Index int
	Label string
}

func renderHistoryPlayground(_ *SiteState) {
	const mergeWindow = 800 * time.Millisecond
	window := ui.Current()
	tokens := kit.CurrentTokens()
	logs := newLogBuffer("Initialized history.Stack with WithMergeWindow(800ms)")
	initial := cardDoc{Title: "Release Card", Color: "#4F46E5", Count: 1, Rounded: true}
	h := history.WithEqual(func(a, b cardDoc) bool { return a == b }).NewStack(initial, history.WithLimit(30), history.WithMergeWindow(mergeWindow), history.WithClock(window))
	baseline := []timelineStep{{Label: "Baseline"}}
	timeline := ui.NewSignalFunc(baseline, func(a, b []timelineStep) bool { return false })
	saved := ui.NewSignal(0)
	titleInput := ui.NewSignal(initial.Title)
	mergeKey := ui.NewSignal("")
	var expires time.Time
	var cancel func()
	stopMerge := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
		mergeKey.Set("")
	}
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	edit := func(label, key string, change func(cardDoc) cardDoc) {
		before := h.PeekMeta()
		now := window.Now()
		merging := key != "" && key == mergeKey.Peek() && now.Before(expires)
		if !h.Update(change, history.WithLabel(label), history.WithMergeKey(key)) {
			return
		}
		stopMerge()
		if key != "" {
			mergeKey.Set(key)
			expires = now.Add(mergeWindow)
			cancel = window.After(mergeWindow, stopMerge)
		}
		m := h.PeekMeta()
		steps := timeline.Peek()
		if saved.Peek() > before.Index {
			saved.Set(-1)
		}
		// At the stack limit, a new revision evicts the baseline but a merge keeps it.
		if m.Index == before.Index && !merging {
			steps = steps[1:]
			saved.Set(max(-1, saved.Peek()-1))
		}
		next := make([]timelineStep, m.Index+1)
		next[0] = baseline[0]
		for i := 1; i < m.Index; i++ {
			next[i] = timelineStep{i, steps[i].Label}
		}
		next[m.Index] = timelineStep{m.Index, label}
		timeline.Set(next)
	}
	ui.Watch(h.StateSignal().Get, func(doc, _ cardDoc) { titleInput.Set(doc.Title) })
	ui.Watch(titleInput.Get, func(val, _ string) {
		if val != h.Peek().Title {
			edit("Edit Title", "title", func(cur cardDoc) cardDoc { cur.Title = val; return cur })
		}
	})
	increment := func(cur cardDoc) cardDoc { cur.Count++; return cur }
	playgroundSplit(func() {
		playgroundStage("Snapshot Editor & Merge Windows", "Edit the card or jump to a revision.", func() {
			ui.DynamicOn(h.IsDirty, func(dirty bool) {
				label, tone := "Saved", kit.BadgeSuccess
				if dirty {
					label, tone = "Unsaved", kit.BadgeWarning
				}
				fixedBadge(label, 84, kit.BadgeOptions{Tone: tone, Dot: true, Pill: true, Size: kit.Small}).Style(s.Width(84))
			})
		}, func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
				for _, op := range []struct {
					label        string
					icon         *ui.SVG
					enabled, run func() bool
				}{{"Undo", lucide.Undo2(), h.CanUndo, h.Undo}, {"Redo", lucide.Redo2(), h.CanRedo, h.Redo}} {
					kit.Button(op.label, kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small, Override: kit.Override{Leading: func() {
						ui.Icon(op.icon).
							BaseStyle(s.Size(13)).AccessHidden(true)
					}}}).Disabled(func() bool { return !op.enabled() }).OnClick(func() {
						if op.run() {
							stopMerge()
							m := h.PeekMeta()
							logs.Add(fmt.Sprintf("%s -> cursor %d/%d", op.label, m.Index, m.Len))
						}
					})
				}
				kit.Button("Mark Saved", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Disabled(func() bool { return !h.IsDirty() }).
					OnClick(func() {
						h.MarkSaved()
						stopMerge()
						saved.Set(h.PeekMeta().Index)
						logs.Add("MarkSaved() -> monotonic savepoint updated")
					})
				kit.Button("Coalesced Burst (+3)", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).OnClick(func() {
					for range 3 {
						edit("Burst Increment (+3 coalesced)", "count", increment)
					}
					logs.Add("3 rapid updates coalesced into 1 MergeKey('count') step")
				})
				kit.Button("Reset", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).Label("Clear History").OnClick(func() {
					h.Reset(initial)
					stopMerge()
					saved.Set(0)
					timeline.Set(baseline)
					logs.Add("Reset(initial) cleared undo/redo history")
				})
			})
			ui.Column().BaseStyle(s.Width(s.Fill), s.Height(148), s.BorderWidth(1), s.Padding(14), s.Justify(s.SpaceBetween)).Style(s.Dynamic(func() s.Attr {
				doc := h.State()
				rad := float32(3)
				if doc.Rounded {
					rad = 18
				}
				color := s.Hex(doc.Color)
				return s.Of(s.Radius(rad), s.Background(color.Alpha(.14)), s.BorderColor(color), s.Shadow(tokens().Resting))
			})).Children(func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(func() string { return h.State().Title }).BaseStyle(s.FontWeight(s.Bold), s.FontSize(19), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
					ui.Text(func() string { return fmt.Sprintf("Count: %d", h.State().Count) }).
						BaseStyle(s.FontSize(18), s.FontWeight(s.Bold), s.FontFeatures("tnum"), s.SingleLine(true), s.MinWidth(108), s.Padding(6, 10), s.Radius(12)).
						Style(s.Background(func() s.Color { return tokens().SurfaceRaised }))
				})
				ui.Row().
					BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).
					Children(func() {
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(6)).Children(func() {
							for _, sw := range []struct{ name, hex string }{{"Indigo", initial.Color}, {"Sky", "#0EA5E9"}, {"Emerald", "#10B981"}, {"Amber", "#F59E0B"}, {"Rose", "#F43F5E"}} {
								active := func() bool { return h.State().Color == sw.hex }
								ui.ButtonBase().Role(ui.RoleRadio).Label("Color "+sw.name).Checked(active).
									BaseStyle(s.Size(26), s.Radius(13), s.BorderWidth(2), s.Background(s.Hex(sw.hex)), s.BorderColor(s.Transparent), s.Cursor(s.CursorPointer)).
									Style(s.BorderColor(func() s.Color {
										if active() {
											return tokens().Foreground
										}
										return s.Transparent
									})).OnClick(func() {
									edit("Color: "+sw.name, "", func(cur cardDoc) cardDoc { cur.Color = sw.hex; return cur })
									logs.Add("Push color -> " + sw.name)
								})
							}
						})
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(5)).Children(func() {
							kit.Button("−", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Label("Count -1").OnClick(func() {
								edit("Count -1", "count", func(cur cardDoc) cardDoc { cur.Count--; return cur })
								logs.Add("Push Count -1")
							})
							kit.Button("+", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Label("Count +1").
								OnClick(func() { edit("Count +1", "count", increment); logs.Add("Push Count +1") })
							kit.Button("Toggle Corners", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).OnClick(func() {
								edit("Toggle Corners", "", func(cur cardDoc) cardDoc { cur.Rounded = !cur.Rounded; return cur })
								logs.Add("Push Toggle Corners")
							})
						})
					})
			})
			kit.TextInput(titleInput, kit.InputOptions{Label: "Card Title", Placeholder: "Edit title…"})
			ui.Text(func() string {
				if key := mergeKey.Get(); key != "" {
					return "800ms merge window active · key: " + key
				}
				return "800ms merge window · Idle"
			}).BaseStyle(s.Height(24), s.SingleLine(true), s.FontSize(12), s.FontFeatures("tnum")).Style(s.TextColor(func() s.Color {
				if mergeKey.Get() != "" {
					return tokens().Accent
				}
				return tokens().TextMuted
			}))
		})
	}, func() {
		inspectorPanel("Runtime Inspector", "Live history.Stack timeline & cursor", func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
				metricTile("CanUndo", func() string { return fmt.Sprint(h.CanUndo()) })
				metricTile("CanRedo", func() string { return fmt.Sprint(h.CanRedo()) })
				metricTile("Undo Depth", func() string { return fmt.Sprint(h.Meta().Index) })
				metricTile("Redo Depth", func() string { m := h.Meta(); return fmt.Sprint(m.Len - m.Index) })
			})
			sectionLabel("Timeline Snapshots · Click to jump")
			scrollWell("Timeline Snapshots", 148, func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.Padding(6)).Children(func() {
					ui.For(timeline.Get, func(step timelineStep) int { return step.Index }, func(step timelineStep) {
						current := func() bool { return h.Meta().Index == step.Index }
						ui.ButtonBase().Role(ui.RoleButton).Label(fmt.Sprintf("Jump #%d: %s", step.Index, step.Label)).
							BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(32), s.Align(s.Center), s.Gap(6), s.Padding(0, 6), s.Radius(6), s.Cursor(s.CursorPointer)).
							Style(s.Background(func() s.Color {
								if current() {
									return tokens().AccentSubtle
								}
								return s.Transparent
							}), s.When(func() bool { return step.Index > h.Meta().Index }, s.Opacity(.55))).OnClick(func() {
							if h.Jump(step.Index) {
								stopMerge()
								logs.Add(fmt.Sprintf("Jump(%d) -> %s", step.Index, step.Label))
							}
						}).Children(func() {
							ui.Box().BaseStyle(s.Width(12), s.Height(32), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Box().BaseStyle(s.Width(2), s.Height(32)).Style(s.Background(func() s.Color { return tokens().BorderStrong }))
								ui.Box().BaseStyle(s.Position(s.Absolute), s.Top(12), s.Left(2), s.Size(8), s.Radius(4), s.BorderWidth(1)).Style(s.Dynamic(func() s.Attr {
									t := tokens()
									fill := t.Accent
									if step.Index > h.Meta().Index {
										fill = t.SurfaceMuted
									}
									return s.Of(s.Background(fill), s.BorderColor(t.Accent))
								}))
							})
							ui.Text(fmt.Sprintf("#%d · %s", step.Index, step.Label)).
								BaseStyle(s.FontSize(12), s.FontFeatures("tnum"), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(step.Label)
							ui.Icon(lucide.Bookmark()).
								BaseStyle(s.Size(14)).Label("Savepoint").
								Style(s.TextColor(func() s.Color { return tokens().Success }), s.When(func() bool { return saved.Get() != step.Index }, s.Opacity(0)))
							fixedBadge("Cursor", 52, kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small, Pill: true}).
								Style(s.When(func() bool { return !current() }, s.Opacity(0)))
						})
					})
				})
			})
		}, logs)
	})
}
