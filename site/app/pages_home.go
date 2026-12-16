package app

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/fuzzy"
	"github.com/Cyenoch/mygostack/pace"
	"github.com/Cyenoch/mygostack/query"
	"github.com/Cyenoch/mygostack/router"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderHomePage(state *SiteState, rc *router.Context[router.NoParams, router.NoSearch]) {
	tokens := kit.CurrentTokens()
	stacked := func() bool { return ui.Current().Size().Get().Width < 900 }
	pageScrollFrame("MyGo Stack overview", func() {
		ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(16), s.Align(s.Stretch)).
			Style(s.When(stacked, s.Direction(s.Vertical))).Children(func() {
			ui.Column().BaseStyle(s.MinWidth(0), s.Padding(22), s.Gap(16), s.Justify(s.Center)).
				Style(s.When(isPhone, s.Padding(12), s.Gap(12)), s.When(func() bool { return !stacked() }, s.Basis(0), s.Grow(52))).
				Draw(func(p *ui.Painter, r ui.Rect) {
					accent := ui.Untrack(tokens).Accent
					p.FillRadialGradient(r, ui.RadialGradient{Center: ui.Point{X: .95, Y: .05}, Radius: r.W * .85,
						Stops: []ui.GradientStop{{Color: accent.Alpha(.14)}, {At: 1, Color: accent.Alpha(0)}},
					}, 16)
				}).Children(func() {
				ui.Text("Headless Application Primitives for Go & MyGo").Role(ui.RoleHeading).Level(1).
					BaseStyle(s.FontSize(36), s.FontWeight(s.Bold), s.LetterSpacing(-.8), s.LineHeight(1.12)).
					Style(s.When(compactHero, s.FontSize(28)), s.TextColor(func() s.Color { return tokens().Foreground }))
				ui.Text("Build reactive Go apps with 12 independent packages, from typed forms and shared caches to 120fps AI agent streams.").
					BaseStyle(s.FontSize(15), s.LineHeight(1.45)).Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
				installPill("MyGo Stack", "github.com/Cyenoch/mygostack").Style(s.AlignSelf(s.Start), s.MaxWidth(s.Fill))
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
					kit.Button("Getting Started", kit.ButtonOptions{Variant: kit.Primary, Override: kit.Override{Trailing: homeArrow}}).
						OnClick(func() { rc.Nav.Push(gettingStartedRoute.Target()) })
					kit.Button("Codegen", kit.ButtonOptions{Variant: kit.Secondary}).OnClick(func() { rc.Nav.Push(codegenRoute.Target()) })
				})
			})
			ui.Column().BaseStyle(s.MinWidth(0), s.Justify(s.Center)).Style(s.When(func() bool { return !stacked() }, s.Basis(0), s.Grow(48))).Children(func() {
				renderHeroWorkbench(state)
			})
		})
		var core, dx []*PackageEntry
		for _, pkg := range state.catalog {
			if pkg.Layer == LayerDX {
				dx = append(dx, pkg)
			} else {
				core = append(core, pkg)
			}
		}
		packageDirectory(state, "Core & Data", core)
		packageDirectory(state, string(LayerDX), dx)
	})
}

func homeArrow() {
	ui.Icon(lucide.ArrowRight()).BaseStyle(s.Size(14), s.NoShrink(true)).AccessHidden(true)
}

func compactHero() bool {
	return ui.Current().Size().Get().Width < 1160
}

func renderHeroWorkbench(state *SiteState) {
	selected := ui.NewSignal(0)
	demos := []struct {
		title, name, slug string
		render            func()
	}{
		{"Singleflight 3→1", "Query", "query", heroSingleflight},
		{"Pace Pulse", "Pace", "pace", heroPulse},
		{"Fuzzy 0-Alloc", "Fuzzy", "fuzzy", heroFuzzy},
	}
	playgroundStage("Hero Workbench", "", nil, func() {
		var choices []kit.Choice
		for _, demo := range demos {
			choices = append(choices, kit.Choice{Label: demo.title, Override: kit.Override{Style: []s.Attr{
				s.Grow(1), s.Padding(0, 4), s.FontSize(12), s.FontFeatures("tnum"), s.When(compactHero, s.FontSize(11), s.Padding(0, 2)),
			}}})
		}
		kit.Tabs(selected, kit.Choices{Label: "Hero demos", Items: choices, Style: []s.Attr{s.Width(s.Fill), s.Gap(2)}})
		ui.Column().BaseStyle(s.Height(196), s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.DynamicOn(selected.Get, func(index int) {
				demo := demos[index]
				demo.render()
				kit.Button("Open "+demo.name+" Playground", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small, Override: kit.Override{Trailing: homeArrow, Style: []s.Attr{s.AlignSelf(s.Start)}}}).
					OnClick(func() { state.nav.Push(packageRoute.To(demo.slug)) })
			})
		})
	})
}

