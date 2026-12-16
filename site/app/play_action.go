package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/action"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderKeycaps(parts [][]string, highlighted bool) {
	tokens := kit.CurrentTokens()
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		for i, stroke := range parts {
			if i > 0 {
				ui.Icon(lucide.ChevronRight()).BaseStyle(s.Size(12)).AccessHidden(true)
			}
			for _, key := range stroke {
				ui.Box().
					BaseStyle(s.Height(24), s.MinWidth(22), s.Padding(0, 4), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1, 1, 3, 1), s.Radius(5)).
					Style(s.Dynamic(func() s.Attr {
						t := tokens()
						if highlighted {
							return s.Of(s.Background(t.Accent.Alpha(.14)), s.BorderColor(t.Accent), s.Shadow(t.Resting))
						}
						return s.Of(s.Background(t.SurfaceRaised), s.BorderColor(t.BorderStrong), s.Shadow(t.Resting))
					})).Children(func() {
					ui.Text(key).BaseStyle(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Bold), s.SingleLine(true))
				})
			}
		}
	})
}

func chordCacheKey(chords []action.Chord) string {
	if len(chords) == 0 {
		return ""
	}
	parts := chords[0].Parts()
	if len(parts) == 0 {
		return chords[0].String()
	}
	var b strings.Builder
	for i, stroke := range parts {
		if i > 0 {
			b.WriteByte(' ')
		}
		for j, k := range stroke {
			if j > 0 {
				b.WriteByte('+')
			}
			b.WriteString(k)
		}
	}
	return b.String()
}

func formatHeldInput(mods ui.Modifiers, keys []ui.Key) string {
	var parts []string
	if mods != 0 {
		if strokes := action.Single(mods, ui.KeyA).Parts(); len(strokes) > 0 && len(strokes[0]) > 1 {
			parts = append(parts, strokes[0][:len(strokes[0])-1]...)
		}
	}
	for _, k := range keys {
		if label := action.Single(0, k).Parts(); len(label) > 0 && len(label[0]) > 0 {
			parts = append(parts, label[0][0])
		}
	}
	if len(parts) == 0 {
		return "None"
	}
	return strings.Join(parts, " + ")
}

