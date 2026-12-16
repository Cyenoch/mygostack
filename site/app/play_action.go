package app

import (
	"fmt"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/action"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderActionPlayground(state *SiteState) {
	tokens := kit.CurrentTokens()
	logs := newLogBuffer("Initialized local action.Registry (0 conflicts)")

	editorScopeOn := ui.NewSignal(true)
	categoryFilter := ui.NewSignal(0) // 0=All, 1=File, 2=Edit, 3=Navigate
	invokeCount := ui.NewSignal(0)
	imeQuery := ui.NewSignal("")

	categories := []string{"All", "File", "Edit", "Navigate"}

	reg := action.NewRegistry(action.RegistryOptions{
		WithoutRootObserver: true,
		OnConflict: func(c action.Conflict) {
			logs.Add(fmt.Sprintf("OnConflict: %s vs %s on %s", c.ExistingID, c.NewID, c.Chord.String()))
		},
		OnInvoke: func(ctx action.ExecContext) {
			invokeCount.Set(invokeCount.Peek() + 1)
			logs.Add(fmt.Sprintf("invoked %s (via=%s)", ctx.ID, actionSourceName(ctx.Via)))
		},
	})

	type cmdMeta struct {
		id       action.ID
		label    string
		category string
		scope    string
	}
	commands := []cmdMeta{
		{id: "demo.save", label: "Save Document", category: "File", scope: "global"},
		{id: "demo.export", label: "Export Bundle", category: "File", scope: "global"},
		{id: "demo.format", label: "Format Buffer", category: "Edit", scope: "editor"},
		{id: "demo.inbox", label: "Go to Inbox", category: "Navigate", scope: "global"},
		{id: "demo.deploy", label: "Trigger Deploy", category: "Navigate", scope: "global"},
	}

	cleanup := reg.RegisterAll(
		action.Spec{
			ID:        "demo.save",
			Label:     "Save Document",
			Category:  "File",
			Shortcuts: []action.Chord{action.MustChord("Mod+S")},
			Run:       func(action.ExecContext) {},
		},
		action.Spec{
			ID:        "demo.export",
			Label:     "Export Bundle",
			Category:  "File",
			Shortcuts: []action.Chord{action.MustChord("Mod+E")},
			Run:       func(action.ExecContext) {},
		},
		action.Spec{
			ID:        "demo.format",
			Label:     "Format Buffer",
			Category:  "Edit",
			Scopes:    []action.Scope{"editor"},
			Shortcuts: []action.Chord{action.MustChord("Mod+Shift+F")},
			Run:       func(action.ExecContext) {},
		},
		action.Spec{
			ID:        "demo.inbox",
			Label:     "Go to Inbox",
			Category:  "Navigate",
			Shortcuts: []action.Chord{action.MustChord("g i")},
			Run:       func(action.ExecContext) {},
		},
		action.Spec{
			ID:        "demo.deploy",
			Label:     "Trigger Deploy",
			Category:  "Navigate",
			Shortcuts: []action.Chord{action.MustChord("Mod+D")},
			Run:       func(action.ExecContext) {},
		},
	)
	ui.OnCleanup(cleanup)
	action.UseScopeWhen(reg, "editor", editorScopeOn)

	saveRebound := ui.NewSignal(false)
	conflictCount := func() int { return len(reg.Conflicts()) }
	hasConflict := func() bool { return conflictCount() > 0 }

	playgroundSplit(
		func() {
			surfaceCard("Shortcut Registry, Conflicts & IME Guards", "Bind colliding chords to trigger Conflicts(), toggle scopes via UseScopeWhen, or test IME-safe overlay input.", func() {
				ui.DynamicOn(conflictCount, func(n int) {
					if n > 0 {
						kit.BadgeWith(fmt.Sprintf("%d Conflict(s)", n), kit.BadgeOptions{
							Tone: kit.BadgeDanger,
							Dot:  true,
							Pill: true,
						})
					} else {
						kit.BadgeWith("0 Conflicts", kit.BadgeOptions{
							Tone: kit.BadgeSuccess,
							Dot:  true,
							Pill: true,
						})
					}
				})
			}, func() {
				// Conflict & Rebinding controls
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8)).Children(func() {
					kit.Button("Trigger Conflict (Bind Export -> Mod+S)", kit.ButtonOptions{
						Variant: kit.Primary,
						Size:    kit.Small,
						Override: kit.Override{
							Leading: func() { ui.Icon(lucide.AlertTriangle()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true) },
						},
					}).OnClick(func() {
						chord := "Mod+S"
						if saveRebound.Peek() {
							chord = "Mod+Shift+S"
						}
						reg.SetShortcuts("demo.export", action.MustChord(chord))
					})

					kit.Button("Resolve Conflict", kit.ButtonOptions{
						Variant: kit.Secondary,
						Size:    kit.Small,
					}).Disabled(func() bool { return !hasConflict() }).OnClick(func() {
						reg.SetShortcuts("demo.export", action.MustChord("Mod+E"))
						logs.Add("resolved conflict: demo.export -> Mod+E")
					})

					kit.Button(func() string {
						if saveRebound.Get() {
							return "Rebind Save -> Mod+S"
						}
						return "Rebind Save -> Mod+Shift+S"
					}, kit.ButtonOptions{
						Variant: kit.Secondary,
						Size:    kit.Small,
					}).OnClick(func() {
						next := !saveRebound.Peek()
						saveRebound.Set(next)
						if next {
							reg.SetShortcuts("demo.save", action.MustChord("Mod+Shift+S"))
							logs.Add("SetShortcuts(demo.save, Mod+Shift+S)")
						} else {
							reg.SetShortcuts("demo.save", action.MustChord("Mod+S"))
							logs.Add("SetShortcuts(demo.save, Mod+S)")
						}
					})
				})

				// Conflict details banner when active
				ui.Show(hasConflict, func() {
					ui.DynamicOn(conflictCount, func(_ int) {
						conflicts := ui.Untrack(reg.Conflicts)
						if len(conflicts) == 0 {
							return
						}
						c := conflicts[0]
						kit.Alert(
							fmt.Sprintf("Shortcut collision on %s", c.Chord.String()),
							kit.NoticeOptions{
								Tone:        kit.ErrorTone,
								Description: fmt.Sprintf("%s and %s share scope %q.", c.ExistingID, c.NewID, string(c.Scope)),
							},
						)
					})
				})

				// Scope & Category filter
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Wrap(true), s.Gap(10)).Children(func() {
					kit.Switch(editorScopeOn, `Active Scope: "editor"`, kit.CheckOptions{})

					choices := make([]kit.Choice, len(categories))
					for i, cat := range categories {
						choices[i] = kit.Choice{Label: cat}
					}
					kit.SegmentedControl(categoryFilter, kit.Choices{
						Label: "Category filter",
						Items: choices,
					})
				})

				// Registered commands list
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6), s.MinWidth(0)).Children(func() {
					for _, cmd := range commands {
						c := cmd
						binding := reg.Binding(c.id)
						visibleByFilter := func() bool {
							idx := categoryFilter.Get()
							return idx == 0 || categories[idx] == c.category
						}

						ui.Row().
							BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Padding(8, 12), s.Radius(10), s.BorderWidth(1), s.Wrap(true), s.Gap(8)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
							})).
							Hidden(func() bool { return !visibleByFilter() }).
							Children(func() {
								ui.Column().BaseStyle(s.Gap(2), s.MinWidth(0)).Children(func() {
									ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										ui.Text(c.label).BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight)).
											Style(s.TextColor(func() s.Color { return tokens().Foreground }))
										kit.BadgeWith(c.category, kit.BadgeOptions{Tone: kit.BadgeNeutral, Size: kit.Small})
										kit.BadgeWith("scope:"+c.scope, kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small})
									})
									ui.Text(func() string {
										st := binding.Get()
										vis := "visible"
										if !st.Visible {
											vis = "hidden (scope inactive)"
										}
										return fmt.Sprintf("ID: %s · %s", c.id, vis)
									}).BaseStyle(s.FontSize(11), s.Font("monospace")).
										Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
								})

								ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
									ui.DynamicOn(func() string { return binding.Get().ShortcutText }, func(txt string) {
										if txt != "" {
											kit.KbdText(txt, kit.KbdOptions{Subtle: true})
										}
									})
									kit.Button("Invoke", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
										Disabled(func() bool { return !binding.Get().Enabled }).
										OnClick(func() {
											reg.Invoke(c.id, action.SourceButton)
										})
								})
							})
					}
				})

				kit.Separator()

				// IME-Safe UseOverlayInput demo
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6), s.MinWidth(0)).Children(func() {
					ui.Text("UseOverlayInput IME-Safe Field (Toggle: demo.save)").
						BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
					imeField := kit.TextInput(imeQuery, kit.InputOptions{
						Label:       "IME safe input",
						Placeholder: "Focus here: Mod+S triggers Save unless IME composition is active",
					})
					action.UseOverlayInput(reg, imeField, action.OverlayInputOptions{Toggle: "demo.save"})
				})
			})
		},
		func() {
			inspectorPanel("Runtime Inspector", "Live action.Registry diagnostics", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("Registered", func() string { return fmt.Sprintf("%d", len(commands)) })
					metricTile("Conflicts", func() string {
						return fmt.Sprintf("%d", conflictCount())
					})
					metricTile("Invocations", func() string { return fmt.Sprintf("%d", invokeCount.Get()) })
					metricTile("Editor Scope", func() string {
						if editorScopeOn.Get() {
							return "Active"
						}
						return "Inactive"
					})
				})
			}, logs)
		},
	)
	_ = state
}

func actionSourceName(src action.InvokeSource) string {
	switch src {
	case action.SourceAPI:
		return "API"
	case action.SourceShortcut:
		return "Shortcut"
	case action.SourcePalette:
		return "Palette"
	case action.SourceMenu:
		return "Menu"
	case action.SourceButton:
		return "Button"
	default:
		return "Unknown"
	}
}