func heroSingleflight() {
	const duration = 450 * time.Millisecond
	window := ui.Current()
	tokens := kit.CurrentTokens()
	client := query.NewClient()
	ui.OnCleanup(client.Close)
	type batch struct {
		started time.Time
		hits    atomic.Int32
	}
	current := ui.NewSignal[*batch](nil)
	def := query.Define(query.Spec[*batch, int32]{Name: "home-singleflight", StaleTime: time.Minute, Fetch: func(ctx context.Context, key *batch) (int32, error) {
		key.hits.Add(1)
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(duration):
			return key.hits.Load(), nil
		}
	}})
	var callers [3]*query.Result[int32]
	for i := range callers {
		callers[i] = query.UseConditional(client, def, func() (*batch, bool) { b := current.Get(); return b, b != nil })
	}
	busy := func() bool {
		if current.Get() == nil {
			return false
		}
		for _, caller := range callers {
			if !caller.HasData() && caller.Err() == nil {
				return true
			}
		}
		return false
	}
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(108), s.Align(s.Center), s.Padding(0, 10), s.Radius(12)).
		Style(s.Background(func() s.Color { return tokens().SurfaceMuted })).Children(func() {
		ui.Column().BaseStyle(s.Gap(6)).Children(func() {
			for _, name := range []string{"Caller A", "Caller B", "Caller C"} {
				kit.BadgeWith(name, kit.BadgeOptions{Tone: kit.BadgeViolet, Size: kit.Small, Pill: true, Override: kit.Override{Style: []s.Attr{s.Height(24)}}})
			}
		})
		track := ui.Box().BaseStyle(s.Height(100), s.Grow(1), s.MinWidth(0)).Draw(func(p *ui.Painter, r ui.Rect) {
			t := ui.Untrack(tokens)
			mid := r.Y + r.H/2
			progress := float32(1)
			if b := current.Peek(); b != nil && !p.ReduceMotion() {
				progress = min(1, max(0, float32(p.Now().Sub(b.started))/float32(duration)))
				if progress < 1 {
					p.AnimationFrame()
				}
			}
			for i := range callers {
				offset := float32(i-1) * 30
				var path ui.Path
				path.MoveTo(r.X, mid+offset).CubeTo(r.X+r.W/3, mid+offset, r.X+2*r.W/3, mid, r.X+r.W, mid)
				p.StrokePath(&path, 2, t.Accent.Alpha(.48))
				if progress < 1 {
					y := mid + offset*(1-progress)*(1-progress)*(1+2*progress)
					p.Fill(ui.Rect{X: r.X + r.W*progress - 4, Y: y - 4, W: 8, H: 8}, t.Accent, 4)
				}
			}
		})
		ui.Watch(current.Get, func(*batch, *batch) { track.Repaint() })
		fixedBadge(func() string {
			if busy() {
				return "Fetching"
			}
			if callers[0].HasData() {
				return fmt.Sprintf("%d hit", callers[0].Data())
			}
			return "Origin API"
		}, 82, kit.BadgeOptions{Tone: kit.BadgeSuccess, Pill: true})
	})
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Height(34), s.Align(s.Center), s.Gap(10), s.Width(s.Fill)).Children(func() {
		kit.Button("Fire 3×", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).Disabled(busy).OnClick(func() { current.Set(&batch{started: window.Now()}) })
		ui.Text(func() string {
			if current.Get() == nil {
				return "Request the same key 3 times"
			}
			if busy() {
				return "3 callers sharing a request…"
			}
			if err := callers[0].Err(); err != nil {
				return err.Error()
			}
			hits := callers[0].Data()
			return fmt.Sprintf("%d callers → %d hit · %d deduped", len(callers), hits, int32(len(callers))-hits)
		}).BaseStyle(s.FontSize(12), s.FontFeatures("tnum"), s.MinWidth(0), s.SingleLine(true))
	})
}