func renderActionPlayground(_ *SiteState) {
	tokens := kit.CurrentTokens()
	logs := newLogBuffer("Initialized local action.Registry (0 conflicts)")

	editorScopeOn := ui.NewSignal(true)
	categoryFilter := ui.NewSignal(0) // 0=All, 1=File, 2=Edit, 3=Navigate
	hintModeIdx := ui.NewSignal(0)    // 0=Match Held, 1=Always, 2=Off
	recTargetIdx := ui.NewSignal(0)   // 0=Save, 1=Export, 2=Inbox, 3=Deploy
	invokeCount := ui.NewSignal(0)
	imeQuery := ui.NewSignal("")

	categories := []string{"All", "File", "Edit", "Navigate"}
	hintModes := []action.HintMode{action.HintMatching, action.HintActive, action.HintOff}
	recTargets := []struct {
		id    action.ID
		label string
	}{
		{"demo.save", "Save"},
		{"demo.export", "Export"},
		{"demo.inbox", "Inbox"},
		{"demo.deploy", "Deploy"},
	}

	reg := action.NewRegistry(action.RegistryOptions{
		WithoutRootObserver: true,
		HintMode:            action.HintMatching,
		HintDelay:           250 * time.Millisecond,
		OnConflict: func(c action.Conflict) {
			logs.Add(fmt.Sprintf("OnConflict: %s vs %s on %s", c.ExistingID, c.NewID, c.Chord.String()))
		},
		OnInvoke: func(ctx action.ExecContext) {
			invokeCount.Set(invokeCount.Peek() + 1)
			logs.Add(fmt.Sprintf("invoked %s (via=%s)", ctx.ID, actionSourceName(ctx.Via)))
		},
	})

	commands := []action.Spec{
		{ID: "demo.save", Label: "Save Document", Category: "File", RequireReset: true, Shortcuts: []action.Chord{action.MustChord("Mod+S")}},
		{ID: "demo.export", Label: "Export Bundle", Category: "File", Shortcuts: []action.Chord{action.MustChord("Mod+E")}},
		{ID: "demo.format", Label: "Format Buffer", Category: "Edit", Scopes: []action.Scope{"editor"}, Shortcuts: []action.Chord{action.MustChord("Mod+Shift+F")}},
		{ID: "demo.inbox", Label: "Go to Inbox", Category: "Navigate", Shortcuts: []action.Chord{action.MustChord("g i")}},
		{ID: "demo.deploy", Label: "Trigger Deploy", Category: "Navigate", Shortcuts: []action.Chord{action.MustChord("Mod+D")}},
		{ID: "demo.peek", Label: "Hold-to-Peek", Category: "Navigate", Trigger: action.TriggerKeyUp, Shortcuts: []action.Chord{action.Single(0, ui.KeySpace)}},
	}
	for i := range commands {
		commands[i].Run = func(action.ExecContext) {}
	}
	ui.OnCleanup(reg.RegisterAll(commands...))
	action.UseScopeWhen(reg, "editor", editorScopeOn)
	action.Mount(reg)

	rec := action.UseRecorder(reg, action.RecorderOptions{AutoCommit: true, AllowUnbind: true})
	ui.Watch(hintModeIdx.Get, func(idx, _ int) {
		if idx >= 0 && idx < len(hintModes) {
			reg.SetHintMode(hintModes[idx])
		}
	})

	save := reg.Binding("demo.save")
	standard, shifted := action.MustChord("Mod+S"), action.MustChord("Mod+Shift+S")
	conflicts := ui.NewMemoFunc(reg.Conflicts, nil)
	overrides := ui.NewMemoFunc(reg.Overrides, nil)
	conflictCount := func() int { return len(conflicts.Get()) }
	hasConflict := func() bool { return conflictCount() > 0 }
	hasOverrides := func() bool { return len(overrides.Get()) > 0 }
	resolve := func() {
		reg.SetShortcuts("demo.export", action.MustChord("Mod+E"))
		logs.Add("resolved conflict: demo.export -> Mod+E")
	}

	playgroundSplit(func() {
		stage := playgroundStage("Shortcut Registry, Conflicts & IME Guards", "Rebind, hold modifiers for hints, or record custom chords.", func() {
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
				kit.Button("Reset All", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
					Disabled(func() bool { return !hasOverrides() }).
					OnClick(func() {
						reg.ResetAllShortcuts()
						logs.Add("reset all shortcuts to registered defaults")
					})
			})
			statusBanner(44, func() kit.NoticeTone {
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
			kit.SurfaceMuted(func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(120)).Children(func() {
						sectionLabel("Held")
						ui.Text(func() string {
							return formatHeldInput(reg.HeldModifiers().Get(), reg.HeldKeys().Get())
						}).BaseStyle(s.Font("monospace"), s.FontSize(11), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).
							Style(s.TextColor(func() s.Color { return tokens().Foreground }))
					})
					ui.DynamicOn(func() bool { return reg.HintVisible("demo.save").Get() }, func(on bool) {
						label, tone := "Hint Off", kit.BadgeNeutral
						if on {
							label, tone = "Hint On", kit.BadgeInfo
						}
						fixedBadge(label, 78, kit.BadgeOptions{Tone: tone, Size: kit.Small, Pill: true}).Style(s.Width(78))
					})
					kit.SegmentedControl(hintModeIdx, kit.Choices{
						Label: "Shortcut hints",
						Items: []kit.Choice{
							{Label: "Match Held"},
							{Label: "Always"},
							{Label: "Off"},
						},
					})
				})
			}, s.Width(s.Fill), s.Padding(6, 10), s.Radius(10))
			kit.SurfaceMuted(func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
						var targetChoices []kit.Choice
						for _, rt := range recTargets {
							targetChoices = append(targetChoices, kit.Choice{Label: rt.label})
						}
						kit.SegmentedControl(recTargetIdx, kit.Choices{Label: "Record target", Items: targetChoices})
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
							kit.Button(func() string {
								if rec.State().Get().Phase != action.RecordIdle {
									return "Cancel"
								}
								return "Record Shortcut"
							}, kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
								Style(s.MinWidth(148), s.Width(148)).
								OnClick(func() {
									if rec.State().Peek().Phase != action.RecordIdle {
										rec.Cancel()
										return
									}
									target := recTargets[recTargetIdx.Peek()]
									rec.Start(target.id)
									logs.Add("recording shortcut for " + string(target.id))
								})
							kit.Button("Reset", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
								Disabled(func() bool {
									target := recTargets[recTargetIdx.Get()]
									_, overridden := overrides.Get()[target.id]
									return !overridden
								}).
								OnClick(func() {
									target := recTargets[recTargetIdx.Peek()]
									reg.ResetShortcuts(target.id)
									logs.Add("reset " + string(target.id) + " to default")
								})
						})
					})
					ui.Text(func() string {
						st := rec.State().Get()
						switch st.Phase {
						case action.RecordListening:
							return "Listening for " + string(st.TargetID) + " — press keys (Esc cancels, Backspace clears)"
						case action.RecordConflict:
							if st.Err != nil {
								return st.Err.Error()
							}
							return "Shortcut conflict detected"
						default:
							return "Select a command and press Record Shortcut to rebind."
						}
					}).BaseStyle(s.Height(18), s.FontSize(11), s.SingleLine(true), s.Width(s.Fill)).
						Style(s.TextColor(func() s.Color {
							if rec.State().Get().Phase == action.RecordConflict {
								return tokens().Danger
							}
							return tokens().TextMuted
						}))
				})
			}, s.Width(s.Fill), s.Padding(6, 10), s.Radius(10))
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
			scrollWell("Registered commands", 300, func() {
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
						overridden := func() bool {
							_, ok := overrides.Get()[c.ID]
							return ok
						}
						hintOn := func() bool { return binding.Get().ShowHint }
						ui.Row().
							BaseStyle(s.Direction(s.Horizontal), s.Height(44), s.Width(s.Fill), s.Align(s.Center), s.Padding(0, 8), s.Radius(9), s.BorderWidth(1), s.Gap(6)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								if collision() {
									return s.Of(s.Background(t.Danger.Alpha(.08)), s.BorderColor(t.Danger))
								}
								return s.Of(s.Background(t.Surface), s.BorderColor(t.BorderSubtle))
							}), s.When(off, s.Opacity(.6))).Hidden(func() bool { idx := categoryFilter.Get(); return idx != 0 && categories[idx] != c.Category }).
							Children(func() {
								ui.Column().BaseStyle(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									ui.Text(c.Label).BaseStyle(s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true)).Tooltip(c.Label)
									ui.Text(func() string {
										if isPhone() {
											return string(c.ID)
										}
										suffix := scope
										if c.Trigger == action.TriggerKeyUp {
											suffix += " · key-up"
										} else if c.RequireReset {
											suffix += " · reset"
										}
										return string(c.ID) + " · " + suffix
									}).
										BaseStyle(s.FontSize(11), s.Font("monospace"), s.SingleLine(true)).
										Style(s.TextColor(func() s.Color { return tokens().TextMuted })).Hidden(func() bool { return isPhone() && (off() || collision()) })
									ui.Show(func() bool { return isPhone() && collision() }, func() { fixedBadge("CONFLICT", 76, kit.BadgeOptions{Tone: kit.BadgeDanger, Size: kit.Small}) })
									ui.Show(func() bool { return isPhone() && off() }, func() { fixedBadge("Scope Off", 76, kit.BadgeOptions{Size: kit.Small}) })
								})
								ui.Row().BaseStyle(s.Width(82), s.Align(s.Center), s.Justify(s.Center)).Hidden(isPhone).Children(func() {
									ui.DynamicOn(func() int {
										switch {
										case collision():
											return 1
										case off():
											return 2
										case hintOn():
											return 3
										case overridden():
											return 4
										default:
											return 0
										}
									}, func(state int) {
										switch state {
										case 1:
											fixedBadge("CONFLICT", 80, kit.BadgeOptions{Tone: kit.BadgeDanger, Size: kit.Small})
										case 2:
											fixedBadge("Scope Off", 80, kit.BadgeOptions{Size: kit.Small})
										case 3:
											fixedBadge("Hint", 80, kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small})
										case 4:
											fixedBadge("Custom", 80, kit.BadgeOptions{Tone: kit.BadgeWarning, Size: kit.Small})
										}
									})
								})
								ui.Row().
									BaseStyle(s.Direction(s.Horizontal), s.Width(124), s.Justify(s.End), s.Align(s.Center)).
									Style(s.When(isPhone, s.Width(98))).Children(func() {
									ui.DynamicOn(func() string {
										if off() {
											return chordCacheKey(c.Shortcuts)
										}
										return fmt.Sprintf("%t|%s", hintOn(), chordCacheKey(reg.Shortcuts(c.ID)))
									}, func(string) {
										chords := c.Shortcuts
										if !ui.Untrack(off) {
											chords = ui.Untrack(func() []action.Chord { return reg.Shortcuts(c.ID) })
										}
										if len(chords) == 0 {
											ui.Text("Unbound").BaseStyle(s.FontSize(11), s.SingleLine(true)).
												Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
											return
										}
										renderKeycaps(chords[0].Parts(), ui.Untrack(hintOn))
									})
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
		stage.ObserveInput(reg.HandleInputEvent)
	},
		func() {
			inspectorPanel("Runtime Inspector", "Live action.Registry diagnostics", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("Registered", func() string { return fmt.Sprintf("%d", len(commands)) })
					metricTile("Conflicts", func() string {
						return fmt.Sprintf("%d", conflictCount())
					})
					metricTile("Invocations", func() string { return fmt.Sprintf("%d", invokeCount.Get()) })
					metricTile("Overrides", func() string { return fmt.Sprintf("%d", len(overrides.Get())) })
				})
				kit.SurfaceMuted(func() {
					sectionLabel("Overrides JSON")
					ui.Text(func() string {
						raw, err := json.Marshal(overrides.Get())
						if err != nil {
							return "{}"
						}
						return string(raw)
					}).BaseStyle(s.Font("monospace"), s.FontSize(11), s.SingleLine(true), s.Width(s.Fill)).
						Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
				}, s.Width(s.Fill), s.Height(52), s.Justify(s.Center), s.Padding(0, 10), s.Gap(2), s.Radius(10))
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
