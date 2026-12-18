package app

import (
	"fmt"
	"strings"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/form"
	"github.com/Cyenoch/mygostack/router"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const stageMaxWidth float32 = 1020

func isPhone() bool         { return ui.Current().Size().Get().Width < 640 }
func isCompactLayout() bool { return ui.Current().Size().Get().Width < 1024 }

type logEntry struct {
	ID   int
	Text string
}

type logBuffer struct {
	nextID int
	items  *ui.Signal[[]logEntry]
}

func newLogBuffer(initial ...string) *logBuffer {
	entries := make([]logEntry, 0, len(initial))
	for i, msg := range initial {
		entries = append(entries, logEntry{ID: i + 1, Text: msg})
	}
	return &logBuffer{
		nextID: len(initial),
		items:  ui.NewSignalFunc(entries, func(a, b []logEntry) bool { return false }),
	}
}

func (l *logBuffer) Add(msg string) {
	l.nextID++
	cur := l.items.Peek()
	next := make([]logEntry, 0, min(len(cur)+1, 14))
	next = append(next, logEntry{ID: l.nextID, Text: msg})
	for i := 0; i < len(cur) && len(next) < 14; i++ {
		next = append(next, cur[i])
	}
	l.items.Set(next)
}

func (l *logBuffer) Clear() {
	l.items.Set(nil)
}

func (l *logBuffer) Reader() ui.Reader[[]logEntry] {
	return l.items
}

func pageScrollFrame(label string, content func()) ui.Element {
	return kit.ScrollArea(kit.ScrollAreaOptions{
		Label:       label,
		Orientation: kit.ScrollVertical,
		FadeEdges:   true,
		FadeColor:   s.Palette.Background,
		Style:       []s.Attr{s.Grow(1), s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)},
	}, func() {
		ui.Column().
			BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center)).
			Children(func() {
				ui.Column().
					BaseStyle(s.Width(s.Fill), s.MaxWidth(stageMaxWidth), s.MinWidth(0)).
					Style(s.Dynamic(func() s.Attr {
						if isPhone() {
							return s.Of(s.Padding(16, 14, 48, 14), s.Gap(20))
						}
						if isCompactLayout() {
							return s.Of(s.Padding(24, 24, 56, 24), s.Gap(24))
						}
						return s.Of(s.Padding(28, 36, 64, 36), s.Gap(28))
					})).
					Children(content)
			})
	})
}

func playgroundSplit(controls func(), inspector func()) ui.Element {
	// Wrap against the actual pane after sidebar and page padding, in the same layout pass.
	return ui.Row().
		BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(16), s.Align(s.Start)).
		Children(func() {
			ui.Column().BaseStyle(s.MinWidth(0), s.Gap(14), s.Basis(560), s.Grow(8)).Children(controls)
			ui.Column().BaseStyle(s.MinWidth(0), s.Gap(14), s.Basis(328), s.Grow(1)).Children(inspector)
		})
}

func surfaceCard(title, subtitle string, trailing func(), content func()) ui.Element {
	return playgroundStage(title, subtitle, trailing, content)
}

func playgroundStage(title, subtitle string, headerTrailing func(), content func()) ui.Element {
	tokens := kit.CurrentTokens()
	return kit.Surface(func() {
		if title != "" || subtitle != "" || headerTrailing != nil {
			ui.Row().
				BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Gap(10), s.Wrap(true), s.MinWidth(0)).
				Children(func() {
					ui.Column().BaseStyle(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
						if title != "" {
							ui.Text(title).BaseStyle(s.FontSize(kit.TypeScale.Base), s.FontWeight(kit.TypeScale.HeadingWeight)).
								Style(s.TextColor(func() s.Color { return tokens().Foreground }))
						}
						if subtitle != "" {
							ui.Text(subtitle).BaseStyle(s.FontSize(kit.TypeScale.XS), s.LineHeight(1.4)).
								Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
						}
					})
					if headerTrailing != nil {
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(headerTrailing)
					}
				})
			ui.Box().BaseStyle(s.Width(s.Fill), s.Height(1)).Style(s.Background(func() s.Color { return tokens().BorderSubtle }))
		}
		if content != nil {
			content()
		}
	}, s.Width(s.Fill), s.MinWidth(0), s.Padding(18), s.Gap(14), s.Radius(16), s.Dynamic(func() s.Attr { return s.Shadow(tokens().Resting) }), s.When(isPhone, s.Padding(14), s.Gap(12)))
}