func heroPulse() {
	const wait = 300 * time.Millisecond
	const span = 4 * time.Second
	window := ui.Current()
	tokens := kit.CurrentTokens()
	var lanes [3][]time.Time
	counts := ui.NewSignal([3]int{})
	var track ui.Element
	mark := func(lane int) {
		ticks := append(lanes[lane], window.Now())
		lanes[lane] = ticks[max(0, len(ticks)-80):]
		n := counts.Peek()
		n[lane]++
		counts.Set(n)
		track.Repaint()
	}
	clock := pace.ContextClock(window)
	deb := pace.UseDebouncer(mark, pace.DebounceOptions{Wait: wait, Clock: clock})
	thr := pace.UseThrottler(mark, pace.ThrottleOptions{Interval: wait, Clock: clock})
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(108), s.Radius(12), s.Padding(0, 10), s.Align(s.Center)).
		Style(s.Background(func() s.Color { return tokens().SurfaceMuted })).Children(func() {
		ui.Column().BaseStyle(s.Width(104)).Children(func() {
			for i, label := range []string{"Raw", "Debounced", "Throttled"} {
				ui.Text(func() string { return fmt.Sprintf("%s %d", label, counts.Get()[i]) }).BaseStyle(s.FixedLineHeight(32), s.FontSize(12), s.SingleLine(true), s.FontFeatures("tnum"))
			}
		})
		track = ui.Box().BaseStyle(s.Grow(1), s.Height(96)).Draw(func(p *ui.Painter, r ui.Rect) {
			t := ui.Untrack(tokens)
			colors := [...]s.Color{t.TextSecondary, t.Accent, t.Success}
			active := false
			for i, ticks := range lanes {
				y := r.Y + 16 + 32*float32(i)
				p.Line(r.X, y, r.X+r.W, y, 1, t.BorderStrong)
				for _, tick := range ticks {
					age := p.Now().Sub(tick)
					if age > span {
						continue
					}
					active = true
					x := r.X + (r.W-2)*(1-float32(age)/float32(span))
					p.Fill(ui.Rect{X: x, Y: y - 10, W: 2, H: 20}, colors[i], 1)
				}
			}
			if active && !p.ReduceMotion() {
				p.AnimationFrame()
			}
		})
	})
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Height(34), s.Align(s.Center), s.Gap(10)).Children(func() {
		kit.Button("Pulse", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).OnClick(func() {
			mark(0)
			deb.Trigger(1)
			thr.Trigger(2)
		})
		sectionLabel("300 ms window")
	})
}

func heroFuzzy() {
	tokens := kit.CurrentTokens()
	term := ui.NewSignal("")
	catalog := buildFuzzyCatalog()
	matcher := fuzzy.NewMatcher()
	var matches []fuzzy.Match
	type result struct {
		pattern fuzzy.Pattern
		elapsed int64
		names   [3]string
	}
	search := ui.NewMemoFunc(func() result {
		start := time.Now()
		out := result{pattern: fuzzy.Compile(term.Get(), fuzzy.WithMaxResults(3))}
		matches = matcher.SearchInto(matches, out.pattern, len(catalog), func(i int) string { return catalog[i].ID })
		out.elapsed = time.Since(start).Microseconds()
		for i, m := range matches {
			out.names[i] = catalog[m.Index].ID
		}
		return out
	}, nil)
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Height(40)).Children(func() {
		kit.SearchInput(term, kit.InputOptions{Label: "Find an API", Placeholder: "Try rollback or highlight", Style: []s.Attr{s.Grow(1), s.MinWidth(0)}})
		ui.Text(func() string { return fmt.Sprintf("%d µs", search.Get().elapsed) }).BaseStyle(s.Width(68), s.TextAlign(s.End), s.SingleLine(true), s.FontSize(12), s.FontFeatures("tnum"))
	})
	kit.SurfaceMuted(func() {
		ui.Show(func() bool { return search.Get().names[0] == "" }, func() { sectionLabel("No matching APIs") })
		for i := range 3 {
			var spans []ui.Span
			ui.Spans(func() []ui.Span {
				r := search.Get()
				t := tokens()
				spans = fuzzy.HighlightSpansInto(spans, r.names[i], r.pattern, s.Of(s.Background(t.AccentSubtle), s.TextColor(t.AccentStrong), s.FontWeight(s.Bold)))
				return spans
			}).BaseStyle(s.SingleLine(true), s.Font("monospace"), s.FontSize(13), s.FixedLineHeight(26))
		}
	}, s.Width(s.Fill), s.Height(102), s.Gap(0), s.Padding(10), s.Radius(12))
}

