package app

import (
	"fmt"
	"strings"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/action"
	"github.com/Cyenoch/mygostack/fuzzy"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	paletteAction action.ID = "action:palette"

	mygoRepoURL      = "https://github.com/egoist/mygo"
	mygostackRepoURL = "https://github.com/Cyenoch/mygostack"
	mygouiRepoURL    = "https://github.com/Cyenoch/mygoui"
	mygoiconsRepoURL = "https://github.com/Cyenoch/mygoicons"
)

var stackMarkSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 28 24"><rect x="2" y="3.5" width="24" height="4.4" rx="2.2" fill="#4F46E5"/><rect x="2" y="9.8" width="24" height="4.4" rx="2.2" fill="#0EA5E9"/><rect x="2" y="16.1" width="24" height="4.4" rx="2.2" fill="#10B981"/></svg>`))

var githubMarkSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="M12 2C6.477 2 2 6.484 2 12.017c0 4.425 2.865 8.18 6.839 9.504.5.092.682-.217.682-.483 0-.237-.008-.868-.013-1.703-2.782.605-3.369-1.343-3.369-1.343-.454-1.158-1.11-1.466-1.11-1.466-.908-.62.069-.608.069-.608 1.003.07 1.53 1.032 1.53 1.032.892 1.53 2.341 1.088 2.91.832.092-.647.35-1.088.636-1.338-2.22-.253-4.555-1.113-4.555-4.951 0-1.093.39-1.988 1.029-2.688-.103-.253-.446-1.272.098-2.65 0 0 .84-.27 2.75 1.026A9.564 9.564 0 0 1 12 6.844a9.59 9.59 0 0 1 2.504.337c1.909-1.296 2.747-1.027 2.747-1.027.546 1.379.202 2.398.1 2.651.64.7 1.028 1.595 1.028 2.688 0 3.848-2.339 4.695-4.566 4.943.359.309.678.92.678 1.855 0 1.338-.012 2.419-.012 2.747 0 .268.18.58.688.482A10.02 10.02 0 0 0 22 12.017C22 6.484 17.522 2 12 2Z"/></svg>`))

func renderBrandMark(tokens func() kit.Tokens) {
	ui.Image(stackMarkSVG).BaseStyle(s.Width(22), s.Height(19), s.NoShrink(true)).AccessHidden(true)
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.Text("MyGo Stack").BaseStyle(
			s.FontSize(15), s.FontWeight(kit.TypeScale.HeadingWeight),
			s.LetterSpacing(-0.35), s.NoWrap(true),
		).Style(s.When(isPhone, s.FontSize(14))).Style(s.TextColor(func() s.Color { return tokens().Foreground }))
		kit.BadgeWith("v0.5.0", kit.BadgeOptions{
			Tone: kit.BadgeNeutral,
			Size: kit.Small,
			Pill: true,
		}).Hidden(isPhone)
	})
}

func renderTopBar(state *SiteState) {
	tokens := kit.CurrentTokens()
	isNarrowBar := func() bool { return ui.Current().Size().Get().Width < 900 }

	sidebarClosed := func() bool {
		if isCompactLayout() {
			return !state.compactDrawer.Get()
		}
		return state.sidebarCollapsed.Get()
	}

	kit.TitleBar(kit.TitleBarOptions{
		Label: "MyGo Stack navigation",
		// KitProvider already animates the theme. Keep the bar and its text on the same frame.
		Style:     []s.Attr{ui.Animate(nil), s.When(isPhone, s.Padding(0, 8), s.Gap(4))},
		MinHeight: 52,
		Leading: func() {
			kit.Button("Toggle sidebar", kit.ButtonOptions{
				Variant: kit.Ghost,
				Size:    kit.Small,
				Override: kit.Override{
					Content: kit.Slot{
						Render: func() ui.Element {
							return ui.Icon(func() *ui.SVG {
								if isPhone() {
									return lucide.Menu()
								}
								if sidebarClosed() {
									return lucide.PanelLeftOpen()
								}
								return lucide.PanelLeftClose()
							}).BaseStyle(s.Size(16), s.NoShrink(true))
						},
					},
					Style: []s.Attr{
						s.Size(34), s.MinHeight(34), s.Padding(0), s.Radius(10), s.AlignSelf(s.Center),
						s.When(isPhone, s.Size(36), s.MinHeight(36)),
					},
				},
			}).OnClick(func() {
				state.stack.actions.Invoke("action:sidebar", action.SourceButton)
			})

			ui.ButtonBase().Role(ui.RoleButton).Label("MyGo Stack Home").
				BaseStyle(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7),
					s.MinHeight(34), s.Padding(0, 8, 0, 4), s.Radius(10),
					s.NoShrink(true), s.Cursor(s.CursorPointer),
				).
				Style(s.When(isPhone, s.Gap(5), s.Padding(0, 4, 0, 2), s.MinHeight(30))).
				Style(s.Dynamic(func() s.Attr {
					t := tokens()
					return s.Of(s.TextColor(t.Foreground), s.Hover(s.Background(t.SurfaceMuted)))
				})).
				OnClick(func() {
					state.nav.Push(homeRoute.Target())
					state.compactDrawer.Set(false)
				}).
				Children(func() {
					renderBrandMark(tokens)
				})

			// Ecosystem cross-links on desktop viewports
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.Margin(0, 0, 0, 8), s.NoShrink(true)).
				Hidden(isNarrowBar).
				Children(func() {
					for _, link := range []struct {
						label string
						url   string
					}{
						{"MyGo", mygoRepoURL},
						{"MyGo UI", mygouiRepoURL},
						{"MyGo Icons", mygoiconsRepoURL},
					} {
						l := link
						ui.ButtonBase().Role(ui.RoleLink).Label(l.label).
							BaseStyle(
								s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4),
								s.Height(30), s.Padding(0, 9), s.Radius(8), s.Cursor(s.CursorPointer), s.NoShrink(true),
							).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								return s.Of(s.TextColor(t.TextSecondary), s.Hover(s.Background(t.SurfaceMuted), s.TextColor(t.Foreground)))
							})).
							OnClick(func() { ui.Current().OpenURL(l.url) }).
							Children(func() {
								ui.Text(l.label).BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight), s.NoWrap(true))
								ui.Icon(lucide.ExternalLink()).BaseStyle(s.Size(11), s.NoShrink(true)).AccessHidden(true)
							})
					}
				})
		},
		Trailing: func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).
				Style(s.When(isPhone, s.Gap(4))).
				Children(func() {
					// Command Palette trigger: [🔍 Search    ⌘K]
					ui.ButtonBase().Role(ui.RoleButton).Label("Search").
						BaseStyle(
							s.Direction(s.Horizontal), s.Align(s.Center),
							s.Height(34), s.MinHeight(34), s.Padding(0, 8, 0, 10), s.Gap(8),
							s.Radius(10), s.BorderWidth(1), s.AlignSelf(s.Center),
							s.NoShrink(true), s.Cursor(s.CursorPointer),
						).
						Style(s.Dynamic(func() s.Attr {
							t := tokens()
							w := float32(200)
							h := float32(34)
							pad := s.Padding(0, 8, 0, 10)
							if isPhone() {
								w, h = 36, 36
								pad = s.Padding(0)
							} else if isCompactLayout() {
								w = 132
							}
							bg := t.Surface
							if t.Dark {
								bg = t.SurfaceMuted
							}
							attrs := []s.Attr{
								s.Width(w), s.Height(h), s.MinHeight(h), pad,
								s.Background(bg),
								s.BorderColor(t.Border),
								s.TextColor(t.TextMuted),
								s.Hover(s.BorderColor(t.BorderStrong), s.TextColor(t.TextSecondary)),
							}
							if isPhone() {
								attrs = append(attrs, s.Justify(s.Center), s.Gap(0))
							}
							return s.Of(attrs...)
						})).
						OnClick(func() {
							state.stack.actions.Invoke(paletteAction, action.SourceButton)
						}).
						Children(func() {
							ui.Icon(lucide.Search()).BaseStyle(s.Size(14), s.NoShrink(true)).
								Style(s.TextColor(func() s.Color { return tokens().TextMuted })).AccessHidden(true)
							ui.Text("Search").Hidden(isPhone).BaseStyle(s.FontSize(13), s.NoWrap(true)).
								Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
							ui.Spacer().Hidden(isPhone)
							ui.Row().BaseStyle(s.Align(s.Center), s.NoShrink(true)).
								Hidden(isPhone).
								Children(func() {
									binding := state.stack.actions.Binding(paletteAction)
									ui.DynamicOn(func() string { return binding.Get().ShortcutText }, func(text string) {
										if text != "" {
											kit.KbdText(text, kit.KbdOptions{Subtle: true})
										}
									})
								})
						})

					kit.ThemeSwitch(state.appearance, kit.Override{
						Style: []s.Attr{
							s.Size(34), s.MinHeight(34), s.Radius(10), s.AlignSelf(s.Center),
							s.When(isPhone, s.Size(36), s.MinHeight(36)),
						},
					})

					githubBtn := ui.ButtonBase().Role(ui.RoleButton).Label("GitHub").
						BaseStyle(
							s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
							s.Size(34), s.MinHeight(34), s.Radius(10), s.BorderWidth(1),
							s.AlignSelf(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer),
						).
						Style(s.When(isPhone, s.Size(36), s.MinHeight(36))).
						Style(s.Dynamic(func() s.Attr {
							t := tokens()
							return s.Of(
								s.Background(t.Surface),
								s.BorderColor(t.Border),
								s.TextColor(t.Foreground),
								s.Hover(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderStrong)),
							)
						})).
						OnClick(func() {
							ui.Current().OpenURL(mygostackRepoURL)
						}).
						Children(func() {
							ui.Icon(githubMarkSVG).BaseStyle(s.Size(15), s.NoShrink(true)).AccessHidden(true)
						})
					kit.Tooltip(githubBtn, "GitHub", kit.Override{})
				})
		},
	})
}

type navItemSpec struct {
	path     string
	label    string
	keywords string
}

func sidebarMatches(matcher *fuzzy.Matcher, pat fuzzy.Pattern, fields ...string) bool {
	if pat.Empty() {
		return true
	}
	_, ok := matcher.MatchFields(pat, len(fields), func(i int) (string, int) {
		w := 1
		if i == 0 {
			w = 2
		}
		return fields[i], w
	})
	return ok
}

func renderSidebar(state *SiteState, borderless bool) ui.Element {
	tokens := kit.CurrentTokens()
	matcher := fuzzy.NewMatcher()
	pattern := ui.NewMemoFunc(func() fuzzy.Pattern {
		return fuzzy.Compile(
			state.sidebarQuery.Get(),
			fuzzy.WithCrossFieldTerms(true),
			fuzzy.WithMinScore(1),
		)
	}, nil)

	overviewItems := []navItemSpec{
		{path: "/", label: "Overview", keywords: "home architecture packages stack"},
		{path: "/getting-started", label: "Getting Started", keywords: "install prerequisites go get setup"},
		{path: "/codegen", label: "Codegen (mygostackgen)", keywords: "codegen generate tool jsonschema db table fsm actions route form search"},
	}

	type pkgGroup struct {
		id    string
		title string
		layer PackageLayer
	}
	groups := []pkgGroup{
		{id: "sec-triad", title: string(LayerCoreTriad), layer: LayerCoreTriad},
		{id: "sec-data", title: "Local Data", layer: LayerLocalData},
		{id: "sec-dx", title: string(LayerDX), layer: LayerDX},
	}

	packagesInLayer := func(layer PackageLayer) []*PackageEntry {
		var out []*PackageEntry
		for _, p := range state.catalog {
			if p.Layer == layer {
				out = append(out, p)
			}
		}
		return out
	}

	visiblePkgCount := func(layer PackageLayer, pat fuzzy.Pattern) int {
		n := 0
		for _, p := range state.catalog {
			if p.Layer != layer {
				continue
			}
			if sidebarMatches(matcher, pat, p.Title, p.Slug, p.Summary, p.Keywords, string(p.Layer)) {
				n++
			}
		}
		return n
	}

	visibleOverviewCount := func(pat fuzzy.Pattern) int {
		n := 0
		for _, item := range overviewItems {
			if sidebarMatches(matcher, pat, item.label, item.path, item.keywords) {
				n++
			}
		}
		return n
	}

	return kit.SidebarWith(state.sidebarSelected, "MyGo Stack navigation", kit.SidebarOptions{
		Borderless: borderless,
		FadeEdges:  true,
		Style:      []s.Attr{s.Width(s.Fill), s.Grow(1), s.MinHeight(0)},
		Header: func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.Padding(12, 12, 8, 12), s.Gap(8)).Children(func() {
				kit.SearchInput(state.sidebarQuery, kit.InputOptions{
					Label:       "Filter packages",
					Placeholder: "Filter packages...",
					Style:       []s.Attr{s.Grow(1), s.MinWidth(0), s.MinHeight(34), s.Height(34)},
				})
				ui.Text(func() string {
					pat := pattern.Get()
					total := visibleOverviewCount(pat)
					for _, g := range groups {
						total += visiblePkgCount(g.layer, pat)
					}
					return fmt.Sprintf("%d", total)
				}).BaseStyle(s.Width(22), s.TextAlign(s.End), s.FontSize(11), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true)).
					Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
			})
		},
		Footer: func() {
			ui.Column().BaseStyle(s.Width(s.Fill), s.Padding(10, 14), s.Gap(6)).Children(func() {
				ui.Show(isCompactLayout, func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
						for _, link := range []struct {
							label string
							url   string
						}{
							{"MyGo", mygoRepoURL},
							{"MyGo UI", mygouiRepoURL},
							{"Icons", mygoiconsRepoURL},
						} {
							l := link
							ui.ButtonBase().Role(ui.RoleLink).Label(l.label).
								BaseStyle(s.Padding(2, 4), s.Radius(4), s.Cursor(s.CursorPointer)).
								Style(s.Dynamic(func() s.Attr {
									t := tokens()
									return s.Of(s.TextColor(t.TextSecondary), s.Hover(s.TextColor(t.Foreground)))
								})).
								OnClick(func() { ui.Current().OpenURL(l.url) }).
								Children(func() {
									ui.Text(l.label).BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight))
								})
						}
					})
				})
				ui.Text("MyGo Stack v0.5.0 · 12 packages").BaseStyle(s.FontSize(11), s.SingleLine(true), s.MinWidth(0)).
					Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
			})
		},
	}, func() {
		ovOpen := state.sectionOpen["sec-overview"]
		kit.SidebarSectionWith("Guide", kit.SidebarSectionOptions{
			Open:      ovOpen,
			CountFunc: func() string { return fmt.Sprintf("%d", visibleOverviewCount(pattern.Get())) },
		}, func() {
			for _, item := range overviewItems {
				it := item
				kit.SidebarItem(it.path, it.label, kit.SidebarItemOptions{}).
					Hidden(func() bool {
						return !sidebarMatches(matcher, pattern.Get(), it.label, it.path, it.keywords)
					})
			}
		}).Hidden(func() bool { return visibleOverviewCount(pattern.Get()) == 0 })

		for _, grp := range groups {
			g := grp
			openSig := state.sectionOpen[g.id]
			pkgs := packagesInLayer(g.layer)
			kit.SidebarSectionWith(g.title, kit.SidebarSectionOptions{
				Open:      openSig,
				CountFunc: func() string { return fmt.Sprintf("%d", visiblePkgCount(g.layer, pattern.Get())) },
			}, func() {
				for _, pkg := range pkgs {
					p := pkg
					kit.SidebarItem("/packages/"+p.Slug, p.Title, kit.SidebarItemOptions{Icon: p.Icon}).
						Style(s.Dynamic(func() s.Attr {
							t := tokens()
							return s.Checked(s.Background(t.AccentSubtle), s.TextColor(t.AccentStrong))
						})).
						Hidden(func() bool {
							return !sidebarMatches(matcher, pattern.Get(), p.Title, p.Slug, p.Summary, p.Keywords, string(p.Layer))
						})
				}
			}).Hidden(func() bool { return visiblePkgCount(g.layer, pattern.Get()) == 0 })
		}
	}).Style(s.Background(func() s.Color { return tokens().Surface }))
}

func mountSiteActions(state *SiteState) {
	r := state.stack.actions
	specs := []action.Spec{
		{
			ID: paletteAction, Label: "Command palette",
			Shortcuts: []action.Chord{action.Single(ui.Cmd, ui.KeyK)},
			Run: func(action.ExecContext) {
				if !state.window.ShortcutRepeated() {
					state.palette.Open.Set(!state.palette.Open.Peek())
				}
			},
		},
		{
			ID: "action:sidebar", Category: "View", Label: "Toggle navigation sidebar",
			Keywords: "sidebar drawer menu collapse",
			Run: func(action.ExecContext) {
				if state.window.Size().Peek().Width < 1024 {
					state.compactDrawer.Set(!state.compactDrawer.Peek())
					return
				}
				state.sidebarCollapsed.Set(!state.sidebarCollapsed.Peek())
			},
		},
		{
			ID: "action:theme", Category: "Appearance", Label: "Toggle Light / Dark mode",
			Keywords: "theme dark light mode appearance",
			Run: func(action.ExecContext) {
				state.appearance.Dark.Set(!state.appearance.Dark.Peek())
			},
		},
		{
			ID: "nav:home", Category: "Navigate", Label: "Home / Overview",
			Keywords: "home overview stack architecture",
			Run:      func(action.ExecContext) { state.nav.Push(homeRoute.Target()) },
		},
		{
			ID: "nav:getting-started", Category: "Navigate", Label: "Getting Started",
			Keywords: "install setup go get prerequisites",
			Run:      func(action.ExecContext) { state.nav.Push(gettingStartedRoute.Target()) },
		},
		{
			ID: "nav:codegen", Category: "Navigate", Label: "Codegen (cmd/mygostackgen)",
			Keywords: "codegen mygostackgen generate directives tool jsonschema db table fsm actions",
			Run:      func(action.ExecContext) { state.nav.Push(codegenRoute.Target()) },
		},
		{
			ID: "link:mygo", Category: "Ecosystem", Label: "Open MyGo on GitHub",
			Keywords: "egoist mygo runtime",
			Run:      func(action.ExecContext) { state.window.OpenURL(mygoRepoURL) },
		},
		{
			ID: "link:mygoui", Category: "Ecosystem", Label: "Open MyGo UI on GitHub",
			Keywords: "mygoui kit components",
			Run:      func(action.ExecContext) { state.window.OpenURL(mygouiRepoURL) },
		},
		{
			ID: "link:mygoicons", Category: "Ecosystem", Label: "Open MyGo Icons on GitHub",
			Keywords: "mygoicons lucide icons",
			Run:      func(action.ExecContext) { state.window.OpenURL(mygoiconsRepoURL) },
		},
		{
			ID: "link:github", Category: "Ecosystem", Label: "Open MyGo Stack on GitHub",
			Keywords: "github repo source",
			Run:      func(action.ExecContext) { state.window.OpenURL(mygostackRepoURL) },
		},
	}

	for accent := kit.Neutral; accent <= kit.Rose; accent++ {
		a := accent
		specs = append(specs, action.Spec{
			ID: action.ID(fmt.Sprintf("accent:%d", a)), Category: "Appearance",
			Label: "Accent: " + a.String(), Keywords: "theme color accent " + strings.ToLower(a.String()),
			Run: func(action.ExecContext) { state.appearance.Accent.Set(a) },
		})
	}

	for _, pkg := range state.catalog {
		p := pkg
		specs = append(specs, action.Spec{
			ID:       action.ID("pkg:" + p.Slug),
			Category: "Packages",
			Label:    fmt.Sprintf("%s — Live Playground", p.Title),
			Keywords: strings.Join([]string{p.Slug, string(p.Layer), p.Tagline, p.Keywords}, " "),
			Run: func(action.ExecContext) {
				state.nav.Push(packageRoute.To(p.Slug))
			},
		})
	}

	ui.OnCleanup(r.RegisterAll(specs...))
	action.Mount(r)
}