func inspectorPanel(title, subtitle string, metrics func(), logs *logBuffer) ui.Element {
	tokens := kit.CurrentTokens()
	return playgroundStage(title, subtitle, nil, func() {
		if metrics != nil {
			ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10), s.MinWidth(0)).Children(metrics)
		}
		if logs == nil {
			return
		}
		ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill)).Children(func() {
				sectionLabel("Event Log")
				kit.Button("Clear log", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).OnClick(logs.Clear)
			})
			scrollWell("Event Log", 176, func() {
				empty := func() bool { return len(logs.Reader().Get()) == 0 }
				ui.Show(empty, func() {
					ui.Column().BaseStyle(s.Width(s.Fill), s.Height(174), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text("Events appear here as you interact").BaseStyle(s.FontSize(12)).Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
					})
				})
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(7), s.Padding(10), s.FontSize(11), s.Font("monospace"), s.FontFeatures("tnum")).Children(func() {
					ui.For(logs.Reader().Get, func(e logEntry) int { return e.ID }, func(e logEntry) {
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).Children(func() {
							ui.Text(fmt.Sprintf("#%02d", e.ID)).BaseStyle(s.SingleLine(true), s.NoShrink(true)).Style(s.TextColor(func() s.Color { return tokens().Accent }))
							ui.Text(e.Text).BaseStyle(s.MinWidth(0), s.Grow(1), s.LineHeight(1.35)).Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
						})
					})
				}).Hidden(empty)
			})
		})
	})
}

func metricTile(label string, value func() string) ui.Element {
	return metricTileTone(label, value, nil)
}

func metricTileTone(label string, value func() string, tone func() kit.BadgeTone) ui.Element {
	tokens := kit.CurrentTokens()
	return kit.SurfaceMuted(func() {
		sectionLabel(label)
		ui.Text(value).BaseStyle(s.FontSize(15), s.FontWeight(kit.TypeScale.HeadingWeight), s.FontFeatures("tnum"), s.SingleLine(true), s.MinWidth(0)).
			Style(s.TextColor(func() s.Color {
				t := tokens()
				if tone == nil {
					return t.Foreground
				}
				return [...]s.Color{
					kit.BadgeNeutral: t.Foreground, kit.BadgeInfo: t.Info, kit.BadgeSuccess: t.Success,
					kit.BadgeWarning: t.Warning, kit.BadgeDanger: t.Danger, kit.BadgeTeal: t.Tones.Teal,
					kit.BadgeSky: t.Tones.Sky, kit.BadgeOrchid: t.Tones.Orchid, kit.BadgeViolet: t.Tones.Violet,
					kit.BadgeRose: t.Tones.Rose, kit.BadgeAmber: t.Tones.Amber, kit.BadgeGreen: t.Tones.Green,
				}[tone()]
			}))
	}, s.Grow(1), s.Basis(s.Percent(45)), s.MinWidth(112), s.Height(58), s.Justify(s.Center), s.Padding(0, 10), s.Gap(2), s.Radius(10))
}

func sectionLabel(text string) ui.Element {
	tokens := kit.CurrentTokens()
	return ui.Text(text).BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight), s.LetterSpacing(.4), s.FontFeatures("tnum"), s.SingleLine(true), s.MinWidth(0)).
		Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
}

func fixedBadge(label any, minWidth float32, opts kit.BadgeOptions) ui.Element {
	return ui.Row().BaseStyle(s.Direction(s.Horizontal), s.MinWidth(minWidth), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center), s.FontFeatures("tnum")).Children(func() {
		switch v := label.(type) {
		case string:
			kit.BadgeWith(v, opts)
		case func() string:
			kit.BadgeWith(v, opts)
		case ui.Reader[string]:
			kit.BadgeWith(v.Get, opts)
		default:
			panic(fmt.Sprintf("fixedBadge: unsupported label %T", v))
		}
	})
}