func packageDirectory(state *SiteState, title string, packages []*PackageEntry) {
	tokens := kit.CurrentTokens()
	ui.Column().BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Gap(12)).Children(func() {
		ui.Text(title).Role(ui.RoleHeading).Level(2).
			BaseStyle(s.FontSize(18), s.FontWeight(kit.TypeScale.HeadingWeight), s.LetterSpacing(-.3)).
			Style(s.TextColor(func() s.Color { return tokens().Foreground }))
		ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(12), s.Align(s.Stretch)).Children(func() {
			for _, pkg := range packages {
				ui.ButtonBase().Role(ui.RoleButton).Label("Open "+pkg.Title).
					BaseStyle(s.Direction(s.Vertical), s.MinWidth(0), s.Grow(1), s.Padding(16), s.Gap(10), s.Radius(14), s.BorderWidth(1), s.Cursor(s.CursorPointer)).
					Style(s.Dynamic(func() s.Attr {
						t := tokens()
						basis := s.Percent(46)
						if isPhone() {
							basis = s.Fill
						}
						return s.Of(s.Basis(basis), s.Background(t.Surface), s.BorderColor(t.Border), s.Hover(s.BorderColor(t.AccentBorder), s.Background(t.SurfaceHover)))
					})).OnClick(func() { state.nav.Push(packageRoute.To(pkg.Slug)) }).Children(func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(pkg.Icon).BaseStyle(s.Size(18)).Style(s.TextColor(func() s.Color { return tokens().Accent })).AccessHidden(true)
						ui.Text(pkg.Title).BaseStyle(s.Font("monospace"), s.FontSize(16), s.FontWeight(s.Semibold))
						ui.Spacer()
						if pkg.Layer == LayerCoreTriad {
							sectionLabel("Core Triad")
						}
						if pkg.Layer == LayerLocalData {
							sectionLabel("Local Data")
							sectionLabel("1 package")
						}
						homeArrow()
					})
					ui.Text(pkg.Tagline).BaseStyle(s.FontSize(13), s.LineHeight(1.4), s.Grow(1)).Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
					kit.BadgeWith(pkg.Capability, kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small, Pill: true, Override: kit.Override{Style: []s.Attr{s.AlignSelf(s.Start), s.FontFeatures("tnum"), s.SingleLine(true)}}})
				})
			}
		})
	})
}

