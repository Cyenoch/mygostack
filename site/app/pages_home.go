package app

import (
	"fmt"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/router"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderHomePage(state *SiteState, rc *router.Context[router.NoParams, router.NoSearch]) {
	tokens := kit.CurrentTokens()

	pageScrollFrame("MyGo Stack overview", func() {
		// Hero section
		kit.Surface(func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				kit.BadgeWith("v0.3.0", kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true})
				kit.BadgeWith("Zero Reflection", kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
				kit.BadgeWith("Zero Cross-Imports", kit.BadgeOptions{Tone: kit.BadgeSuccess, Dot: true, Pill: true})
			})

			ui.Text("Headless Application Primitives for Go & MyGo").
				BaseStyle(s.FontSize(28), s.FontWeight(kit.TypeScale.HeadingWeight), s.LetterSpacing(-0.6), s.LineHeight(1.18)).
				Style(s.When(isPhone, s.FontSize(22))).
				Style(s.TextColor(func() s.Color { return tokens().Foreground })).
				Role(ui.RoleHeading).Level(1)

			ui.Text("Zero reflection, zero cross-package dependencies, and 0-alloc hot paths. Works natively with egoist/mygo or paired with MyGo UI.").
				BaseStyle(s.FontSize(kit.TypeScale.Base), s.LineHeight(1.5)).
				Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))

			kit.Snippet("go get github.com/Cyenoch/mygostack@v0.3.0", kit.SnippetOptions{
				Prefix:      "$",
				Label:       "Install MyGo Stack",
				NotifyToast: true,
			})

			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
				kit.Button("Getting Started", kit.ButtonOptions{
					Variant: kit.Primary,
					Override: kit.Override{
						Trailing: func() {
							ui.Icon(lucide.ArrowRight()).BaseStyle(s.Size(14), s.NoShrink(true)).AccessHidden(true)
						},
					},
				}).OnClick(func() {
					rc.Nav.Push(gettingStartedRoute.Target())
				})

				kit.Button("Open Query Inspector", kit.ButtonOptions{
					Variant: kit.Secondary,
					Override: kit.Override{
						Leading: func() {
							ui.Icon(lucide.Play()).BaseStyle(s.Size(14), s.NoShrink(true)).AccessHidden(true)
						},
					},
				}).OnClick(func() {
					rc.Nav.Push(packageRoute.To("query"))
				})

				kit.Button("Codegen Reference", kit.ButtonOptions{Variant: kit.Ghost}).
					OnClick(func() {
						rc.Nav.Push(codegenRoute.Target())
					})
			})
		}, s.Width(s.Fill), s.MinWidth(0), s.Padding(24), s.Gap(14), s.Radius(18), s.When(isPhone, s.Padding(16)))

		// 4-Layer Ecosystem Stack Strip
		ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10), s.MinWidth(0)).Children(func() {
			ui.Text("4-Layer Ecosystem Stack").
				BaseStyle(s.FontSize(16), s.FontWeight(kit.TypeScale.HeadingWeight), s.LetterSpacing(-0.2)).
				Style(s.TextColor(func() s.Color { return tokens().Foreground })).
				Role(ui.RoleHeading).Level(2)

			layers := []struct {
				step, name, desc, url string
				highlight             bool
			}{
				{"1", "MyGo", "Reactive UI runtime & GPU renderer", mygoRepoURL, false},
				{"2", "MyGo Stack", "Headless app logic & state primitives", mygostackRepoURL, true},
				{"3", "MyGo UI", "Styled components, tokens & layouts", mygouiRepoURL, false},
				{"4", "MyGo Icons", "Typed Lucide SVG icon catalog", mygoiconsRepoURL, false},
			}
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(10), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
				for _, l := range layers {
					layer := l
					ui.ButtonBase().Role(ui.RoleLink).Label(layer.name).
						BaseStyle(
							s.Direction(s.Vertical), s.Align(s.Start), s.Justify(s.SpaceBetween),
							s.Grow(1), s.Basis(185), s.MinWidth(160), s.Padding(14), s.Gap(6),
							s.Radius(14), s.BorderWidth(1), s.Cursor(s.CursorPointer),
						).
						Style(s.Dynamic(func() s.Attr {
							t := tokens()
							border := t.Border
							bg := t.Surface
							if layer.highlight {
								border = t.Accent
								bg = t.SurfaceMuted
							}
							return s.Of(s.Background(bg), s.BorderColor(border), s.Hover(s.BorderColor(t.BorderStrong)))
						})).
						OnClick(func() { ui.Current().OpenURL(layer.url) }).
						Children(func() {
							ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill)).Children(func() {
								ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
									kit.BadgeWith(layer.step, kit.BadgeOptions{Tone: kit.BadgeNeutral, Size: kit.Small, Pill: true})
									ui.Text(layer.name).BaseStyle(s.FontSize(14), s.FontWeight(kit.TypeScale.HeadingWeight)).
										Style(s.TextColor(func() s.Color { return tokens().Foreground }))
								})
								ui.Icon(lucide.ArrowUpRight()).BaseStyle(s.Size(13), s.NoShrink(true)).
									Style(s.TextColor(func() s.Color { return tokens().TextMuted })).AccessHidden(true)
							})
							ui.Text(layer.desc).BaseStyle(s.FontSize(kit.TypeScale.XS), s.LineHeight(1.4)).
								Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
						})
				}
			})
		})

		// Interactive 11-Package Architecture Cards grouped by layer
		for _, layer := range []PackageLayer{LayerCoreTriad, LayerLocalData, LayerDX} {
			curLayer := layer
			var pkgs []*PackageEntry
			for _, p := range state.catalog {
				if p.Layer == curLayer {
					pkgs = append(pkgs, p)
				}
			}

			ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(12), s.MinWidth(0)).Children(func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill)).Children(func() {
					ui.Text(string(curLayer)).
						BaseStyle(s.FontSize(18), s.FontWeight(kit.TypeScale.HeadingWeight), s.LetterSpacing(-0.3)).
						Style(s.TextColor(func() s.Color { return tokens().Foreground })).
						Role(ui.RoleHeading).Level(2)
					pkgCountLabel := fmt.Sprintf("%d packages", len(pkgs))
					if len(pkgs) == 1 {
						pkgCountLabel = "1 package"
					}
					ui.Text(pkgCountLabel).
						BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontFeatures("tnum")).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
				})

				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(12), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
					for _, pkg := range pkgs {
						p := pkg
						ui.ButtonBase().Role(ui.RoleButton).Label("Open " + p.Title).
							BaseStyle(
								s.Direction(s.Vertical), s.Align(s.Start), s.Justify(s.SpaceBetween),
								s.Grow(1), s.Basis(260), s.MinWidth(230), s.Padding(16), s.Gap(10),
								s.Radius(14), s.BorderWidth(1), s.Cursor(s.CursorPointer),
							).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								return s.Of(
									s.Background(t.Surface),
									s.BorderColor(t.Border),
									s.Hover(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderStrong)),
								)
							})).
							OnClick(func() {
								rc.Nav.Push(packageRoute.To(p.Slug))
							}).
							Children(func() {
								ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Gap(8)).Children(func() {
									ui.Text(p.Title).BaseStyle(s.FontSize(15), s.FontWeight(kit.TypeScale.HeadingWeight), s.Font("monospace")).
										Style(s.TextColor(func() s.Color { return tokens().Foreground }))
									ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
										kit.BadgeWith("Live", kit.BadgeOptions{Tone: kit.BadgeSuccess, Size: kit.Small, Dot: true, Pill: true})
										ui.Icon(lucide.ArrowRight()).BaseStyle(s.Size(14), s.NoShrink(true)).
											Style(s.TextColor(func() s.Color { return tokens().TextMuted })).AccessHidden(true)
									})
								})
								ui.Text(p.Tagline).BaseStyle(s.FontSize(kit.TypeScale.XS), s.LineHeight(1.45)).
									Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
							})
					}
				})
			})
		}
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
			Description: "Install MyGo Stack v0.3.0 in Go 1.27.3+ and pair headless state primitives with native MyGo or MyGo UI.",
		})

		surfaceCard("1. Prerequisites & Installation", "Single direct runtime dependency: github.com/egoist/mygo v1.0.0-beta.13+", nil, func() {
			ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8)).Children(func() {
					kit.BadgeWith("Go 1.27.3+", kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true})
					kit.BadgeWith("egoist/mygo v1.0.0-beta.13+", kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
					kit.BadgeWith("WASM Clean", kit.BadgeOptions{Tone: kit.BadgeSuccess, Dot: true, Pill: true})
				})
				kit.Snippet("go get github.com/Cyenoch/mygostack@v0.3.0", kit.SnippetOptions{
					Prefix:      "$",
					Label:       "Install mygostack",
					NotifyToast: true,
				})
			})
		})

		surfaceCard("2. Zero-Cross-Dependency Modularity", "Import only the packages your app uses.", nil, func() {
			ui.Text("All 11 top-level packages (router, query, form, db, pace, table, action, history, fsm, selection, fuzzy) have zero imports of one another and zero direct reflect or regexp imports. SQLite bridges live separately in db/sqltx so WASM builds stay minimal.").
				BaseStyle(s.FontSize(kit.TypeScale.SM), s.LineHeight(1.5)).
				Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))

			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(8), s.Wrap(true)).Children(func() {
				for _, slug := range []string{"query", "form", "fsm", "action", "fuzzy"} {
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
			Description: "100% optional compile-time Go code generation for db, table, fsm, actions, form, route, and search. Zero runtime overhead.",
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