func statusBanner(height float32, tone func() kit.NoticeTone, text func() string, trailing func()) ui.Element {
	tokens := kit.CurrentTokens()
	return ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Height(height), s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 10), s.Gap(8), s.BorderWidth(1), s.Radius(10)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			color := [...]s.Color{kit.InfoTone: t.Info, kit.SuccessTone: t.Success, kit.WarningTone: t.Warning, kit.ErrorTone: t.Danger}[tone()]
			return s.Of(s.Background(color.Alpha(.08)), s.BorderColor(color.Alpha(.28)), s.TextColor(color))
		})).Children(func() {
		ui.Icon(lucide.Info()).BaseStyle(s.Size(14), s.NoShrink(true)).AccessHidden(true)
		ui.Text(text).BaseStyle(s.Grow(1), s.MinWidth(0), s.FontFeatures("tnum"), s.FontSize(12), s.SingleLine(true)).Style(s.TextColor(func() s.Color { return tokens().Foreground })).Tooltip(text)
		if trailing != nil {
			trailing()
		}
	})
}

func scrollWell(label string, height float32, content func()) ui.Element {
	tokens := kit.CurrentTokens()
	return kit.ScrollArea(kit.ScrollAreaOptions{
		Label: label, Orientation: kit.ScrollVertical, FadeEdges: true, FadeSize: 14, FadeColorFunc: func() s.Color { return tokens().SurfaceMuted },
		Style: []s.Attr{s.Width(s.Fill), s.Height(height), s.NoShrink(true), s.Radius(12), s.BorderWidth(1), s.Dynamic(func() s.Attr {
			t := tokens()
			return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
		})},
	}, content)
}

// Use in a column. ui.Form forces every descendant ui.Field into a horizontal label layout.
func stableBoundField[T any](label string, f *form.Field[T], hint string, badge func(), control func(*ui.Signal[T])) ui.Element {
	tokens := kit.CurrentTokens()
	return ui.Column().BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Gap(3)).Children(func() {
		field := ui.Field(label, func() { control(f.Signal()) }).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(13), s.FixedLineHeight(22), s.Gap(4))
		field.OnFocusLeave(f.Blur)
		form.BindField(f, field.Control())
		if badge != nil {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Position(s.Absolute), s.Top(0), s.Right(0), s.Height(22), s.Align(s.Center)).Children(badge)
		}
		invalid := func() bool { return f.Error() != "" }
		message := func() string {
			if err := f.Error(); err != "" {
				return err
			}
			return hint
		}
		footer := ui.Text(message).BaseStyle(s.Height(18), s.Width(s.Fill), s.SingleLine(true), s.FontSize(12)).Style(s.TextColor(func() s.Color {
			if invalid() {
				return tokens().Danger
			}
			return tokens().TextMuted
		})).Tooltip(message)
		field.Invalid(invalid).DescribedBy(footer).ErrorMessage(footer)
	})
}

// dualCodeTabs renders side-by-side "Native MyGo" (default) vs "With MyGo UI" code blocks.
// If onSelectTab is non-nil, tab selection stays synchronized with route search params.
func dualCodeTabs(nativeCode, uiCode string, initialTab int, onSelectTab func(int)) ui.Element {
	tokens := kit.CurrentTokens()
	tabIdx := ui.NewSignal(initialTab)
	if onSelectTab != nil {
		first := true
		ui.Watch(tabIdx.Get, func(idx, _ int) {
			if first {
				first = false
				return
			}
			onSelectTab(idx)
		})
	}

	return ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10), s.MinWidth(0)).Children(func() {
		ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
			kit.Tabs(tabIdx, kit.Choices{
				Label: "Implementation flavor",
				Items: []kit.Choice{
					{Label: "Native MyGo"},
					{Label: "With MyGo UI"},
				},
			})
			ui.Text(func() string {
				if tabIdx.Get() == 0 {
					return "Zero UI-kit dependency · egoist/mygo only"
				}
				return "Paired with Cyenoch/mygoui components"
			}).BaseStyle(s.FontSize(kit.TypeScale.XS)).
				Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
		})

		scrollWell("Code example", 340, func() {
			ui.DynamicOn(tabIdx.Get, func(index int) {
				code, filename := nativeCode, "native_mygo.go"
				if index == 1 {
					code, filename = uiCode, "with_mygoui.go"
				}
				kit.CodeBlock(strings.TrimSpace(code), kit.CodeBlockOptions{Filename: filename, Language: "go", LineNumbers: true, NotifyToast: true})
			})
		})
	})
}

