package app

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/router"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type demoSearch struct {
	Query string
	Cats  string
}

func normalizeDemoQuery(raw string) string {
	trimmed := strings.TrimSpace(raw)
	runes := []rune(trimmed)
	if len(runes) > 40 {
		return string(runes[:40])
	}
	return trimmed
}

func isValidDemoCat(cat string) bool {
	switch cat {
	case "core", "dx", "data", "ui", "wasm":
		return true
	default:
		return false
	}
}

func buildDemoSearchCodec(preserveOrder, safeComma bool) router.SearchCodec[demoSearch] {
	safe := ""
	if safeComma {
		safe = ","
	}
	return router.Search[demoSearch]().
		StrNorm("q", func(s *demoSearch) *string { return &s.Query }, "", normalizeDemoQuery).
		StrCSV("cat", func(s *demoSearch) *string { return &s.Cats }, router.CSVOptions{
			Trim:   true,
			Sort:   true,
			Dedupe: true,
			Filter: isValidDemoCat,
		}).
		WithWriterOptions(router.QueryWriterOptions{
			PreserveOrder: preserveOrder,
			SafeChars:     safe,
		})
}

func renderRouterPlayground(state *SiteState) {
	tokens := kit.CurrentTokens()
	logs := newLogBuffer("Initialized isolated SearchCodec + memory router.Navigator")

	// 1. SearchCodec playground signals
	queryText := ui.NewSignal("mygo stack")
	selectedCats := ui.NewSignalFunc([]string{"dx", "core"}, slices.Equal)
	preserveOrder := ui.NewSignal(true)
	safeComma := ui.NewSignal(true)
	rawDecodeInput := ui.NewSignal("cat=wasm,core,wasm,invalid!&q=%20hello%20world%20")

	activeCodec := func() router.SearchCodec[demoSearch] {
		return buildDemoSearchCodec(preserveOrder.Get(), safeComma.Get())
	}

	currentStruct := func() demoSearch {
		cats := slices.Clone(selectedCats.Get())
		return demoSearch{
			Query: normalizeDemoQuery(queryText.Get()),
			Cats:  strings.Join(cats, ","),
		}
	}

	canonicalQuery := func() string {
		codec := activeCodec()
		// Round-trip through Decode -> EncodeQuery to show canonical normalization
		raw := codec.EncodeQuery(currentStruct())
		vals, _ := url.ParseQuery(raw)
		decoded := codec.Decode(router.NewQueryReader(vals))
		return codec.EncodeQuery(decoded)
	}

	type decodedQuery struct {
		value demoSearch
		err   string
	}
	decode := ui.NewMemo(func() decodedQuery {
		vals, err := url.ParseQuery(strings.TrimPrefix(strings.TrimSpace(rawDecodeInput.Get()), "?"))
		if err != nil {
			return decodedQuery{err: err.Error()}
		}
		codec := activeCodec()
		if err := codec.Err(); err != nil {
			return decodedQuery{err: err.Error()}
		}
		return decodedQuery{value: codec.Decode(router.NewQueryReader(vals))}
	})

	// 2. Isolated memory Navigator + LeaveGuard
	inboxRoute := router.Route("demo-inbox", router.Path[router.NoParams]().Lit("inbox"))
	noteRoute := router.Route("demo-note", router.IntPath("/notes/:id"))
	settingsRoute := router.Route("demo-settings", router.Path[router.NoParams]().Lit("settings"))

	dirty := ui.NewSignal(false)
	navEvents := ui.NewSignal(0)
	historyTrace := newLogBuffer("/inbox")

	demoTree, err := router.NewTree(
		router.Node(inboxRoute, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10), s.Padding(16)).Children(func() {
				ui.Text("Inbox Page (/inbox)").BaseStyle(s.FontSize(16), s.FontWeight(kit.TypeScale.HeadingWeight))
				sectionLabel("Deployment review · 1 new note")
				kit.Button("Open Note #42", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small, Override: kit.Override{Trailing: func() { ui.Icon(lucide.ArrowRight()).BaseStyle(s.Size(14)).AccessHidden(true) }}}).OnClick(func() { rc.Nav.Push(noteRoute.To(42)) })
			})
		}),
		router.Node(noteRoute, func(rc *router.Context[int, router.NoSearch]) {
			blocker := router.UseLeaveGuard(rc, dirty.Get)
			ui.Watch(blocker.IsBlocked, func(blocked, _ bool) {
				if blocked {
					logs.Add("UseLeaveGuard blocked navigation (unsaved changes)")
				}
			})
			ui.Box().BaseStyle(s.Width(s.Fill), s.Height(172)).Children(func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.Padding(16), s.Gap(12)).Hidden(blocker.IsBlocked).Children(func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
						ui.Text(fmt.Sprintf("Note Editor (/notes/%d)", rc.Params)).BaseStyle(s.FontSize(14), s.FontWeight(kit.TypeScale.HeadingWeight), s.SingleLine(true), s.MinWidth(0))
						fixedBadge(func() string {
							if dirty.Get() {
								return "GUARD ARMED"
							}
							return "GUARD OFF"
						}, 106, kit.BadgeOptions{Size: kit.Small, Pill: true, Tone: kit.BadgeInfo})
					})
					sectionLabel("Deployment review")
					kit.Switch(dirty, "Unsaved Changes", kit.CheckOptions{}).Label("Unsaved Changes (Blocks leaving /notes/42)")
				})
				ui.Show(blocker.IsBlocked, func() {
					ui.Column().BaseStyle(s.Width(s.Fill), s.Height(172), s.Padding(10), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Radius(10)).Style(s.Background(func() s.Color { return tokens().Warning.Alpha(.08) })).Children(func() {
						ui.Text("Navigation blocked by UseLeaveGuard").BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.HeadingWeight))
						ui.Text("Unsaved changes on /notes/42").BaseStyle(s.FontSize(12))
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(8)).Children(func() {
							kit.Button("Stay", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Label("Stay on Page").OnClick(func() {
								blocker.Reset()
								logs.Add("Blocker.Reset() canceled navigation")
							})
							kit.Button("Discard & Leave", kit.ButtonOptions{Variant: kit.Danger, Size: kit.Small}).Label("Proceed Anyway").OnClick(func() {
								dirty.Set(false)
								blocker.Proceed()
								logs.Add("Blocker.Proceed() committed pending navigation")
							})
						})
					})
				})
			})
		}),
		router.Node(settingsRoute, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			ui.Column().BaseStyle(s.Width(s.Fill), s.Padding(16), s.Gap(10)).Children(func() {
				ui.Text("Settings Page (/settings)").BaseStyle(s.FontSize(16), s.FontWeight(kit.TypeScale.HeadingWeight))
				sectionLabel("Memory history")
				kit.Button("Replace with Inbox", kit.ButtonOptions{Size: kit.Small, Variant: kit.Secondary}).OnClick(func() { rc.Nav.Replace(inboxRoute.Target()) })
			})
		}),
	)
	if err != nil {
		panic(err)
	}

	demoNav := router.NewNavigator(
		demoTree,
		router.WithInitialLocation("/inbox"),
		router.WithTransition(ui.PageNone),
	)
	ui.OnCleanup(demoNav.Close)

	ui.Watch(demoNav.PathReader().Get, func(loc, prev string) {
		if prev == "" {
			return
		}
		navEvents.Set(navEvents.Peek() + 1)
		historyTrace.Add(demoNav.Location())
	})

	allCats := []string{"core", "dx", "data", "ui", "wasm"}

	querySuffix := func() string {
		if q := canonicalQuery(); q != "" {
			return "?" + q
		}
		return ""
	}
	address := func() string { return "app://mygostack" + demoNav.Location() + querySuffix() }
	playgroundSplit(
		func() {
			playgroundStage("SearchCodec Builder & Isolated Memory Router", "", nil, func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6), s.Padding(6), s.Radius(12)).Style(s.Background(func() s.Color { return tokens().SurfaceMuted })).Children(func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.Gap(4)).Children(func() {
						for _, item := range []struct {
							label string
							icon  *ui.SVG
							click func()
						}{{"Back", lucide.ArrowLeft(), demoNav.Back}, {"Forward", lucide.ArrowRight(), demoNav.Forward}, {"Replace /settings", lucide.Settings(), func() { demoNav.Replace(settingsRoute.Target()) }}} {
							kit.Button("", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small, Override: kit.Override{Content: kit.Slot{Render: func() ui.Element {
								return ui.Icon(item.icon).BaseStyle(s.Size(16)).AccessHidden(true)
							}}}}).Style(s.MinWidth(30), s.Width(30), s.Padding(0)).Label(item.label).Tooltip(item.label).OnClick(item.click)
						}
						ui.ButtonBase().Label("Copy address").Tooltip(address).OnClick(func() {
							ui.Current().WriteClipboard(ui.Untrack(address))
							logs.Add("Copied preview URL")
						}).BaseStyle(s.Direction(s.Horizontal), s.Grow(1), s.MinWidth(0), s.Height(32), s.Radius(8), s.Align(s.Center), s.Padding(0, 8), s.FontSize(12), s.Font("monospace")).Style(s.Background(func() s.Color { return tokens().Surface })).Children(func() {
							ui.Text("app://mygostack").BaseStyle(s.SingleLine(true), s.NoShrink(true)).Style(s.TextColor(func() s.Color { return tokens().TextMuted })).Hidden(isPhone)
							ui.Text(demoNav.Location).BaseStyle(s.SingleLine(true), s.NoShrink(true), s.FontWeight(kit.TypeScale.HeadingWeight)).Style(s.TextColor(func() s.Color { return tokens().Accent }))
							ui.Text(querySuffix).BaseStyle(s.SingleLine(true), s.MinWidth(0), s.Grow(1))
							ui.Icon(lucide.Copy()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true)
						})
					})
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(4)).Children(func() {
						for _, target := range []router.Target{inboxRoute.Target(), noteRoute.To(42), settingsRoute.Target()} {
							kit.Button(target.Path(), kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).Label("Push "+target.Path()).Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 4), s.FontSize(12), s.Background(func() s.Color {
								if demoNav.Location() == target.Path() {
									return tokens().Surface
								}
								return s.Transparent
							})).OnClick(func() { demoNav.Push(target) })
						}
					})
					ui.Box().BaseStyle(s.Width(s.Fill), s.Height(172), s.Radius(10), s.Overflow(s.Clip)).Style(s.Background(func() s.Color { return tokens().Surface })).Children(func() { demoNav.View() })
				})
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						sectionLabel("SearchCodec")
						kit.TextInput(queryText, kit.InputOptions{Label: "Search query", Placeholder: "Search query…", Style: []s.Attr{s.Grow(1), s.Basis(100), s.MinWidth(96)}})
						for _, cat := range allCats {
							c := cat
							checked := func() bool { return slices.Contains(selectedCats.Get(), c) }
							ui.ButtonBase().Role(ui.RoleCheckBox).Label("cat:"+c).Checked(checked).
								BaseStyle(s.Height(26), s.Padding(0, 10), s.Radius(999), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
								Style(s.Dynamic(func() s.Attr {
									t := tokens()
									if checked() {
										return s.Of(s.Background(t.Foreground), s.BorderColor(t.Foreground), s.TextColor(t.Background))
									}
									return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.Border), s.TextColor(t.TextSecondary))
								})).
								OnClick(func() {
									cur := slices.Clone(selectedCats.Peek())
									if idx := slices.Index(cur, c); idx >= 0 {
										cur = append(cur[:idx], cur[idx+1:]...)
									} else {
										cur = append(cur, c)
									}
									selectedCats.Set(cur)
									logs.Add("toggled cat=" + c)
								}).
								Children(func() {
									ui.Text(c).BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight))
								})
						}
					})

					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(12)).Children(func() {
						kit.Switch(preserveOrder, "Preserve Order", kit.CheckOptions{}).Label("Preserve Param Order")
						kit.Switch(safeComma, "Safe Commas", kit.CheckOptions{}).Label("Keep Commas Unescaped")
					})

					// Raw query decode tester (including malformed %ZZ)
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
						kit.TextInput(rawDecodeInput, kit.InputOptions{
							Label:       "Raw query string",
							Placeholder: "e.g. cat=wasm,core,bad!&q=%ZZ",
							Style:       []s.Attr{s.Grow(1), s.Basis(130), s.MinWidth(120)},
						})
						kit.Button("Decode Raw", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							OnClick(func() {
								result := decode.Peek()
								if result.err != "" {
									logs.Add("url.ParseQuery error: " + result.err)
									return
								}
								parsed := result.value
								queryText.Set(parsed.Query)
								if parsed.Cats == "" {
									selectedCats.Set(nil)
								} else {
									selectedCats.Set(strings.Split(parsed.Cats, ","))
								}
								logs.Add(fmt.Sprintf("Decoded -> Query=%q Cats=%q", parsed.Query, parsed.Cats))
							})
						kit.Button("Test %ZZ", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).Label("Test Malformed %ZZ").
							OnClick(func() {
								rawDecodeInput.Set("q=%ZZ&cat=dx")
								logs.Add("Malformed query caught safely: " + decode.Peek().err)
							})
					})

					statusBanner(36, func() kit.NoticeTone {
						if decode.Get().err != "" {
							return kit.ErrorTone
						}
						return kit.SuccessTone
					}, func() string {
						if err := decode.Get().err; err != "" {
							return "Decode Error · " + err
						}
						return "Decoded cleanly"
					}, nil)
				})
			})
		},
		func() {
			inspectorPanel("Runtime Inspector", "SearchCodec & Navigator state", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("Nav Location", func() string { return demoNav.Location() })
					metricTile("NavPhase", func() string {
						_ = demoNav.Location()
						return demoNav.Phase().String()
					})
					metricTile("Guard", func() string {
						if dirty.Get() {
							return "Armed"
						}
						return "Clear"
					})
					metricTile("Transitions", func() string { return fmt.Sprintf("%d", navEvents.Get()) })
				})

				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(4)).Children(func() {
					sectionLabel("History Trace")
					scrollWell("History Trace", 96, func() {
						ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(4), s.Padding(8), s.FontFeatures("tnum")).Children(func() {
							ui.For(historyTrace.Reader().Get, func(e logEntry) int { return e.ID }, func(e logEntry) {
								ui.Text(fmt.Sprintf("#%02d  %s", e.ID, e.Text)).BaseStyle(s.SingleLine(true), s.FontSize(12), s.Font("monospace")).Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
							})
						})
					})
				})
			}, logs)
		},
	)
	_ = state
}
