package app

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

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
	decodeErrSig := ui.NewSignal("")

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

	// 2. Isolated memory Navigator + LeaveGuard
	inboxRoute := router.Route("demo-inbox", router.Path[router.NoParams]().Lit("inbox"))
	noteRoute := router.Route("demo-note", router.IntPath("/notes/:id"))
	settingsRoute := router.Route("demo-settings", router.Path[router.NoParams]().Lit("settings"))

	dirty := ui.NewSignal(false)
	navEvents := ui.NewSignal(0)
	historyTrace := newLogBuffer("/inbox")
	var activeBlocker *router.Blocker
	blockerActive := ui.NewSignal(false)

	demoTree, err := router.NewTree(
		router.Node(inboxRoute, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			ui.Text("Inbox Page (/inbox)").BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight))
		}),
		router.Node(noteRoute, func(rc *router.Context[int, router.NoSearch]) {
			blocker := router.UseLeaveGuard(rc, dirty.Get)
			activeBlocker = blocker
			ui.Watch(blocker.BlockedReader().Get, func(blocked, _ bool) {
				blockerActive.Set(blocked)
				if blocked {
					logs.Add("UseLeaveGuard blocked navigation (unsaved changes)")
				}
			})
			ui.Column().BaseStyle(s.Gap(4)).Children(func() {
				ui.Text(fmt.Sprintf("Note Editor (/notes/%d)", rc.Params)).
					BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight))
				ui.Text(func() string {
					if dirty.Get() {
						return "Leave Guard: ARMED (navigation blocked)"
					}
					return "Leave Guard: clear"
				}).BaseStyle(s.FontSize(11)).Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
			})
		}),
		router.Node(settingsRoute, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			ui.Text("Settings Page (/settings)").BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight))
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

	playgroundSplit(
		func() {
			surfaceCard("SearchCodec Builder & Isolated Memory Router", "Test StrNorm, StrCSV Sort/Dedupe/Filter, PreserveOrder, SafeChars, malformed decode, and UseLeaveGuard.", nil, func() {
				// SearchCodec Controls
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10)).Children(func() {
					kit.TextInput(queryText, kit.InputOptions{
						Label:       "Search query",
						Placeholder: "Search query...",
					})

					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
						ui.Text("CSV Categories (cat):").BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
							Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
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
						kit.Switch(preserveOrder, "Preserve Param Order", kit.CheckOptions{})
						kit.Switch(safeComma, "Keep Commas Unescaped", kit.CheckOptions{})
					})

					// Raw query decode tester (including malformed %ZZ)
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
						kit.TextInput(rawDecodeInput, kit.InputOptions{
							Label:       "Raw query string",
							Placeholder: "e.g. cat=wasm,core,bad!&q=%ZZ",
							Style:       []s.Attr{s.Grow(1), s.MinWidth(180)},
						})
						kit.Button("Decode Raw", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							OnClick(func() {
								raw := strings.TrimPrefix(strings.TrimSpace(rawDecodeInput.Peek()), "?")
								vals, parseErr := url.ParseQuery(raw)
								if parseErr != nil {
									decodeErrSig.Set(parseErr.Error())
									logs.Add("url.ParseQuery error: " + parseErr.Error())
									return
								}
								codec := buildDemoSearchCodec(preserveOrder.Peek(), safeComma.Peek())
								if codec.Err() != nil {
									decodeErrSig.Set(codec.Err().Error())
									return
								}
								decodeErrSig.Set("")
								parsed := codec.Decode(router.NewQueryReader(vals))
								queryText.Set(parsed.Query)
								if parsed.Cats == "" {
									selectedCats.Set(nil)
								} else {
									selectedCats.Set(strings.Split(parsed.Cats, ","))
								}
								logs.Add(fmt.Sprintf("Decoded -> Query=%q Cats=%q", parsed.Query, parsed.Cats))
							})
						kit.Button("Test Malformed %ZZ", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
							OnClick(func() {
								rawDecodeInput.Set("q=%ZZ&cat=dx")
								_, parseErr := url.ParseQuery("q=%ZZ&cat=dx")
								if parseErr != nil {
									decodeErrSig.Set(parseErr.Error())
									logs.Add("Malformed query caught safely: " + parseErr.Error())
								}
							})
					})

					ui.DynamicOn(decodeErrSig.Get, func(msg string) {
						if msg != "" {
							kit.Alert("Decode Error", kit.NoticeOptions{
								Tone:        kit.ErrorTone,
								Description: msg,
							})
						}
					})
				})

				kit.Separator()

				// Isolated Navigator Controls + Embedded View
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Text("Isolated Memory Navigator & UseLeaveGuard").
						BaseStyle(s.FontSize(kit.TypeScale.SM), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().Foreground }))

					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
						kit.Button("Push /inbox", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							OnClick(func() { demoNav.Push(inboxRoute.Target()) })
						kit.Button("Push /notes/42", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							OnClick(func() { demoNav.Push(noteRoute.To(42)) })
						kit.Button("Push /settings", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							OnClick(func() { demoNav.Push(settingsRoute.Target()) })
						kit.Button("Replace /settings", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
							OnClick(func() { demoNav.Replace(settingsRoute.Target()) })
						kit.Button("Back", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
							OnClick(func() { demoNav.Back() })
						kit.Button("Forward", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
							OnClick(func() { demoNav.Forward() })
					})

					kit.Switch(dirty, "Unsaved Changes (Blocks leaving /notes/42)", kit.CheckOptions{})

					ui.Show(blockerActive.Get, func() {
						kit.Alert("Navigation blocked by UseLeaveGuard", kit.NoticeOptions{
							Tone:        kit.WarningTone,
							Description: "Unsaved changes guard is active on /notes/42.",
						})
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(8)).Children(func() {
							kit.Button("Proceed Anyway", kit.ButtonOptions{Variant: kit.Danger, Size: kit.Small}).
								OnClick(func() {
									if activeBlocker != nil {
										dirty.Set(false)
										activeBlocker.Proceed()
										logs.Add("Blocker.Proceed() committed pending navigation")
									}
								})
							kit.Button("Stay on Page", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
								OnClick(func() {
									if activeBlocker != nil {
										activeBlocker.Reset()
										logs.Add("Blocker.Reset() canceled navigation")
									}
								})
						})
					})

					// Embedded isolated router viewport
					ui.Column().
						BaseStyle(s.Width(s.Fill), s.Height(78), s.Padding(12), s.Radius(12), s.BorderWidth(1)).
						Style(s.Dynamic(func() s.Attr {
							t := tokens()
							return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.Border))
						})).
						Children(func() {
							demoNav.View()
						})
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
					ui.Text("Canonical EncodeQuery").BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
					ui.Text(func() string {
						q := canonicalQuery()
						if q == "" {
							return "(empty query)"
						}
						return "?" + q
					}).BaseStyle(s.FontSize(12), s.Font("monospace")).
						Style(s.TextColor(func() s.Color { return tokens().Accent }))
				})

				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text("History Trace").BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
					ui.For(historyTrace.Reader().Get, func(e logEntry) int { return e.ID }, func(e logEntry) {
						ui.Text(e.Text).BaseStyle(s.FontSize(11), s.Font("monospace")).
							Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
					})
				})
			}, logs)
		},
	)
	_ = state
}
