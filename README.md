<div align="center">
  <h1>MyGo Stack</h1>

  <p><strong>Headless, zero-reflection application primitives for Go &amp; MyGo — from async queries and forms to 10k-row tables and command palettes.</strong></p>

  <p>
    <a href="https://cyenoch.github.io/mygostack/">Live Playground</a>
    ·
    <a href="https://cyenoch.github.io/mygostack/#/getting-started">Getting Started</a>
    ·
    <a href="https://cyenoch.github.io/mygostack/#/codegen">Codegen</a>
    ·
    <a href="https://cyenoch.github.io/mygoui/">MyGo UI</a>
    ·
    <a href="https://github.com/egoist/mygo">MyGo</a>
  </p>

  <p>
    <img alt="Go 1.27.3+" src="https://img.shields.io/badge/Go-1.27.3%2B-00ADD8?logo=go&amp;logoColor=white" />
    <a href="https://github.com/Cyenoch/mygostack/tags"><img alt="Release" src="https://img.shields.io/github/v/tag/Cyenoch/mygostack?sort=semver&amp;label=release&amp;color=5FA8D3" /></a>
    <a href="https://cyenoch.github.io/mygostack/"><img alt="Live Playground" src="https://img.shields.io/badge/Live_Playground-cyenoch.github.io%2Fmygostack-10B981" /></a>
    <a href="https://github.com/Cyenoch/mygostack/actions/workflows/pages.yml"><img alt="Pages Deploy" src="https://github.com/Cyenoch/mygostack/actions/workflows/pages.yml/badge.svg" /></a>
    <a href="https://pkg.go.dev/github.com/Cyenoch/mygostack"><img alt="Go Reference" src="https://pkg.go.dev/badge/github.com/Cyenoch/mygostack.svg" /></a>
  </p>
</div>

<p align="center">
  <a href="https://cyenoch.github.io/mygostack/">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="./docs/assets/preview-dark.png" />
      <source media="(prefers-color-scheme: light)" srcset="./docs/assets/preview-light.png" />
      <img alt="MyGo Stack interactive documentation and 12 live playgrounds in Light and Dark themes" src="./docs/assets/preview-light.png" width="100%" />
    </picture>
  </a>
</p>

---

## Install

```sh
go get github.com/Cyenoch/mygostack@v0.5.0
```

