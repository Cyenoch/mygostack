package app

import (
	"fmt"
	"strings"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/action"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderKeycaps(chordText string) {
	tokens := kit.CurrentTokens()
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		for i, stroke := range strings.Fields(chordText) {
			if i > 0 {
				ui.Icon(lucide.ChevronRight()).BaseStyle(s.Size(12)).AccessHidden(true)
			}
			for _, key := range strings.Split(strings.NewReplacer("⌘", "⌘+", "⇧", "⇧+", "⌥", "⌥+", "⌃", "⌃+").Replace(stroke), "+") {
				ui.Box().
					BaseStyle(s.Height(24), s.MinWidth(22), s.Padding(0, 4), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1, 1, 3, 1), s.Radius(5)).
					Style(s.Dynamic(func() s.Attr {
						t := tokens()
						return s.Of(s.Background(t.SurfaceRaised), s.BorderColor(t.BorderStrong), s.Shadow(t.Resting))
					})).Children(func() {
					ui.Text(key).BaseStyle(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Bold), s.SingleLine(true))
				})
			}
		}
	})
}

func renderActionPlayground(_ *SiteState) {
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

	commands := []action.Spec{
		{ID: "demo.save", Label: "Save Document", Category: "File", Shortcuts: []action.Chord{action.MustChord("Mod+S")}},
		{ID: "demo.export", Label: "Export Bundle", Category: "File", Shortcuts: []action.Chord{action.MustChord("Mod+E")}},
		{ID: "demo.format", Label: "Format Buffer", Category: "Edit", Scopes: []action.Scope{"editor"}, Shortcuts: []action.Chord{action.MustChord("Mod+Shift+F")}},
		{ID: "demo.inbox", Label: "Go to Inbox", Category: "Navigate", Shortcuts: []action.Chord{action.MustChord("g i")}},
		{ID: "demo.deploy", Label: "Trigger Deploy", Category: "Navigate", Shortcuts: []action.Chord{action.MustChord("Mod+D")}},
	}
	for i := range commands {
		commands[i].Run = func(action.ExecContext) {}
	}
	ui.OnCleanup(reg.RegisterAll(commands...))
	action.UseScopeWhen(reg, "editor", editorScopeOn)

	save := reg.Binding("demo.save")
	standard, shifted := action.MustChord("Mod+S"), action.MustChord("Mod+Shift+S")
	conflicts := ui.NewMemoFunc(reg.Conflicts, nil)
	conflictCount := func() int { return len(conflicts.Get()) }
	hasConflict := func() bool { return conflictCount() > 0 }
	resolve := func() {
		reg.SetShortcuts("demo.export", action.MustChord("Mod+E"))
		logs.Add("resolved conflict: demo.export -> Mod+E")
	}
	playgroundSplit(func() {
		playgroundStage("Shortcut Registry, Conflicts & IME Guards", "Rebind a shortcut to see which commands share it.", func() {
			ui.DynamicOn(conflictCount, func(n int) {
				label, tone := "0 Conflicts", kit.BadgeSuccess
				if n > 0 {
					label, tone = fmt.Sprintf("%d Conflict(s)", n), kit.BadgeDanger
				}
				fixedBadge(label, 116, kit.BadgeOptions{Tone: tone, Size: kit.Small, Dot: true, Pill: true}).Style(s.Width(116))
			})
		}, func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
				kit.Button("Trigger Conflict", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small, Override: kit.Override{Leading: func() {
					ui.Icon(lucide.AlertTriangle()).
						BaseStyle(s.Size(13)).AccessHidden(true)
				}}}).Label("Trigger Conflict (Bind Export -> Mod+S)").OnClick(func() {
					chord := standard
					if save.Peek().ShortcutText == shifted.String() {
						chord = shifted
					}
					reg.SetShortcuts("demo.export", chord)
				})
				kit.Button(func() string {
					if save.Get().ShortcutText == standard.String() {
						return "Rebind Save → " + shifted.String()
					}
					return "Rebind Save → " + standard.String()
				}, kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
					Style(s.MinWidth(172), s.Width(172), s.Padding(0, 6), s.FontSize(12)).OnClick(func() {
					chord, name := standard, "Mod+S"
					if save.Peek().ShortcutText == standard.String() {
						chord, name = shifted, "Mod+Shift+S"
					}
					reg.SetShortcuts("demo.save", chord)
					logs.Add("SetShortcuts(demo.save, " + name + ")")
				})
			})
			statusBanner(46, func() kit.NoticeTone {
				if hasConflict() {
					return kit.ErrorTone
				}
				return kit.SuccessTone
			}, func() string {
				if !hasConflict() {
					if isPhone() {
						return "0 shortcut conflicts"
					}
					return "0 shortcut conflicts · Registry healthy"
				}
				c := conflicts.Get()[0]
				if isPhone() {
					return "Save ↔ Export · " + c.Chord.String()
				}
				scope := c.Scope
				if scope == action.ScopeGlobal {
					scope = "global"
				}
				return fmt.Sprintf("Collision on %s: %s ↔ %s (scope: %s)", c.Chord.String(), c.ExistingID, c.NewID, scope)
			}, func() {
				kit.Button("Resolve", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Label("Resolve Conflict").Disabled(func() bool { return !hasConflict() }).
					OnClick(resolve)
			})
			ui.Row().
				BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Wrap(true), s.Gap(8)).
				Children(func() {
					kit.Switch(editorScopeOn, `Active Scope: "editor"`, kit.CheckOptions{})
					var choices []kit.Choice
					for _, cat := range categories {
						choices = append(choices, kit.Choice{Label: cat})
					}
					kit.SegmentedControl(categoryFilter, kit.Choices{Label: "Category filter", Items: choices})
				})
			scrollWell("Registered commands", 310, func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(4), s.Padding(6)).Children(func() {
					for _, c := range commands {
						binding := reg.Binding(c.ID)
						scope := "global"
						if len(c.Scopes) > 0 {
							scope = string(c.Scopes[0])
						}
						off := func() bool { return !binding.Get().Visible }
						collision := func() bool {
							for _, conflict := range conflicts.Get() {
								if conflict.ExistingID == c.ID || conflict.NewID == c.ID {
									return true
								}
							}
							return false
						}
						ui.Row().
							BaseStyle(s.Direction(s.Horizontal), s.Height(56), s.Width(s.Fill), s.Align(s.Center), s.Padding(0, 8), s.Radius(9), s.BorderWidth(1), s.Gap(6)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								if collision() {
									return s.Of(s.Background(t.Danger.Alpha(.08)), s.BorderColor(t.Danger))
								}
								return s.Of(s.Background(t.Surface), s.BorderColor(t.BorderSubtle))
							}), s.When(off, s.Opacity(.6))).Hidden(func() bool { idx := categoryFilter.Get(); return idx != 0 && categories[idx] != c.Category }).
							Children(func() {
								ui.Column().BaseStyle(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Text(c.Label).BaseStyle(s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true)).Tooltip(c.Label)
									ui.Text(func() string {
										if isPhone() {
											return string(c.ID)
										}
										return string(c.ID) + " · " + scope
									}).
										BaseStyle(s.FontSize(11), s.Font("monospace"), s.SingleLine(true)).
										Style(s.TextColor(func() s.Color { return tokens().TextMuted })).Hidden(func() bool { return isPhone() && (off() || collision()) })
									ui.Show(func() bool { return isPhone() && collision() }, func() { fixedBadge("CONFLICT", 76, kit.BadgeOptions{Tone: kit.BadgeDanger, Size: kit.Small}) })
									ui.Show(func() bool { return isPhone() && off() }, func() { fixedBadge("Scope Off", 76, kit.BadgeOptions{Size: kit.Small}) })
								})
								ui.Row().BaseStyle(s.Width(82), s.Align(s.Center), s.Justify(s.Center)).Hidden(isPhone).Children(func() {
									ui.Show(collision, func() { fixedBadge("CONFLICT", 80, kit.BadgeOptions{Tone: kit.BadgeDanger, Size: kit.Small}) })
									ui.Show(off, func() { fixedBadge("Scope Off", 80, kit.BadgeOptions{Size: kit.Small}) })
								})
								ui.Row().
									BaseStyle(s.Direction(s.Horizontal), s.Width(124), s.Justify(s.End), s.Align(s.Center)).
									Style(s.When(isPhone, s.Width(98))).Children(func() {
									ui.DynamicOn(func() string {
										if off() {
											return c.Shortcuts[0].String()
										}
										return binding.Get().ShortcutText
									}, renderKeycaps)
								})
								kit.Button("Invoke", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Disabled(func() bool { return !binding.Get().Enabled }).
									OnClick(func() { reg.Invoke(c.ID, action.SourceButton) })
							})
					}
				})
			})
			kit.SurfaceMuted(func() {
				sectionLabel("UseOverlayInput · IME-safe Save shortcut")
				field := kit.TextInput(imeQuery, kit.InputOptions{Label: "IME safe input", Placeholder: "Save is paused while composing…"})
				action.UseOverlayInput(reg, field, action.OverlayInputOptions{Toggle: "demo.save"})
			}, s.Width(s.Fill), s.Padding(10), s.Gap(6), s.Radius(10))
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
