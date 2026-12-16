package app

import (
	"strings"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/router"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const stageMaxWidth float32 = 1020

func isPhone() bool         { return ui.Current().Size().Get().Width < 640 }
func isCompactLayout() bool { return ui.Current().Size().Get().Width < 1024 }
func isNarrowSplit() bool   { return ui.Current().Size().Get().Width < 860 }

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
	return ui.Box().
		BaseStyle(s.Width(s.Fill), s.MinWidth(0)).
		Style(s.Dynamic(func() s.Attr {
			if isNarrowSplit() {
				return s.Of(s.Direction(s.Vertical), s.Gap(16), s.Align(s.Stretch))
			}
			return s.Of(s.Direction(s.Horizontal), s.Gap(16), s.Align(s.Start))
		})).
		Children(func() {
			ui.Column().
				BaseStyle(s.MinWidth(0), s.Gap(14)).
				Style(s.Dynamic(func() s.Attr {
					if isNarrowSplit() {
						return s.Width(s.Fill)
					}
					return s.Of(s.Grow(1), s.Basis(0))
				})).
				Children(controls)

			ui.Column().
				BaseStyle(s.MinWidth(0), s.Gap(14)).
				Style(s.Dynamic(func() s.Attr {
					if isNarrowSplit() {
						return s.Width(s.Fill)
					}
					return s.Of(s.Width(328), s.NoShrink(true))
				})).
				Children(inspector)
		})
}

func surfaceCard(title, subtitle string, trailing func(), content func()) ui.Element {
	tokens := kit.CurrentTokens()
	return kit.Surface(func() {
		if title != "" || subtitle != "" || trailing != nil {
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
					if trailing != nil {
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(trailing)
					}
				})
		}
		if content != nil {
			content()
		}
	}, s.Width(s.Fill), s.MinWidth(0), s.Padding(18), s.Gap(14), s.Radius(16), s.When(isPhone, s.Padding(14), s.Gap(12)))
}

func inspectorPanel(title, subtitle string, metrics func(), logs *logBuffer) ui.Element {
	tokens := kit.CurrentTokens()
	return surfaceCard(title, subtitle, func() {
		if logs != nil {
			kit.Button("Clear log", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
				OnClick(logs.Clear)
		}
	}, func() {
		if metrics != nil {
			ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10), s.MinWidth(0)).Children(metrics)
		}
		if logs != nil {
			kit.Separator()
			ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6), s.MinWidth(0)).Children(func() {
				ui.Text("Event Log").BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
					Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
				ui.Show(func() bool { return len(logs.Reader().Get()) == 0 }, func() {
					ui.Text("No events yet.").BaseStyle(s.FontSize(kit.TypeScale.XS)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
				})
				ui.Column().
					BaseStyle(s.Width(s.Fill), s.Gap(4), s.Padding(8, 10), s.Radius(10), s.BorderWidth(1), s.MinWidth(0)).
					Style(s.Dynamic(func() s.Attr {
						t := tokens()
						return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
					})).
					Hidden(func() bool { return len(logs.Reader().Get()) == 0 }).
					Children(func() {
						ui.For(logs.Reader().Get, func(e logEntry) int { return e.ID }, func(e logEntry) {
							ui.Text(e.Text).
								BaseStyle(s.FontSize(11), s.Font("monospace"), s.LineHeight(1.35), s.MinWidth(0)).
								Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
						})
					})
			})
		}
	})
}

func metricTile(label string, value func() string) ui.Element {
	tokens := kit.CurrentTokens()
	return ui.Column().
		BaseStyle(s.Grow(1), s.Basis(120), s.MinWidth(105), s.Padding(10, 12), s.Gap(2), s.Radius(10), s.BorderWidth(1)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
		})).
		Children(func() {
			ui.Text(label).BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight)).
				Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
			ui.Text(value).BaseStyle(s.FontSize(14), s.FontWeight(kit.TypeScale.HeadingWeight), s.FontFeatures("tnum")).
				Style(s.TextColor(func() s.Color { return tokens().Foreground }))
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

		ui.Show(func() bool { return tabIdx.Get() == 0 }, func() {
			kit.CodeBlock(strings.TrimSpace(nativeCode), kit.CodeBlockOptions{
				Filename:    "native_mygo.go",
				Language:    "go",
				LineNumbers: true,
				MaxLines:    24,
				NotifyToast: true,
			})
		})
		ui.Show(func() bool { return tabIdx.Get() == 1 }, func() {
			kit.CodeBlock(strings.TrimSpace(uiCode), kit.CodeBlockOptions{
				Filename:    "with_mygoui.go",
				Language:    "go",
				LineNumbers: true,
				MaxLines:    24,
				NotifyToast: true,
			})
		})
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

	renderBadges := func() {
		ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			kit.BadgeWith(string(pkg.Layer), kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
			kit.BadgeWith("Live Playground", kit.BadgeOptions{Tone: kit.BadgeSuccess, Dot: true, Pill: true})
		})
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
				Trailing: func() {
					ui.Show(func() bool { return !isPhone() }, renderBadges)
				},
			},
		})

		ui.Show(isPhone, renderBadges)

		kit.Snippet("go get "+pkg.ImportPath+"@v0.3.0", kit.SnippetOptions{
			Prefix:      "$",
			Label:       "Install " + pkg.Title,
			NotifyToast: true,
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