Requires Go `1.27.3+` and [`github.com/egoist/mygo`](https://github.com/egoist/mygo) (`v1.0.0-beta.13+`).

## Architecture & Ecosystem

- **Zero Reflection** — Zero `reflect` or `regexp` imports across all 12 packages; pointer lenses and Go generics keep code static and AOT/WASM-friendly.
- **Zero Cross-Package Imports** — All 12 top-level packages depend only on `egoist/mygo` and the Go standard library; adopt a single package or the full stack.
- **Zero-Alloc Hot Paths** — `0 B/op` steady-state execution across `ai`, `fuzzy`, `selection`, `fsm`, `form`, `action`, `pace`, and `db` lookups/publishes.
- **Works Anywhere** — Build headless logic directly on native `MyGo` or pair seamlessly with [`MyGo UI`](https://cyenoch.github.io/mygoui/) for desktop and `js/wasm`.

| Layer | Project | Role |
| :---: | :--- | :--- |
| `1` | **[MyGo](https://github.com/egoist/mygo)** | Reactive UI runtime, signals & GPU renderer |
| `2` | **MyGo Stack** *(this repo)* | Headless app logic, data, routing & state primitives |
| `3` | **[MyGo UI](https://cyenoch.github.io/mygoui/)** | Styled components, Oklab tokens, blocks & layouts |
| `4` | **[MyGo Icons](https://github.com/Cyenoch/mygoicons)** | Typed Lucide SVG icon catalog |

## Packages

| Layer | Package | Import Path | Capabilities (`v0.5.0`) |
| :--- | :--- | :--- | :--- |
| **Core Triad** | **[`router`](https://cyenoch.github.io/mygostack/#/packages/router)** | `github.com/Cyenoch/mygostack/router` | Pointer-projected `Path[P]` / `Search[S]`, `StrCSV` & `PreserveOrder`, `NavPhase` guards, `KeepAlive` hooks, `Link` preload |
| **Core Triad** | **[`query`](https://cyenoch.github.io/mygostack/#/packages/query)** | `github.com/Cyenoch/mygostack/query` | Shared async cache, singleflight dedupe, `Tag` invalidation, 3-slot `View`, `UseMutation` with `SetDataRollback` |
| **Core Triad** | **[`form`](https://cyenoch.github.io/mygostack/#/packages/form)** | `github.com/Cyenoch/mygostack/form` | Windowless typed form FSM, 7 validators + `All`/`Trimmed` combinators, `Scope.ActiveWhen`, cancelable `UseSubmit`, server `FieldErrors` |
| **Local Data** | **[`db`](https://cyenoch.github.io/mygostack/#/packages/db)** | `github.com/Cyenoch/mygostack/db` | Immutable `Collection[K, T]`, `Hub`/`UseLive`, cross-platform `db/persist` (`OpenApp`), isolated `db/sqltx` SQL bridge |
| **Headless DX** | **[`table`](https://cyenoch.github.io/mygostack/#/packages/table)** | `github.com/Cyenoch/mygostack/table` | Memoized filtering, multi-term `GlobalFilter`, multi-sort, grouping/tree, faceting, `ColumnsVersion`, flex layout |
| **Headless DX** | **[`action`](https://cyenoch.github.io/mygostack/#/packages/action)** | `github.com/Cyenoch/mygostack/action` | Command registry, chord trie, `HeldKeys`/`HeldModifiers`, hold-to-reveal hints, overrides/reset, keycap `Parts()`, multi-step `Recorder`, `TriggerKeyUp`/`RequireReset` |
| **Headless DX** | **[`fuzzy`](https://cyenoch.github.io/mygostack/#/packages/fuzzy)** | `github.com/Cyenoch/mygostack/fuzzy` | Zero-alloc UTF-8 subsequence matcher, cross-field multi-term scoring, `HighlightSpansInto` / `TextRangesInto` |
| **Headless DX** | **[`selection`](https://cyenoch.github.io/mygostack/#/packages/selection)** | `github.com/Cyenoch/mygostack/selection` | Multi-selection, range anchor, 1D/2D keys, `BindFocus`, zero-alloc `SyncItems`, `FocusTakesText()` yield |
| **Headless DX** | **[`fsm`](https://cyenoch.github.io/mygostack/#/packages/fsm)** | `github.com/Cyenoch/mygostack/fsm` | Typed enum FSM, state-scoped `context.Context`, `Machine.Run` workers, `After` timers, `Gen` guards, `Mermaid` |
| **Headless DX** | **[`history`](https://cyenoch.github.io/mygostack/#/packages/history)** | `github.com/Cyenoch/mygostack/history` | Snapshot `Stack[S]` & `Commands` undo/redo, monotonic `DirtySignal`, merge windows, rollback transactions |
| **Headless DX** | **[`pace`](https://cyenoch.github.io/mygostack/#/packages/pace)** | `github.com/Cyenoch/mygostack/pace` | `Debouncer`, `Throttler` (`TriggerNow`), `RateLimiter`, `AsyncQueuer`, `Batcher`, deterministic `ContextClock` |
| **Headless DX** | **[`ai`](https://cyenoch.github.io/mygostack/#/packages/ai)** | `github.com/Cyenoch/mygostack/ai` | 7-state `ChatPhase` FSM, `iter.Seq2`, zero-dep `io.Reader` `ReadSSE`/`ReadNDJSON`, Two-Lane 120fps `CommittedRefs` + `ActiveSlots`, `DefineTool[In, Out]` + human approval, `UseStructured[T]` |
| **Codegen** | **[`cmd/mygostackgen`](https://cyenoch.github.io/mygostack/#/codegen)** | `github.com/Cyenoch/mygostack/cmd/mygostackgen` | Optional `go generate` for forms, routes, search codecs, tables, FSMs, actions, `//mygostack:tool` & `sqlc` repos (zero runtime/WASM cost) |

<p align="center">
  <a href="https://cyenoch.github.io/mygostack/#/packages/table">
    <img alt="MyGo Stack table playground with 100 / 10,000 rows switcher, multi-term filter, and Runtime Inspector" src="./docs/assets/playground-table.png" width="100%" />
  </a>
</p>

## Quick Start

### Native MyGo (`query` + `form`)

```go
package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/Cyenoch/mygostack/form"
	"github.com/Cyenoch/mygostack/query"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type Profile struct {
	Email string
	VAT   string
}

var profileDef = query.Define(query.Spec[string, Profile]{
	Name:      "profile",
	StaleTime: time.Minute,
	Fetch: func(_ context.Context, id string) (Profile, error) {
		return Profile{Email: id + "@acme.dev"}, nil
	},
})

func main() {
	client := query.NewClient()
	defer client.Close()

	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title: "MyGo Stack",
			Content: ui.View(func() {
				res := query.UseKey(client, profileDef, "dev", query.KeepPreviousData())
				res.View(query.Render[Profile]{
					Loading: func() { ui.Text("Loading...") },
					Error:   func(err error, retry func()) { ui.Button("Retry").OnClick(retry) },
					Content: func(data ui.Reader[Profile]) ui.Element {
						return profileForm(data.Get())
					},
				})
			}),
		})
	})
	log.Fatal(mygo.App.Run())
}

func profileForm(initial Profile) ui.Element {
	needsBilling := ui.NewSignal(false)
	f := form.New(form.FormOptions{AutoRebase: true})

	email := form.NewField(f, initial.Email).
		WithName("email").
		WithValidate(form.Trimmed(form.Required("Email required"), form.Email("Invalid email")))

	billing := f.Scope("billing")
	billing.ActiveWhen(needsBilling.Get)
	vat := form.NewField(billing, initial.VAT).
		WithName("vat").
		WithValidate(form.Required("VAT ID required"))

	submit := f.UseSubmit(func() func(context.Context) error {
		payload := Profile{Email: email.Peek(), VAT: vat.Peek()}
		return func(ctx context.Context) error {
			return saveProfile(ctx, payload)
		}
	})

	return ui.Form(func() {
		form.FormField(email, "Email", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
		ui.Checkbox(needsBilling, "Add billing details")
		ui.Show(needsBilling.Get, func() {
			form.FormField(vat, "VAT ID", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
		})
		ui.Button("Save").OnClick(func() {
			go func() {
				if err := submit(context.Background()); errors.Is(err, form.ErrSubmitting) {
					return
				}
			}()
		})
	})
}

func saveProfile(_ context.Context, _ Profile) error { return nil }
```

### With MyGo UI (`form` + `table` + `action`)

Pair any `MyGo Stack` primitive with [`MyGo UI`](https://cyenoch.github.io/mygoui/) controls (`kit.BoundField`, `kit.ConfirmMorph`, `stacktable.DataTable`, `kit.ActionPalette`):

```go
package example

import (
	"context"

	"github.com/Cyenoch/mygostack/action"
	"github.com/Cyenoch/mygostack/form"
	"github.com/Cyenoch/mygostack/table"
	kit "github.com/Cyenoch/mygoui"
	"github.com/Cyenoch/mygoui/stacktable"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

type Invoice struct {
	ID      string
	Account string
	Cents   int64
}

func (r Invoice) Key() string { return r.ID }

func WorkspaceView(rows *ui.Signal[[]Invoice], reg *action.Registry, palette *command.State) {
	f := form.New(form.FormOptions{AutoRebase: true})
	account := form.NewField(f, "").WithName("account").
		WithValidate(form.Trimmed(form.Required("Account required")))

	submit := f.UseSubmit(func() func(context.Context) error {
		name := account.Peek()
		return func(_ context.Context) error {
			rows.Set(append(rows.Peek(), Invoice{ID: name, Account: name, Cents: 25000}))
			return nil
		}
	})

	accountCol := table.Ordered("account", func(r Invoice) string { return r.Account })
	amountCol := table.Ordered("amount", func(r Invoice) int64 { return r.Cents })
	grid := table.New(rows.Get, Invoice.Key, []table.Column[Invoice]{
		accountCol.Column(table.Searchable(accountCol)).Header(ui.TableColumn{Title: "Account"}),
		amountCol.Column(table.Sum(amountCol)).Header(ui.TableColumn{Title: "Cents"}),
	}, table.GlobalFilter(), table.Sorting(), table.Pagination(25), table.ColumnLayout())

	kit.Surface(func() {
		kit.BoundField("Account", account, "Validated without reflection", func(sig *ui.Signal[string]) {
			kit.TextInput(sig, kit.InputOptions{Placeholder: "Acme Corp"})
		})
		kit.ConfirmMorph("Add Invoice", submit, kit.ConfirmMorphOptions{
			Prompt:       "Create invoice?",
			ConfirmLabel: "Create",
		})
		ui.DynamicOn(grid.ColumnsVersion().Get, func(_ uint64) {
			stacktable.DataTable(grid, func(row table.Row[Invoice], colID string) {
				if inv, ok := row.Original(); ok && colID == "account" {
					ui.Text(inv.Account)
				}
			}, kit.TableOptions{Label: "Invoices", Style: []s.Attr{s.Width(s.Fill), s.Height(260)}})
		})
		kit.ActionPalette(palette, reg, kit.ActionPaletteOptions{Toggle: "palette.toggle"})
	}, s.Gap(16), s.Padding(20))
}
```

## Package Recipes

<details>
<summary><strong><code>router</code></strong> — Typed routes, CSV search codecs, <code>PreserveOrder</code>, guards &amp; 50ms hover preload</summary>

```go
package example

import (
	"context"
	"strings"

	"github.com/Cyenoch/mygostack/router"
	"github.com/egoist/mygo/ui"
)

type NoteSearch struct {
	Tab  string
	Tags []string
}

func buildRouter(requireAuth router.GuardFunc, prefetch func(context.Context, int)) (*router.Navigator, error) {
	noteSearch := router.Search[NoteSearch]().
		Enum("tab", func(s *NoteSearch) *string { return &s.Tab }, "overview", "comments").
		StringsCSV("tag", func(s *NoteSearch) *[]string { return &s.Tags }, router.CSVOptions{
			Trim: true, Sort: true, Dedupe: true,
		}).
		WithWriterOptions(router.QueryWriterOptions{PreserveOrder: true, SafeChars: ","})

	home := router.Route("home", router.Path[router.NoParams]()).WithKeepAlive(false)
	note := router.RouteWithSearch("note", router.IntPath("/notes/:id"), noteSearch).
		WithTransition(ui.PageSlide)

	tree, err := router.NewTree(
		router.GuardGroup(requireAuth,
			router.Node(home, func(rc *router.Context[router.NoParams, router.NoSearch]) {
				router.Link(rc.Nav, "Open Note #42", note.To(42, router.WithSearch(NoteSearch{
					Tab: "comments", Tags: []string{"go", "ui"},
				})), router.PreloadIntent())
			}),
			router.Node(note, func(rc *router.Context[int, NoteSearch]) {
				tags := rc.Select(func(s NoteSearch) string { return strings.Join(s.Tags, ", ") })
				rc.OnActivated(func() { /* refresh when returning from KeepAlive */ })
				ui.Text(tags.Get)
			}).WithPreload(func(ctx context.Context, id int, _ NoteSearch) {
				prefetch(ctx, id)
			}),
		),
	)
	if err != nil {
		return nil, err
	}
	return router.NewNavigator(tree,
		router.WithTransition(ui.PageFade),
		router.WithSystemStack(true),
		router.WithMaxKeepAlive(5),
	), nil
}
```

**Pure-userland boundaries (`mygo@v1.0.0-beta.13`):**
- `Navigator` and `router.Link` enforce guards and blockers; direct `ui.Router.Push`/`Back`, native `ui.Link`, `ui.BackButton`, `Cmd+[`/`Alt+Left`, browser `popstate`, and OS `SystemStack` gestures bypass `Navigator`.
- Per-page search snapshots update only while active; active tracking keys on `(routeID, canonical escaped prefix)`, and `WithMaxKeepAlive` clamps to `0..10`.

</details>

<details>
<summary><strong><code>db</code>, <code>db/persist</code> &amp; <code>db/sqltx</code></strong> — Reactive collections, <code>Persist</code> stores &amp; SQL commit bridge</summary>

```go
package example

import (
	"context"
	"database/sql"
	"time"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/persist"
	"github.com/Cyenoch/mygostack/db/sqltx"
	"github.com/egoist/mygo/ui"
)

type Todo struct {
	ID    int64
	Title string
}

func setupData(ctx context.Context, sqlDB *sql.DB, selectedID *ui.Signal[int64], active ui.Reader[bool]) error {
	store, err := persist.OpenApp("myapp", persist.WithStoreName("prefs"))
	if err != nil {
		store = persist.OpenMemory()
	}
	theme := db.Persist(store, "theme", "light", db.Debounce(200*time.Millisecond))
	status := db.UseStatus(store, "theme")
	_ = status.Get().State

	todos := db.NewCollection(func(t Todo) int64 { return t.ID })
	todos.Upsert(Todo{ID: 1, Title: "Write docs"})

	live := db.UseLive(todos.Hub(), selectedID.Get, todos.Table().Row,
		func(_ context.Context, id int64) (Todo, error) {
			t, _ := todos.Get(id)
			return t, nil
		},
		db.LiveOptions{Active: active},
	)
	ui.Text(func() string { return live.Get().Value.Title + " · " + theme.Get() })

	return sqltx.Tx(ctx, sqlDB, todos.Hub(), func(tx *sql.Tx, changes *db.Changes) error {
		if _, err := tx.ExecContext(ctx, "UPDATE todos SET title=? WHERE id=?", "Updated", 1); err != nil {
			return err
		}
		changes.Touch(todos.Table().Row(1))
		return nil
	})
}
```

Neither `db` nor `db/persist` imports `database/sql` or SQLite drivers, keeping root `go.mod` and `js/wasm` builds completely clean.

</details>

<details>
<summary><strong><code>table</code></strong> — Memoized 10k-row pipeline, multi-term <code>GlobalFilter</code>, grouping &amp; <code>ColumnsVersion</code></summary>

```go
package example

import (
	"fmt"
	"strings"

	"github.com/Cyenoch/mygostack/table"
	"github.com/egoist/mygo/ui"
)

type Record struct {
	ID     string
	Team   string
	Region string
	Cents  int64
}

func (r Record) Key() string { return r.ID }

func renderRecords(records *ui.Signal[[]Record], renderCell func(table.Row[Record], int)) {
	team := table.Ordered("team", func(r Record) string { return r.Team })
	region := table.Ordered("region", func(r Record) string { return r.Region })
	cost := table.Ordered("cost", func(r Record) int64 { return r.Cents })

	grid := table.New(records.Get, Record.Key,
		[]table.Column[Record]{
			team.Column(table.Searchable(team), table.GroupKey(team, strings.ToUpper), table.Count(team)).
				Header(ui.TableColumn{Title: "Team"}),
			region.Column(table.GroupKey(region, func(v string) string { return v })),
			cost.Column(table.SearchText(cost, func(c int64) string { return fmt.Sprintf("$%d", c/100) }), table.Sum(cost)),
			table.Display[Record]("actions"),
		},
		table.Filtering(), table.GlobalFilter(), table.Sorting(), table.Faceting(),
		table.Grouping(team, region), table.GroupThenSort(),
		table.Pagination(50), table.ColumnLayout(), table.RowSelection(),
	)
	grid.SetWidth(cost, 140)
	grid.SetPin(table.ID("actions"), table.Right)
	grid.SetOrder(team, cost)
	_ = table.Facet(grid, team)

	ui.DynamicOn(grid.ColumnsVersion().Get, func(_ uint64) {
		ui.Table(grid.Rows, table.Row[Record].ID, grid.UIColumns(), renderCell).
			Header(table.Row[Record].IsGroup).
			SelectMany(grid.Selected()).
			Columns(grid.Layout()).
			SortBy(grid.SortBy())
	})
}
```

</details>

<details>
<summary><strong><code>action</code> + <code>fuzzy</code></strong> — Held keys, hints, overrides, keycap <code>Parts()</code>, multi-step <code>Recorder</code>, <code>TriggerKeyUp</code> &amp; <code>0 B/op</code> highlights</summary>

```go
package example

import (
	"encoding/json"
	"time"

	"github.com/Cyenoch/mygostack/action"
	"github.com/Cyenoch/mygostack/fuzzy"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

func setupCommands(filterText *ui.Signal[string], paletteState *command.State, label string, persistedJSON []byte, onSave, onInbox, onPanStart, onPanEnd, onToggle func(action.ExecContext)) {
	r := action.NewRegistry(action.RegistryOptions{
		HintMode:            action.HintMatching,
		HintDelay:           250 * time.Millisecond,
		WithoutRootObserver: true,
	})
	r.RegisterAll(
		action.Spec{ID: "save", Label: "Save", Category: "File", RequireReset: true, Shortcuts: []action.Chord{action.MustChord("Mod+S")}, Run: onSave},
		action.Spec{ID: "goto.inbox", Label: "Go to Inbox", Category: "Navigate", Shortcuts: []action.Chord{action.MustChord("g i")}, Run: onInbox},
		action.Spec{ID: "pan.start", Label: "Pan Start", Trigger: action.TriggerKeyDown, RequireReset: true, Shortcuts: []action.Chord{action.Single(0, ui.KeySpace)}, Run: onPanStart},
		action.Spec{ID: "pan.end", Label: "Pan End", Trigger: action.TriggerKeyUp, Shortcuts: []action.Chord{action.Single(0, ui.KeySpace)}, Run: onPanEnd},
		action.Spec{ID: "palette.toggle", Label: "Command Palette", Category: "View", Shortcuts: []action.Chord{action.MustChord("Mod+K")}, Run: onToggle},
	)
	var overrides map[action.ID][]action.Chord
	if len(persistedJSON) > 0 && json.Unmarshal(persistedJSON, &overrides) == nil {
		_ = r.ApplyOverrides(overrides)
	}
	for _, c := range r.Conflicts() {
		_ = c
	}

	ui.Current().Root().ObserveInput(r.HandleInputEvent)
	action.Mount(r)
	action.UseScope(r, "workspace")

	rec := action.UseRecorder(r, action.RecorderOptions{MaxSteps: 2, AutoCommit: true, AllowUnbind: true})
	_ = r.IsKeyHeld(ui.KeySpace).Get()
	_ = r.HeldModifiers().Get()
	_ = r.HeldKeys().Get()
	_ = r.HintVisible("save").Get()
	_ = r.Binding("save").Get().ShowHint
	if chords := r.Shortcuts("save"); len(chords) > 0 {
		_ = chords[0].Parts()
	}
	ui.Button("Rebind Inbox").OnClick(func() { rec.Start("goto.inbox") })
	ui.Button("Reset Save").OnClick(func() { r.ResetShortcuts("save") })
	_, _ = json.Marshal(r.Overrides())

	matcher := fuzzy.NewMatcher()
	hl := style.Of(style.FontWeight(style.Semibold), style.TextColor(style.Palette.Accent))
	var spanBuf []ui.Span

	ui.Overlay(func() {
		field := ui.TextInput(filterText)
		action.UseOverlayInput(r, field, action.OverlayInputOptions{Toggle: "palette.toggle"})
		command.Palette(paletteState, r.CommandItems(), r.PaletteChoose())
		ui.Spans(func() []ui.Span {
			pat := fuzzy.Compile(filterText.Get(), fuzzy.WithMultiTerm(true), fuzzy.WithCrossFieldTerms(true))
			if _, ranges, ok := matcher.Match(pat, label); ok {
				spanBuf = fuzzy.SpansInto(spanBuf, label, ranges, hl)
				return spanBuf
			}
			spanBuf = fuzzy.HighlightSpansInto(spanBuf, label, pat, hl)
			return spanBuf
		})
	})
}
```

</details>

<details>
<summary><strong><code>selection</code> + <code>fsm</code></strong> — 0-based keys via <code>BindFocus(-1)</code>, <code>SyncItems</code> &amp; state-scoped <code>Machine.Run</code></summary>

```go
package example

import (
	"context"
	"time"

	"github.com/Cyenoch/mygostack/fsm"
	"github.com/Cyenoch/mygostack/selection"
	"github.com/egoist/mygo/ui"
)

type Item struct {
	ID       int
	Name     string
	Disabled bool
}

type loadState uint8
type loadEvent uint8

const (
	stIdle loadState = iota
	stLoading
	stReady
	stFailed
	stTimedOut
)

const (
	evFetch loadEvent = iota
	evDone
	evFail
	evTimeout
)

func listWithLoader(items *ui.Signal[[]Item], fetch func(context.Context) error) {
	sel := selection.New[int](selection.Options{
		Mode:        selection.Multiple,
		FocusRepair: selection.RepairNearest,
	})
	selection.SyncItems(sel, items.Get(), func(it Item) int { return it.ID }, func(it Item) bool { return it.Disabled })

	b := fsm.New[loadState, loadEvent](stIdle)
	b.State(stIdle).On(evFetch, stLoading)
	b.State(stLoading).
		OnEnter(func(_ context.Context, tr fsm.Transition[loadState, loadEvent]) {
			tr.Run(func(ctx context.Context) loadEvent {
				if err := fetch(ctx); err != nil {
					return evFail
				}
				return evDone
			})
		}).
		After(5*time.Second, evTimeout).
		On(evDone, stReady).
		On(evFail, stFailed).
		On(evTimeout, stTimedOut)
	b.State(stReady)
	b.State(stFailed)
	b.State(stTimedOut)

	m := fsm.UseMachine(b.MustBuild())
	ui.Column().OnKey(sel.OnKey(func(int) {})).Children(func() {
		ui.Button("Load").Disabled(func() bool { return !m.Can(evFetch) }).
			OnClick(func() { _ = m.Send(evFetch) })
		ui.List(items, func(it Item) int { return it.ID }, func(it Item, _ ui.ListRow) {
			ui.Text(it.Name)
		}).SelectMany(sel.Set()).Select(sel.BindFocus(-1))
	})
}
```

</details>

<details>
<summary><strong><code>history</code> + <code>pace</code></strong> — Merge-window undo/redo, debounced async queue &amp; <code>Throttler.TriggerNow</code></summary>

```go
package example

import (
	"context"
	"slices"
	"time"

	"github.com/Cyenoch/mygostack/history"
	"github.com/Cyenoch/mygostack/pace"
	"github.com/egoist/mygo/ui"
)

func editorControls(initial string, searchAPI func(context.Context, string) ([]string, error)) {
	h := history.NewStack(initial,
		history.WithLimit(100),
		history.WithMergeWindow(500*time.Millisecond),
		history.WithClock(ui.Current()),
	)
	h.Push("updated", history.WithLabel("Rename"), history.WithMergeKey("title"))

	query := ui.NewSignal("")
	debounced := pace.UseDebouncedValue(query, 150*time.Millisecond)
	results := ui.NewSignalFunc([]string(nil), slices.Equal)
	searchQ := pace.UseAsyncQueuer(searchAPI, pace.AsyncQueueOptions[[]string]{
		Stale:     pace.CancelOlderInFlight,
		OnSuccess: results.Set,
	})
	ui.Watch(debounced.Get, func(q, _ string) { searchQ.Enqueue(q) })

	throttler := pace.NewThrottler(func(v string) { searchQ.Enqueue(v) }, pace.ThrottleOptions{Interval: time.Second})
	ui.Button("Undo").Disabled(func() bool { return !h.CanUndo() }).OnClick(func() { h.Undo() })
	ui.Button("Search Now").OnClick(func() { throttler.TriggerNow(query.Peek()) })
	ui.Show(h.DirtySignal().Get, func() { ui.Text("* Unsaved") })
}
```

</details>

<details>
<summary><strong><code>ai</code></strong> — 7-state <code>ChatPhase</code> FSM, zero-dep <code>ReadSSE</code>/<code>ReadNDJSON</code>, Two-Lane 120fps streaming, <code>DefineTool</code> approvals, <code>UseStructured</code> &amp; <code>//mygostack:tool</code></summary>

```go
package example

import (
	"context"
	"io"
	"iter"

	"github.com/Cyenoch/mygostack/ai"
	"github.com/egoist/mygo/ui"
)

//go:generate go tool mygostackgen

// QueryLogs searches recent service logs by cluster.
//mygostack:tool name=query_logs
type QueryLogs struct {
	Cluster string `json:"cluster" tool:"enum=prod-us|prod-eu|canary"`
	Limit   int    `json:"limit,omitempty" tool:"desc=Maximum rows"`
}

type IncidentReport struct {
	Summary string `json:"summary"`
}

func chatPanel(openStream func(context.Context, ai.Request) io.Reader, runQuery func(context.Context, QueryLogs) (string, error)) {
	logsTool := ai.DefineTool(ai.ToolSpec[QueryLogs, string]{
		Approval: ai.RequireApproval, // schema & name auto-discovered from //mygostack:tool
		Execute:  runQuery,
	})

	chat := ai.UseChat(ai.TransportFunc(func(ctx context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		return ai.DecodeSSEEvents(ai.ReadSSE(ctx, openStream(ctx, req)))
	}), ai.SessionOptions{
		Model: "hydrogen-4",
		Tools: []ai.Tool{logsTool},
	})
	report := ai.UseStructured[IncidentReport](chat)

	// Committed lane: 0 updates while tokens stream
	ui.For(chat.CommittedRefs().Get, ai.MessageRef.Key, func(ref ai.MessageRef) {
		if msg, ok := chat.Message(ref.ID); ok {
			ui.Text(msg.Text())
		}
	})
	// Active lane: frame-coalesced 120fps leaf updates
	ui.Show(chat.HasActive, func() {
		ui.For(chat.ActiveSlots().Get, ai.PartSlot.Key, func(slot ai.PartSlot) {
			switch slot.Kind {
			case ai.PartText:
				ui.Text(chat.SlotText(slot.Index).Get)
			case ai.PartToolCall:
				tool := chat.SlotTool(slot.Index)
				ui.Text(func() string { return tool.Get().ToolName })
			}
		})
	})
	ui.For(chat.PendingApprovals().Get, func(a ai.ApprovalRequest) string { return a.CallID }, func(a ai.ApprovalRequest) {
		ui.Button("Approve " + a.ToolName).OnClick(func() { _ = chat.ApproveTool(a.CallID) })
		ui.Button("Deny").OnClick(func() { _ = chat.DenyTool(a.CallID, "Rejected") })
	})
	ui.Show(func() bool { return report.Get().Phase == ai.StructuredReady }, func() {
		ui.Text(func() string { return report.Get().Value.Summary })
	})
}
```

</details>

<details>
<summary><strong><code>cmd/mygostackgen</code></strong> — Optional zero-runtime-cost codegen for forms, routes, search, tables, FSMs, actions, AI tools &amp; <code>sqlc</code></summary>

Register the generator as a Go tool once per module:

```sh
go get -tool github.com/Cyenoch/mygostack/cmd/mygostackgen
```

Add `//go:generate go tool mygostackgen` in your package and annotate types (`//mygostack:form`, `//mygostack:route`, `//mygostack:search`, `//mygostack:table`, `//mygostack:fsm`, `//mygostack:actions`, `//mygostack:tool`, `//mygostack:db`):

```go
package store

import (
	"context"
	"database/sql"
)

type Queries struct{}

func (q *Queries) WithTx(_ *sql.Tx) *Queries { return q }

type Todo struct{ ID int64 }
type RenameTodoParams struct{ ID int64 }

//go:generate go tool mygostackgen

//mygostack:db
type Store struct {
	Queries    *Queries
	Todos      int64 `db:"table=todos"`
	GetTodo    func(context.Context, int64) (Todo, error)            `db:"read,row=todos"`
	ListTodos  func(context.Context) ([]Todo, error)                 `db:"read,table=todos"`
	RenameTodo func(context.Context, RenameTodoParams) (int64, error) `db:"write,row=todos,key=ID"`
	ClearTodos func(context.Context) error                           `db:"write,table=todos"`
	Reset      func(context.Context) error                           `db:"write,all"`
}
```

</details>

## Verified Performance

Measured on `darwin/arm64` (**Apple M5 Pro**, Go `1.27.5`) across the `v0.3.0` core and `v0.5.0` `ai` benchmark suites:

| Package | Benchmark | Time / op | Bytes / op | Allocs / op |
| :--- | :--- | ---: | ---: | ---: |
| `fuzzy` | `BenchmarkSearchInto10k` | 359,486 ns/op | 0 B/op | **0 allocs/op** |
| `fuzzy` | `BenchmarkSpansInto` | 23.88 ns/op | 0 B/op | **0 allocs/op** |
| `selection` | `BenchmarkSync10kSteady` | 7,509 ns/op | 0 B/op | **0 allocs/op** |
| `selection` | `BenchmarkSyncItems10k` | 122,092 ns/op | 0 B/op | **0 allocs/op** |
| `table` | `BenchmarkTable/10000/Filter` | 60,453 ns/op | 82,888 B/op | 4 allocs/op |
| `table` | `BenchmarkTable/10000/Page` | 178.5 ns/op | 896 B/op | 1 allocs/op |
| `table` | `BenchmarkTable/10000/Select` | 37.07 ns/op | 0 B/op | **0 allocs/op** |
| `action` | `BenchmarkTrieDispatch` | 18.10 ns/op | 0 B/op | **0 allocs/op** |
| `fsm` | `BenchmarkSendNormalTransition` | 75.35 ns/op | 0 B/op | **0 allocs/op** |
| `form` | `BenchmarkFormFieldSetAndValidate` | 18.20 ns/op | 0 B/op | **0 allocs/op** |
| `history` | `BenchmarkStackPush` | 25.04 ns/op | 0 B/op | **0 allocs/op** |
| `pace` | `BenchmarkThrottlerTrigger` | 6.152 ns/op | 0 B/op | **0 allocs/op** |
| `query` | `BenchmarkQueryEnsureHot` | 37.49 ns/op | 0 B/op | **0 allocs/op** |
| `db` | `BenchmarkCollection/Get10k` | 5.638 ns/op | 0 B/op | **0 allocs/op** |
| `db` | `BenchmarkPublishRow` | 122.5 ns/op | 0 B/op | **0 allocs/op** |
| `router` | `BenchmarkSearchDecode` | 52.85 ns/op | 96 B/op | 2 allocs/op |
| `ai` | `BenchmarkIngestDeltaWarm` | 5.240 ns/op | 0 B/op | **0 allocs/op** |
| `ai` | `BenchmarkStatusAndSlotHotRead` | 1.550 ns/op | 0 B/op | **0 allocs/op** |
| `ai` | `BenchmarkStream1kTokensHeadless` | 16,051 ns/op | 4,928 B/op | 12 allocs/op |

<details>
<summary>Verification &amp; WASM hygiene commands</summary>

```sh
go test -count=1 -race ./...
go vet ./...
GOOS=js GOARCH=wasm CGO_ENABLED=0 go build ./router ./query ./form ./db ./db/persist ./pace ./table ./action ./history ./fsm ./selection ./fuzzy ./ai
GOOS=js GOARCH=wasm CGO_ENABLED=0 go list -deps ./router ./query ./form ./db ./db/persist ./pace ./table ./action ./history ./fsm ./selection ./fuzzy ./ai
go test -run='^$' -bench=. -benchmem ./router ./query ./form ./db ./pace ./table ./action ./history ./fsm ./selection ./fuzzy ./ai
```

`GOOS=js GOARCH=wasm CGO_ENABLED=0 go list -deps` across all 12 packages plus `db/persist` contains zero `modernc`, `ncruces`, `sqlc`, `database/sql`, `cmd/mygostackgen`, `go/ast`, `net/http`, or `regexp`.

</details>

## Interactive Site & Examples

Run the standalone documentation site and all 12 live playgrounds locally:

```sh
cd site && go run ./cmd/site
```

Explore end-to-end example applications:

- **[Notes CRUD (`examples/notes`)](examples/notes)** — Side-by-side [`manual`](examples/notes/manual) and [`generated`](examples/notes/generated) (`//go:generate go tool mygostackgen`) apps exercising `router`, `query`, and `form` against a shared [`notesapi`](examples/notes/notesapi) store.
- **[Desktop SQLite + `sqltx` (`examples/db-sqlite`)](examples/db-sqlite)** — Standalone Go module pairing WAL SQLite (`modernc.org/sqlite`) with `db/sqltx.Tx` and `db.UseLive` without polluting root `go.mod`:

```sh
cd examples/db-sqlite && go test ./...
```