func renderGettingStartedPage(state *SiteState, rc *router.Context[router.NoParams, router.NoSearch]) {
	tokens := kit.CurrentTokens()

	nativeQuickstart := `package main

import (
    "context"
    "time"

    "github.com/Cyenoch/mygostack/query"
    "github.com/egoist/mygo"
    "github.com/egoist/mygo/ui"
)

var greetingDef = query.Define(query.Spec[string, string]{
    Name:      "greeting",
    StaleTime: time.Minute,
    Fetch: func(ctx context.Context, name string) (string, error) {
        return "Hello, " + name + "!", nil
    },
})

func main() {
    client := query.NewClient()
    defer client.Close()

    mygo.App.WhenReady(func() {
        mygo.NewWindow(mygo.WindowOptions{
            Title: "MyGo Stack Quickstart",
            Content: ui.View(func() {
                res := query.UseKey(client, greetingDef, "Go 1.27")
                res.View(query.Render[string]{
                    Loading: func() { ui.Text("Loading...") },
                    Error:   func(err error, retry func()) { ui.Button("Retry").OnClick(retry) },
                    Content: func(data ui.Reader[string]) ui.Element { return ui.Text(data.Get) },
                })
            }),
        })
    })
    _ = mygo.App.Run()
}`

	uiQuickstart := `package main

import (
    "github.com/Cyenoch/mygostack/form"
    kit "github.com/Cyenoch/mygoui"
    "github.com/egoist/mygo/ui"
)

func ProfileView() {
    f := form.New(form.FormOptions{AutoRebase: true})
    email := form.NewField(f, "").
        WithName("email").
        WithValidate(form.Trimmed(form.Required("Required"), form.Email("Invalid email")))

    kit.Surface(func() {
        kit.BoundField("Work email", email, "Validated without reflection", func(sig *ui.Signal[string]) {
            kit.TextInput(sig, kit.InputOptions{Placeholder: "dev@company.com"})
        })
        kit.Button("Continue", kit.ButtonOptions{Variant: kit.Primary}).
            OnClick(func() { f.Submit(saveEmail) })
    })
}`

	pageScrollFrame("Getting Started", func() {
		kit.PageHeaderWith("Getting Started", kit.PageHeaderOptions{
			Breadcrumb:    []string{"MyGo Stack", "Getting Started"},
			BreadcrumbFor: "Getting Started breadcrumb",
			OnBreadcrumb: func(idx int) {
				if idx == 0 {
					rc.Nav.Push(homeRoute.Target())
				}
			},
			Description: "Install MyGo Stack v0.5.1 in Go 1.27.3+ and pair headless state primitives with native MyGo or MyGo UI.",
		})

		surfaceCard("1. Prerequisites & Installation", "Single direct runtime dependency: github.com/egoist/mygo v1.0.0-beta.13+", nil, func() {
			ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8)).Children(func() {
					kit.BadgeWith("Go 1.27.3+", kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true})
					kit.BadgeWith("egoist/mygo v1.0.0-beta.13+", kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
					kit.BadgeWith("WASM Clean", kit.BadgeOptions{Tone: kit.BadgeSuccess, Dot: true, Pill: true})
				})
				kit.Snippet("go get github.com/Cyenoch/mygostack@v0.5.1", kit.SnippetOptions{
					Prefix:      "$",
					Label:       "Install mygostack",
					NotifyToast: true,
				})
			})
		})

		surfaceCard("2. Zero-Cross-Dependency Modularity", "Import only the packages your app uses.", nil, func() {
			ui.Text("All 12 top-level packages (router, query, form, db, ai, pace, table, action, history, fsm, selection, fuzzy) have zero imports of one another and zero direct reflect or regexp imports. SQLite bridges live separately in db/sqltx so WASM builds stay minimal.").
				BaseStyle(s.FontSize(kit.TypeScale.SM), s.LineHeight(1.5)).
				Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))

			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(8), s.Wrap(true)).Children(func() {
				for _, slug := range []string{"ai", "query", "form", "fsm", "action", "fuzzy"} {
					sl := slug
					kit.Button("Explore "+sl, kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
						OnClick(func() { rc.Nav.Push(packageRoute.To(sl)) })
				}
			})
		})

		ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10), s.MinWidth(0)).Children(func() {
			ui.Text("3. Quickstart: Native MyGo vs With MyGo UI").
				BaseStyle(s.FontSize(18), s.FontWeight(kit.TypeScale.HeadingWeight)).
				Style(s.TextColor(func() s.Color { return tokens().Foreground })).
				Role(ui.RoleHeading).Level(2)
			dualCodeTabs(nativeQuickstart, uiQuickstart, 0, nil)
		})
	})
}

