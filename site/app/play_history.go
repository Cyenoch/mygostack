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
	Title   string
	Color   string
	Count   int
	Padding int
	Rounded bool
}

func cloneCardDoc(c cardDoc) cardDoc   { return c }
func equalCardDoc(a, b cardDoc) bool { return a == b }

type timelineStep struct {
	Index int
	Label string
}

func renderHistoryPlayground(state *SiteState) {
	tokens := kit.CurrentTokens()
	logs := newLogBuffer("Initialized history.Stack with WithMergeWindow(800ms)")

	initial := cardDoc{
		Title:   "Release Card",
		Color:   "#4F46E5",
		Count:   1,
		Padding: 16,
		Rounded: true,
	}

	h := history.WithClone(cloneCardDoc).
		WithEqual(equalCardDoc).
		NewStack(
			initial,
			history.WithLimit(30),
			history.WithMergeWindow(800*time.Millisecond),
			history.WithClock(ui.Current()),
		)

	timeline := ui.NewSignalFunc([]timelineStep{{Index: 0, Label: "Baseline"}}, func(a, b []timelineStep) bool { return false })
	titleInput := ui.NewSignal(initial.Title)
	syncingTitle := false

	syncTimelineOnPush := func(label string) {
		m := h.PeekMeta()
		totalEntries := m.Len + 1 // Len excludes baseline 0
		cur := timeline.Peek()
		if m.Index < len(cur) {
			cur = append([]timelineStep(nil), cur[:m.Index]...)
		}
		for len(cur) < totalEntries {
			cur = append(cur, timelineStep{Index: len(cur), Label: label})
		}
		if m.Index >= 0 && m.Index < len(cur) {
			cur[m.Index].Label = label
		}
		timeline.Set(cur)
	}

	ui.Watch(h.StateSignal().Get, func(doc, _ cardDoc) {
		if titleInput.Peek() != doc.Title {
			syncingTitle = true
			titleInput.Set(doc.Title)
			syncingTitle = false
		}
	})

	ui.Watch(titleInput.Get, func(val, _ string) {
		if syncingTitle {
			return
		}
		if h.Update(func(cur cardDoc) cardDoc {
			cur.Title = val
			return cur
		}, history.WithLabel("Edit Title"), history.WithMergeKey("title")) {
			syncTimelineOnPush("Edit Title")
		}
	})

	swatches := []struct {
		name string
		hex  string
	}{
		{"Indigo", "#4F46E5"},
		{"Sky", "#0EA5E9"},
		{"Emerald", "#10B981"},
		{"Amber", "#F59E0B"},
		{"Rose", "#F43F5E"},
	}

	playgroundSplit(
		func() {
			surfaceCard("Snapshot Editor & Merge Windows", "Edit the card preview, coalesce rapid clicks within 800ms, jump to any revision, or clear history.", func() {
				ui.Show(h.DirtySignal().Get, func() {
					kit.BadgeWith("Unsaved", kit.BadgeOptions{Tone: kit.BadgeWarning, Dot: true, Pill: true})
				})
				ui.Show(func() bool { return !h.DirtySignal().Get() }, func() {
					kit.BadgeWith("Saved", kit.BadgeOptions{Tone: kit.BadgeSuccess, Dot: true, Pill: true})
				})
			}, func() {
				// Toolbar
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
					kit.Button("Undo", kit.ButtonOptions{
						Variant: kit.Secondary,
						Size:    kit.Small,
						Override: kit.Override{
							Leading: func() { ui.Icon(lucide.Undo2()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true) },
						},
					}).Disabled(func() bool { return !h.CanUndoSignal().Get() }).OnClick(func() {
						if h.Undo() {
							m := h.PeekMeta()
							logs.Add(fmt.Sprintf("Undo -> cursor %d/%d", m.Index, m.Len))
						}
					})

					kit.Button("Redo", kit.ButtonOptions{
						Variant: kit.Secondary,
						Size:    kit.Small,
						Override: kit.Override{
							Leading: func() { ui.Icon(lucide.Redo2()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true) },
						},
					}).Disabled(func() bool { return !h.CanRedoSignal().Get() }).OnClick(func() {
						if h.Redo() {
							m := h.PeekMeta()
							logs.Add(fmt.Sprintf("Redo -> cursor %d/%d", m.Index, m.Len))
						}
					})

					kit.Button("Mark Saved", kit.ButtonOptions{
						Variant: kit.Secondary,
						Size:    kit.Small,
					}).Disabled(func() bool { return !h.DirtySignal().Get() }).OnClick(func() {
						h.MarkSaved()
						logs.Add("MarkSaved() -> monotonic savepoint updated")
					})

					kit.Button("Coalesced Burst (+3)", kit.ButtonOptions{
						Variant: kit.Primary,
						Size:    kit.Small,
					}).OnClick(func() {
						for range 3 {
							h.Update(func(cur cardDoc) cardDoc {
								cur.Count++
								return cur
							}, history.WithLabel("Burst Increment"), history.WithMergeKey("count"))
						}
						syncTimelineOnPush("Burst Increment (+3 coalesced)")
						logs.Add("3 rapid updates coalesced into 1 MergeKey('count') step")
					})

					kit.Button("Clear History", kit.ButtonOptions{
						Variant: kit.Ghost,
						Size:    kit.Small,
					}).OnClick(func() {
						h.Reset(initial)
						timeline.Set([]timelineStep{{Index: 0, Label: "Baseline"}})
						logs.Add("Reset(initial) cleared undo/redo history")
					})
				})

				// Structured Card Controls
				kit.TextInput(titleInput, kit.InputOptions{
					Label:       "Card Title",
					Placeholder: "Edit title (coalesced 800ms)...",
				})

				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(8)).Children(func() {
					ui.Text("Swatch:").BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
					for _, sw := range swatches {
						item := sw
						active := func() bool { return h.StateSignal().Get().Color == item.hex }
						ui.ButtonBase().Role(ui.RoleRadio).Label("Color "+item.name).Checked(active).
							BaseStyle(s.Size(26), s.Radius(999), s.BorderWidth(2), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								border := s.Transparent
								if active() {
									border = t.Foreground
								}
								return s.Of(s.Background(s.Hex(item.hex)), s.BorderColor(border))
							})).
							OnClick(func() {
								if h.Update(func(cur cardDoc) cardDoc {
									cur.Color = item.hex
									return cur
								}, history.WithLabel("Color: "+item.name)) {
									syncTimelineOnPush("Color: " + item.name)
									logs.Add("Push color -> " + item.name)
								}
							})
					}
				})

				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
					kit.Button("Count +1", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
						OnClick(func() {
							if h.Update(func(cur cardDoc) cardDoc { cur.Count++; return cur }, history.WithLabel("Increment")) {
								syncTimelineOnPush("Count +1")
								logs.Add("Push Count +1")
							}
						})
					kit.Button("Count -1", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
						OnClick(func() {
							if h.Update(func(cur cardDoc) cardDoc { cur.Count--; return cur }, history.WithLabel("Decrement")) {
								syncTimelineOnPush("Count -1")
								logs.Add("Push Count -1")
							}
						})
					kit.Button("Toggle Corners", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
						OnClick(func() {
							if h.Update(func(cur cardDoc) cardDoc { cur.Rounded = !cur.Rounded; return cur }, history.WithLabel("Toggle Corners")) {
								syncTimelineOnPush("Toggle Corners")
								logs.Add("Push Toggle Corners")
							}
						})
				})

				// Live Snapshot Preview Card
				ui.Column().
					BaseStyle(s.Width(s.Fill), s.BorderWidth(1), s.Gap(6)).
					Style(s.Dynamic(func() s.Attr {
						doc := h.StateSignal().Get()
						t := tokens()
						rad := float32(4)
						if doc.Rounded {
							rad = 18
						}
						return s.Of(
							s.Padding(float32(doc.Padding)),
							s.Radius(rad),
							s.Background(s.Hex(doc.Color).Alpha(0.14)),
							s.BorderColor(s.Hex(doc.Color)),
							s.TextColor(t.Foreground),
						)
					})).
					Children(func() {
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill)).Children(func() {
							ui.Text(func() string { return h.StateSignal().Get().Title }).
								BaseStyle(s.FontSize(16), s.FontWeight(kit.TypeScale.HeadingWeight))
							kit.BadgeWith(func() string {
								return fmt.Sprintf("Count: %d", h.StateSignal().Get().Count)
							}, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
						})
						ui.Text(func() string {
							doc := h.StateSignal().Get()
							shape := "Square"
							if doc.Rounded {
								shape = "Rounded"
							}
							return fmt.Sprintf("Color %s · %s · %dpx padding", doc.Color, shape, doc.Padding)
						}).BaseStyle(s.FontSize(kit.TypeScale.XS)).
							Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
					})
			})
		},
		func() {
			inspectorPanel("Runtime Inspector", "Live history.Stack timeline & cursor", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("CanUndo", func() string {
						if h.CanUndoSignal().Get() {
							return "true"
						}
						return "false"
					})
					metricTile("CanRedo", func() string {
						if h.CanRedoSignal().Get() {
							return "true"
						}
						return "false"
					})
					metricTile("Undo Depth", func() string {
						return fmt.Sprintf("%d", h.Meta().Index)
					})
					metricTile("Redo Depth", func() string {
						m := h.Meta()
						return fmt.Sprintf("%d", max(0, m.Len-m.Index))
					})
				})

				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text("Timeline Snapshots (click to Jump)").BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))

					ui.For(timeline.Get, func(st timelineStep) int { return st.Index }, func(st timelineStep) {
						step := st
						isCurrent := func() bool { return h.Meta().Index == step.Index }
						ui.ButtonBase().Role(ui.RoleButton).Label(fmt.Sprintf("Jump #%d: %s", step.Index, step.Label)).
							BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Padding(6, 10), s.Radius(8), s.BorderWidth(1), s.Cursor(s.CursorPointer)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								if isCurrent() {
									return s.Of(s.Background(t.AccentSubtle), s.BorderColor(t.Accent), s.TextColor(t.Foreground))
								}
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle), s.TextColor(t.TextSecondary))
							})).
							OnClick(func() {
								if h.Jump(step.Index) {
									logs.Add(fmt.Sprintf("Jump(%d) -> %s", step.Index, step.Label))
								}
							}).
							Children(func() {
								ui.Text(fmt.Sprintf("#%d · %s", step.Index, step.Label)).BaseStyle(s.FontSize(12), s.FontWeight(kit.TypeScale.LabelWeight))
								ui.Show(isCurrent, func() {
									kit.BadgeWith("Cursor", kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small, Pill: true})
								})
							})
					})
				})
			}, logs)
		},
	)
	_ = state
}