func installPill(name, path string) ui.Element {
	command := "go get " + path + "@v0.6.0"
	tokens := kit.CurrentTokens()
	compact := func() bool { return ui.Current().Size().Get().Width < 1160 }
	return ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Height(36), s.Align(s.Center), s.Padding(0, 3, 0, 10), s.Gap(4), s.MinWidth(0), s.Radius(10), s.BorderWidth(1)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
		})).
		Children(func() {
			ui.Text(command).BaseStyle(s.Font("monospace"), s.FontSize(12), s.SingleLine(true), s.MinWidth(0), s.FontFeatures("tnum")).
				Style(s.When(compact, s.FontSize(10))).Selectable().Tooltip(command)
			kit.CopyButton("", func() string { return command }, kit.CopyOptions{NotifyToast: true, Button: kit.ButtonOptions{Variant: kit.Ghost}}).Label("Copy Install " + name)
		})
}

func renderPackagePage(state *SiteState, rc *router.Context[string, PackageSearch]) {
	pkg := findPackage(state.catalog, rc.Params)
	if pkg == nil {
		renderNotFoundPage(state, rc.Params)
		return
	}

	tabReader := rc.Select(func(s PackageSearch) string { return s.Tab })
	initialTab := 0
	if ui.Untrack(tabReader.Get) == "ui" {
		initialTab = 1
	}

	pageScrollFrame(pkg.Title+" documentation", func() {
		kit.PageHeaderWith(pkg.Title, kit.PageHeaderOptions{
			Breadcrumb:    []string{"MyGo Stack", string(pkg.Layer), pkg.Title},
			BreadcrumbFor: pkg.Title + " breadcrumb",
			OnBreadcrumb: func(idx int) {
				if idx == 0 {
					rc.Nav.Push(homeRoute.Target())
				}
			},
			Description: pkg.Tagline,
			Override: kit.Override{
				Style: []s.Attr{s.When(isPhone, s.Direction(s.Vertical), s.Align(s.Start), s.Wrap(false), s.Width(s.Fill))},
				Trailing: func() {
					installPill(pkg.Title, pkg.ImportPath).Style(s.MaxWidth(s.Fill))
				},
			},
		})

		pkg.RenderPlayground(state, pkg.Slug)

		renderHighlightsCard(pkg)

		ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10), s.MinWidth(0)).Children(func() {
			tokens := kit.CurrentTokens()
			ui.Text("Code Examples").BaseStyle(s.FontSize(18), s.FontWeight(kit.TypeScale.HeadingWeight)).
				Style(s.TextColor(func() s.Color { return tokens().Foreground })).
				Role(ui.RoleHeading).Level(2)
			dualCodeTabs(pkg.NativeCode, pkg.MyGoUICode, initialTab, func(idx int) {
				val := "native"
				if idx == 1 {
					val = "ui"
				}
				rc.UpdateSearch(func(s *PackageSearch) { s.Tab = val }, router.Replace())
			})
		})
	})
}

func renderHighlightsCard(pkg *PackageEntry) {
	tokens := kit.CurrentTokens()
	surfaceCard("Key Guarantees", pkg.Summary, nil, func() {
		ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(8), s.MinWidth(0)).Children(func() {
			for _, h := range pkg.Highlights {
				item := h
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(8), s.MinWidth(0)).Children(func() {
					ui.Icon(lucide.Check()).BaseStyle(s.Size(14), s.Margin(2, 0, 0, 0), s.NoShrink(true)).
						Style(s.TextColor(func() s.Color { return tokens().Success })).AccessHidden(true)
					ui.Text(item).BaseStyle(s.FontSize(kit.TypeScale.SM), s.LineHeight(1.45), s.Grow(1), s.MinWidth(0)).
						Style(s.TextColor(func() s.Color { return tokens().Foreground }))
				})
			}
		})
	})
}