func renderCodegenPage(state *SiteState, rc *router.Context[router.NoParams, router.NoSearch]) {
	tokens := kit.CurrentTokens()

	type directiveSpec struct {
		tab       string
		directive string
		summary   string
		input     string
		generated string
	}

	directives := []directiveSpec{
		{
			tab:       "tool",
			directive: "//mygostack:tool",
			summary:   "Generates deterministic Draft 2020-12 JSON Schema and ToolMetadata methods discovered automatically by ai.DefineTool with zero runtime reflection.",
			input: `//go:generate go tool mygostackgen

// Apply a rolling or canary configuration patch to a service.
//mygostack:tool name=apply_config_patch
type PatchInput struct {
    Service  string ` + "`json:\"service\" tool:\"desc=Target service identifier\"`" + `
    MaxConns int    ` + "`json:\"max_conns\" tool:\"desc=Connection pool limit\"`" + `
    Strategy string ` + "`json:\"strategy,omitempty\" tool:\"enum=canary|rolling\"`" + `
}`,
			generated: `const PatchInputToolName = "apply_config_patch"

var PatchInputToolSchema = json.RawMessage(` + "`" + `{"type":"object","properties":{"service":{"type":"string","description":"Target service identifier"},"max_conns":{"type":"integer","description":"Connection pool limit"},"strategy":{"type":"string","enum":["canary","rolling"]}},"required":["service","max_conns"],"additionalProperties":false}` + "`" + `)

func (PatchInput) ToolMetadata() (string, string) {
    return PatchInputToolName, "Apply a rolling or canary configuration patch to a service."
}

func (PatchInput) ToolSchema() json.RawMessage {
    return PatchInputToolSchema
}`,
		},
		{
			tab:       "db",
			directive: "//mygostack:db",
			summary:   "Wraps same-package sqlc *Queries into typed db.UseLive queries and sqltx.Tx writes with key-type verification.",
			input: `//go:generate go tool mygostackgen

//mygostack:db
type Store struct {
    Queries    *Queries
    Todos      int64 ` + "`db:\"table=todos\"`" + `
    GetTodo    func(context.Context, int64) (Todo, error)            ` + "`db:\"read,row=todos\"`" + `
    ListTodos  func(context.Context) ([]Todo, error)                 ` + "`db:\"read,table=todos\"`" + `
    RenameTodo func(context.Context, RenameTodoParams) (int64, error) ` + "`db:\"write,row=todos,key=ID\"`" + `
}`,
			generated: `type StoreRepo struct {
    db         *sql.DB
    q          *Queries
    hub        *db.Hub
    todosTable db.Table[int64]
}

func (r *StoreRepo) UseGetTodo(key func() int64, opts ...db.LiveOptions) *db.Live[Todo] {
    return db.UseLive(r.hub, key, func(id int64) db.Dependency {
        return r.todosTable.Row(id)
    }, r.q.GetTodo, opts...)
}

func (r *StoreRepo) RenameTodo(ctx context.Context, arg RenameTodoParams) (int64, error) {
    var rows int64
    err := sqltx.Tx(ctx, r.db, r.hub, func(tx *sql.Tx, ch *db.Changes) error {
        var err error
        rows, err = r.q.WithTx(tx).RenameTodo(ctx, arg)
        ch.Touch(r.todosTable.Row(arg.ID))
        return err
    })
    return rows, err
}`,
		},
		{
			tab:       "table",
			directive: "//mygostack:table",
			summary:   "Generates typed table.Field projections, Column slices, and SortableIDs without reflection.",
			input: `//mygostack:table
type InvoiceRow struct {
    ID      string ` + "`table:\"-\"`" + `
    Account string ` + "`table:\"account,sort\"`" + `
    Amount  int64  ` + "`table:\"amount,sort\"`" + `
    Actions struct{} ` + "`table:\"actions,nosort\"`" + `
}`,
			generated: `var InvoiceRowFields = struct {
    Account table.Field[InvoiceRow, string]
    Amount  table.Field[InvoiceRow, int64]
}{
    Account: table.Ordered("account", func(r InvoiceRow) string { return r.Account }),
    Amount:  table.Ordered("amount", func(r InvoiceRow) int64 { return r.Amount }),
}

func InvoiceRowColumns() []table.Column[InvoiceRow] {
    return []table.Column[InvoiceRow]{
        InvoiceRowFields.Account.Column(),
        InvoiceRowFields.Amount.Column(),
        table.Display[InvoiceRow]("actions"),
    }
}

func InvoiceRowSortableIDs() []string { return []string{"account", "amount"} }`,
		},
		{
			tab:       "fsm",
			directive: "//mygostack:fsm",
			summary:   "Generates exhaustive enum stringers, All<Enum>s() slices, and panic-checked Match<Enum> helpers.",
			input: `//mygostack:fsm
type AuthState uint8

const (
    AuthSignedOut AuthState = iota
    AuthChecking
    AuthSignedIn
)`,
			generated: `func AllAuthStates() []AuthState {
    return []AuthState{AuthSignedOut, AuthChecking, AuthSignedIn}
}

func (s AuthState) String() string {
    switch s {
    case AuthSignedOut: return "AuthSignedOut"
    case AuthChecking:  return "AuthChecking"
    case AuthSignedIn:  return "AuthSignedIn"
    default:            return fmt.Sprintf("AuthState(%d)", s)
    }
}

func MatchAuthState[R any](s AuthState, c AuthStateCases[R]) R { ... }`,
		},
		{
			tab:       "actions",
			directive: "//mygostack:actions",
			summary:   "Generates typed action.ID constants, required Handlers structs, and compile-time chord conflict checks for both Cmd and Ctrl.",
			input: `//mygostack:actions
type Editor struct {
    Save   struct{} ` + "`action:\"save\" label:\"Save\" shortcut:\"Mod+S\" scope:\"editor\"`" + `
    Palette struct{} ` + "`action:\"palette\" label:\"Command Palette\" shortcut:\"Mod+K\"`" + `
}`,
			generated: `const (
    EditorSaveID    action.ID = "save"
    EditorPaletteID action.ID = "palette"
)

type EditorHandlers struct {
    Save    func(action.ExecContext)
    Palette func(action.ExecContext)
}

func BindEditor(reg *action.Registry, h EditorHandlers) (func(), error) {
    cleanup := reg.RegisterAll(
        action.Spec{ID: EditorSaveID, Label: "Save", Scopes: []action.Scope{"editor"},
            Shortcuts: []action.Chord{action.MustChord("Mod+S")}, Run: h.Save},
        action.Spec{ID: EditorPaletteID, Label: "Command Palette",
            Shortcuts: []action.Chord{action.MustChord("Mod+K")}, Run: h.Palette},
    )
    return cleanup, nil
}`,
		},
	}

	selectedTab := ui.NewSignal(0)

	pageScrollFrame("Codegen reference", func() {
		kit.PageHeaderWith("Optional Codegen", kit.PageHeaderOptions{
			Breadcrumb:    []string{"MyGo Stack", "cmd/mygostackgen"},
			BreadcrumbFor: "Codegen breadcrumb",
			OnBreadcrumb: func(idx int) {
				if idx == 0 {
					rc.Nav.Push(homeRoute.Target())
				}
			},
			Description: "100% optional compile-time Go code generation for tool schemas, db, table, fsm, actions, form, route, and search. Zero runtime overhead.",
			Override: kit.Override{
				Trailing: func() {
					kit.BadgeWith("Zero Runtime Import", kit.BadgeOptions{Tone: kit.BadgeSuccess, Pill: true})
				},
			},
		})

		surfaceCard("Install & Run", "Register mygostackgen as a Go 1.27 tool and run go generate ./...", nil, func() {
			kit.Snippet("go get -tool github.com/Cyenoch/mygostack/cmd/mygostackgen", kit.SnippetOptions{
				Prefix:      "$",
				Label:       "Register codegen tool",
				NotifyToast: true,
			})
			kit.Snippet("go generate ./...", kit.SnippetOptions{
				Prefix:      "$",
				Label:       "Run go generate",
				NotifyToast: true,
			})
		})

		choices := make([]kit.Choice, len(directives))
		for i, d := range directives {
			choices[i] = kit.Choice{Label: d.directive}
		}

		ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(12), s.MinWidth(0)).Children(func() {
			kit.Tabs(selectedTab, kit.Choices{
				Label: "Codegen directives",
				Items: choices,
				Style: []s.Attr{s.Wrap(true), s.MaxWidth(s.Fill)},
			})

			for i, d := range directives {
				idx := i
				spec := d
				ui.Show(func() bool { return selectedTab.Get() == idx }, func() {
					surfaceCard(spec.directive, spec.summary, nil, func() {
						ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(12), s.MinWidth(0)).Children(func() {
							ui.Text("Input Annotated Type").BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
								Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
							kit.CodeBlock(spec.input, kit.CodeBlockOptions{
								Filename:    "models.go",
								Language:    "go",
								LineNumbers: true,
								NotifyToast: true,
							})

							ui.Text("Generated Zero-Reflection Output").BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
								Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
							kit.CodeBlock(spec.generated, kit.CodeBlockOptions{
								Filename:    "models_mygostack_gen.go",
								Language:    "go",
								LineNumbers: true,
								NotifyToast: true,
							})
						})
					})
				})
			}
		})
	})
}

func renderNotFoundPage(state *SiteState, path string) {
	pageScrollFrame("Not Found", func() {
		surfaceCard("Page not found", "No MyGo Stack package or guide matched "+path, nil, func() {
			kit.Button("Return to Overview", kit.ButtonOptions{Variant: kit.Primary}).
				OnClick(func() {
					state.nav.Push(homeRoute.Target())
				})
		})
	})
}
