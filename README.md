# MyGo Stack

Headless, zero-reflection application primitives for [MyGo](https://github.com/egoist/mygo) (`v1.0.0-beta.13+`) and Go `1.27.3+`.

`MyGo Stack` (`github.com/Cyenoch/mygostack`) depends directly on `github.com/egoist/mygo` alone—with zero styling opinions, zero direct `reflect` or `regexp` imports, and **zero cross-imports** among all 11 top-level packages.

## Ecosystem Matrix

| Layer | Package | Import Path | Purpose |
| --- | --- | --- | --- |
| **Core App Triad** | `router` | `github.com/Cyenoch/mygostack/router` | Type-safe declarative routing, search codecs, keep-alive hooks, and navigation guards |
| **Core App Triad** | `query` | `github.com/Cyenoch/mygostack/query` | Shared async cache, tag/predicate invalidation, SWR views, and optimistic mutations |
| **Core App Triad** | `form` | `github.com/Cyenoch/mygostack/form` | Windowless typed form state machine, validators, and server `FieldErrors` mapping |
| **Local Data & Persistence** | `db` | `github.com/Cyenoch/mygostack/db` | Reactive local `Collection`, `Hub`/`UseLive` queries, and schema-migrated `Persist` bindings |
| **Local Data & Persistence** | `db/persist` | `github.com/Cyenoch/mygostack/db/persist` | Cross-platform preference stores (`OpenApp`, `OpenFile`, `OpenWebStorage`, `OpenMemory`) |
| **Local Data & Persistence** | `db/sqltx` | `github.com/Cyenoch/mygostack/db/sqltx` | Isolated `database/sql` transaction bridge publishing `db.Changes` after commit |
| **Local Data & Persistence** | `examples/db-sqlite` | `examples/db-sqlite` (standalone module) | Desktop WAL SQLite + `sqlc`-style queries + `db.UseLive` example (isolated `go.mod`) |
| **Headless DX** | `pace` | `github.com/Cyenoch/mygostack/pace` | Deterministic `Debouncer`, `Throttler`, `RateLimiter`, `AsyncQueuer`, and `Batcher` |
| **Headless DX** | `table` | `github.com/Cyenoch/mygostack/table` | Memoized filtering, sorting, grouping/tree, faceting, pagination, and `ui.Table` layout |
| **Headless DX** | `action` | `github.com/Cyenoch/mygostack/action` | Unified command registry, scope stack, dynamic chord trie, menus, and command palette |
| **Headless DX** | `history` | `github.com/Cyenoch/mygostack/history` | Snapshot (`Stack[S]`) and `Commands` undo/redo with savepoints and merge windows |
| **Headless DX** | `fsm` | `github.com/Cyenoch/mygostack/fsm` | Typed enum state machine with state-scoped `context.Context`, `Run` workers, `After`, and `Gen` guards |
| **Headless DX** | `selection` | `github.com/Cyenoch/mygostack/selection` | Multi-selection, range anchor, 1D/2D keys, and list sync bridging `ui.Set` |
| **Headless DX** | `fuzzy` | `github.com/Cyenoch/mygostack/fuzzy` | Zero-alloc UTF-8 subsequence matcher with `HighlightSpans`, `ui.Spans`, and `ui.TextRange` helpers |
| **Optional Codegen** | `cmd/mygostackgen` | `github.com/Cyenoch/mygostack/cmd/mygostackgen` | Typed forms, routes, search codecs, tables, enums, actions and sqlc repositories |

---

## Core App Triad

### `router` (`github.com/Cyenoch/mygostack/router`)

Type-safe, zero-reflection declarative routing layered directly on `ui.Router` and `ui.Route.View`:

- **Single-Pointer-Projection DSL & Single-Param Shorthands**: `Path[P]()` and `Search[S]()` project struct fields via zero-reflection pointer lenses (`.WithParent(proj)` connects child params to ancestor layouts, and `SearchCodec[S].Err()` reports schema validation errors); single-parameter routes can skip struct boilerplate with `StringPath`, `IntPath`, `Int64Path`, and `ParamPath`.
- **Search Normalization, CSV Codecs & Writer Options**: `Search[S]()` supports `StrNorm`, `StrCSV` and `StringsCSV` with `CSVOptions` (`Trim`, `Sort`, `Dedupe`, `Filter`), cross-field `Transform`, `WithWriterOptions(QueryWriterOptions{PreserveOrder, SafeChars})`, and `EncodeQuery`; custom codecs can also use `QueryReader.CSV` and `QueryWriter.CSV`.
- **Strongly-Typed Route Tree**: `NewTree` compiles a `Static > Param > Rest` segment trie with build-time conflict detection from `LayoutNode`, `Index`, `Node`, `GuardGroup`, `WithNotFound`, and `WithParamError`.
- **Node-Level Dependency Binding**: Attach runtime `WithPreload` and `WithGuard` handlers directly on `BoundNode` in `NewTree` without mutating shared route definitions.
- **NoParams Shortcuts & Search Updates**: Use `Target()` and `ToSearch(s)` for `NoParams` routes (or `To(p, WithSearch(s))` with params), `rc.Select(...)` for fine-grained memos, and `rc.UpdateSearch(..., Replace())` to preserve unknown and repeated query keys.
- **Transitions & SystemStack**: Configure defaults via `WithTransition`, `WithAnimation`, and `WithSystemStack`, override per route (`RouteDef.WithTransition` / `WithAnimation`) or per navigation (`WithNavTransition`, `WithNavAnimation`, `Replace`, `ReplaceForward`), and style `rc.UIRoute.Page()` reactively via `rc.TransitionState()`.
- **Keep-Alive Controls & Activity Hooks**: Tune LRU retention with `WithMaxKeepAlive(n)`, opt out per route with `WithKeepAlive(false)`, key remounts with `WithKeepAliveKey`, evict via `EvictKeepAlive` / `ClearKeepAlive`, and observe re-entry/exit via `rc.OnActivated` and `rc.OnDeactivated`.
- **Guards, Leave Prevention & Typed Links**: Explicit `NavPhase` state machine (`NavIdle` / `NavBlocking` / `NavCheckingGuards` / `NavCommitting`), value-based `GuardResult` (`Allow` / `Redirect` / `Deny`), `UseLeaveGuard` / `UseBlocker`, and `Link` with O(1) `ui.NewSelector` active styling and 50ms hover-intent preload.

```go
type OrgParams struct {
	Org string
}

type NoteParams struct {
	OrgParams
	ID int
}

type NoteSearch struct {
	Tab   string
	Query string
	Cats  string
	Tags  []string
}

var (
	noteSearch = router.Search[NoteSearch]().
		Enum("tab", func(s *NoteSearch) *string { return &s.Tab }, "overview", "comments").
		StrNorm("q", func(s *NoteSearch) *string { return &s.Query }, "", strings.TrimSpace).
		StrCSV("cat", func(s *NoteSearch) *string { return &s.Cats }, router.CSVOptions{Trim: true, Sort: true, Dedupe: true}).
		StringsCSV("tag", func(s *NoteSearch) *[]string { return &s.Tags }, router.CSVOptions{Trim: true, Sort: true, Dedupe: true}).
		Transform(func(s NoteSearch) NoteSearch { return s }).
		WithWriterOptions(router.QueryWriterOptions{PreserveOrder: true, SafeChars: ","})

	org = router.Layout("org", router.Path[OrgParams]().Str("org", func(p *OrgParams) *string { return &p.Org }))

	note = org.Child("note", router.Path[NoteParams]().Lit("notes").
		Int("id", func(p *NoteParams) *int { return &p.ID })).
		WithParent(func(p *NoteParams) *OrgParams { return &p.OrgParams }).
		WithSearch(noteSearch).
		WithKeepAliveKey(func(p NoteParams, _ NoteSearch) string { return fmt.Sprint(p.ID) }).
		WithTransition(ui.PageSlide)

	// Single-parameter shorthands avoid struct boilerplate for 1-param routes:
	quickNote  = router.Route("quick-note", router.IntPath("/notes/:id"))
	userRoute  = router.Route("user", router.StringPath("/users/:slug"))
	itemRoute  = router.Route("item", router.Int64Path("/items/{id}/edit"))
	badgeRoute = router.Route("badge", router.ParamPath("/badges/:code", parseBadge, formatBadge))

	home = router.Route("home", router.Path[router.NoParams]()).
		WithKeepAlive(false)

	searchPage = router.RouteWithSearch("search", router.Path[router.NoParams]().Lit("search"), noteSearch)
)

tree, err := router.NewTree(
	router.LayoutNode(org, renderOrg,
		router.Node(note, func(rc *router.Context[NoteParams, NoteSearch]) {
			tab := rc.Select(func(s NoteSearch) string { return s.Tab })
			rc.OnActivated(func() { /* refresh or focus */ })
			blocker := router.UseLeaveGuard(rc, isDirty)
			_ = blocker
			ui.Text(tab.Get)
		}).WithPreload(func(ctx context.Context, p NoteParams, s NoteSearch) {
			queryClient.Prefetch(ctx, noteQuery, p.ID)
		}),
	),
	router.GuardGroup(requireAuth,
		router.Node(home, renderHome),
		router.Node(searchPage, renderSearch),
		router.Node(quickNote, renderQuickNote),
	),
	router.WithNotFound(renderNotFound),
)

nav := router.NewNavigator(tree,
	router.WithTransition(ui.PageFade),
	router.WithSystemStack(true),
	router.WithMaxKeepAlive(5),
)

// Navigation targets, query encoding & overrides:
_ = noteSearch.EncodeQuery(NoteSearch{Tab: "comments", Tags: []string{"ui", "go"}})
_ = home.Target()
_ = quickNote.To(42)
_ = searchPage.ToSearch(NoteSearch{Tab: "comments"})
target := note.To(NoteParams{OrgParams: OrgParams{Org: "acme"}, ID: 42}, router.WithSearch(NoteSearch{Tab: "comments"}))
nav.Push(target, router.WithNavTransition(ui.PageMatch), router.WithNavAnimation(customAnim))
```

#### Pure-Userland Boundaries (`mygo@v1.0.0-beta.13`)

Because `ui.Router` does not yet expose an upstream `BeforeNavigate` hook, `Route.Active`, `Route.Location`, `Router.MaxKeepAlive`, or `Route.KeepAlive`, pure-userland routing has four explicit boundaries:

- `Navigator` and `router.Link` evaluate guards and blockers before committing. Direct calls to `ui.Router.Push`/`Back`, native `ui.Link`, `ui.BackButton`, `Cmd+[`/`Alt+Left` shortcuts, browser `popstate`, Android `SystemStack` back, and iOS `SystemStack` edge-swipe bypass `Navigator` guards.
- Per-page search parsing reads a per-page location snapshot updated only while that page is active, preserving multi-value parameters (`?tag=a&tag=b`) and isolating hidden Keep-Alive pages from both global router signals and active pages' search updates.
- Active page tracking distinguishes pages by `(routeID, canonical escaped prefix)`. If the exact same path is pushed multiple times into history concurrently, pure userland cannot distinguish duplicate `routePage` instances until upstream `Route.Active` lands.
- Keep-Alive retention in userland clamps `WithMaxKeepAlive` to `0..10` (where `0` disables hidden leaf retention) until the next MyGo release exposes `Router.MaxKeepAlive` (`0 = default 10, >0 = nearest N pages in history, <0 = disabled`) and `Route.KeepAlive(bool)`.

---

### `query` (`github.com/Cyenoch/mygostack/query`)

Fine-grained shared async cache, ref-counted singleflight coordinator, and UI-thread mutations:

- **Typed Families, Seeding & 4-Level Invalidation**: `Define[K comparable, V any]` + `NewTag[T]` inverted index supporting `SeedIfAbsent` (cold-cache seeding without clobbering existing data or in-flight fetches), `Invalidate`, `InvalidateFamily`, `InvalidateWhere`, and `InvalidateTag`.
- **Zero-Angle-Bracket Subscription Options & Placeholders**: Fixed-key `UseKey`, reactive `Use`, and gated `UseConditional` accept `Option` values (`KeepPreviousData()`, `WithRefetchInterval`, `WithRefetchOnFocus`, `WithRefetchOnReconnect`, `WithPauseOnMetered`). Configure a family-level fallback via `QueryDef.WithPlaceholder(fn)`, or override per subscription with `query.WithPlaceholder(fn).UseKey(...)` (including `nil`).
- **`View` 3-Slot `ui.DynamicOn`**: Maps the 6-state `Phase` (`PhaseLoading`, `PhasePlaceholder`, `PhaseReady`, `PhaseRefreshing`, `PhaseError`, `PhaseStaleError`) into `Loading`, `Error`, and `Content: func(data ui.Reader[V]) ui.Element` without unmounting live content during SWR refreshes.
- **`UseMutation` Lifecycle & Atomic Rollback**: Owner-scoped mutations with `OnMutate` (using `client.SetDataRollback(def, key, val)` for an idempotent, generation-safe rollback closure), `OnSuccess`, `OnError`, and `OnSettled` executing on the UI thread, `Mutate` / `MutateAsync`, and reactive `Phase`, `Pending`, `IsPending`, `Data`, `Err`, and `Reset`.
- **Keep-Alive Gating, Multi-Window & OS Hooks**: `client.WithActive(rc.Active())` pauses hidden-page polling and refocus storms; `client.AttachApp()` binds `mygo.Network` and `OnMemoryWarning` (deferring via `App.OnReady` if called before `App.Run` and returning an idempotent release function; safe under `ui.Tester` by default); injectable `Clock` (`ManualClock`) drives `GCTime` and `RetryPolicy` deterministically.

```go
var noteTag = query.NewTag[int]("note")

var noteDef = query.Define(query.Spec[int, Note]{
	Name:      "note",
	StaleTime: time.Minute,
	Tags:      func(id int) []query.Tag { return []query.Tag{noteTag.Of(id)} },
	Fetch:     fetchNote,
}).WithPlaceholder(func() Note { return Note{Title: "Loading..."} })

// Inside a route component (rc *router.Context[NoteParams, NoteSearch]):
page := client.WithActive(rc.Active())
noteRes := query.UseKey(page, noteDef, rc.Params.ID, query.KeepPreviousData())

noteRes.View(query.Render[Note]{
	Loading: func() { ui.Text("Loading...") },
	Error:   func(err error, retry func()) { ui.Button("Retry").OnClick(retry) },
	Content: func(data ui.Reader[Note]) ui.Element {
		return ui.Text(func() string { return data.Get().Title })
	},
})

saveNote := query.UseMutation(page, updateNote).
	OnMutate(func(next Note) (func(), error) {
		return client.SetDataRollback(noteDef, next.ID, next), nil
	}).
	OnSuccess(func(_ Note, next Note) { client.InvalidateTag(noteTag.Of(next.ID)) }).
	OnError(func(err error, _ Note) { showError(err) }).
	OnSettled(func(_ Note, _ error, _ Note) { /* cleanup */ })
```

---

### `form` (`github.com/Cyenoch/mygostack/form`)

Pure, windowless, zero-reflection typed form state machine:

- **Windowless Core, Fluent Builder & Reactive Scopes**: `New`, `NewField(f, init).WithName(...).WithValidate(...).WithListenTo(...).WithMatch(other, msg)`, `NewSliceField`, `NewFieldFunc`, `Scope`, and `ArrayField` (`RowScope`) never call `ui.Current()` or mount `ui.Watch` during construction or event handlers. `Scope.ActiveWhen(fn)` reactively controls field participation and cancels in-flight async validation as soon as the scope becomes inactive.
- **View Binding & Embedded Host Cleanup**: `BindField` and `FormField` (passing `*ui.Signal[T]` to your control builder) attach `ui.Watch` inside the component or `ui.For` row `reactive.Owner`; call `f.HostClosed(hostCtx)` when closing a non-window embedded host surface.
- **9 Zero-Reflection Built-In Validators & `WithMatch`**: `Required`, `Trimmed`, `MinLen`, `MaxLen`, `Range`, `Email`, `URL`, `MatchField`, and `All`, built on the open `SyncValidator[T]` (`func(T) string`) contract, plus `Field.WithMatch(other, msg)` (binding synchronous equality and dependency listening in one step), `WithAsyncValidate`, and `AddValidator` (`ErrorSink`).
- **Safe Submission, `UseSubmit` & Server Error Mapping**: `Submit` snapshots at entry while `SubmitWith` prepares the payload on the UI thread after active validation passes; `UseSubmit` binds `SubmitWith` to the current component as a cancelable `func(context.Context) error` action returning `ErrInvalid`, `ErrSubmitting`, context errors, or the submission error (canceling even queued attempts on unmount). `FormOptions.OnSubmitted` and `OnSubmitError` run on the UI thread (skipped on reentry/cancellation); `errors.As` recognizes `FieldErrors` (`map[string]string`) to populate field errors while staying in `FormSubmitFailed`, and `FocusFirstError` scrolls/focuses the first invalid control.

```go
f := form.New(form.FormOptions{
	AutoRebase:    true,
	OnSubmitted:   func() { showToast("Saved") },
	OnSubmitError: func(err error) {
		if errors.Is(err, form.ErrInvalid) {
			return
		}
		showError(err)
	},
})

email := form.NewField(f, "").
	WithName("email").
	WithValidate(form.Trimmed(form.Required("Email required"), form.Email("Invalid email")))

password := form.NewField(f, "").
	WithName("password").
	WithValidate(form.MinLen(8, "At least 8 characters"))

confirm := form.NewField(f, "").
	WithName("confirm").
	WithMatch(password, "Passwords must match")

billing := f.Scope("billing")
billing.ActiveWhen(needsBilling.Get)
vatID := form.NewField(billing, "").WithName("vat_id")

tags := form.NewSliceField(f, []string{"go"}).WithName("tags")

// Inside a MyGo view:
submit := f.UseSubmit(func() func(context.Context) error {
	payload := SignupPayload{
		Email:    email.Peek(),
		Password: password.Peek(),
		VAT:      vatID.Peek(),
		Tags:     slices.Clone(tags.Peek()),
	}
	return func(ctx context.Context) error {
		return api.Signup(ctx, payload) // errors implementing form.FieldErrors auto-map onto fields
	}
})
ui.Form(func() {
	form.FormField(email, "Email", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
	form.FormField(password, "Password", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
	form.FormField(confirm, "Confirm", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
	ui.Button("Sign Up").OnClick(func() {
		go func() {
			if err := submit(context.Background()); errors.Is(err, form.ErrSubmitting) {
				return
			}
		}()
	})
})
```

---

## Local Data & Persistence

### `db` (`github.com/Cyenoch/mygostack/db`, `db/persist`, `db/sqltx`)

Reactive local collections, live queries, SQL transaction invalidation, and cross-platform preferences—with strict **zero-SQLite / zero-WASM-pollution isolation**:

- **Zero SQLite/WASM Pollution Architecture**: Neither `db` nor `db/persist` imports `database/sql`, `modernc.org/sqlite`, `ncruces/go-sqlite3`, or `sqlc`. `db/sqltx` is an isolated `database/sql` bridge (`sqltx.Tx`), and [`examples/db-sqlite`](examples/db-sqlite) lives in its own standalone `go.mod` module so root `go.mod` and `GOOS=js GOARCH=wasm` builds stay completely clean.
- **Reactive `Collection[K, T]`, `UseLive` & `Hub` Key Safety**: Insertion-ordered immutable snapshots with atomic optimistic `Tx` (`Batch[K, T]`, returning `ErrConflict` on concurrent writes), `Hub` / `Table[K]` row- or table-level invalidation (`Table.Row(k)` / `Table.All()`) with zero-reflection per-table key type enforcement across `Subscribe`, `Publish`, `UseLive`, and `sqltx.Tx` pre-commit `BindKeys`, and `UseLive(hub, keyFn, depFn, runFn, db.LiveOptions{Active: ...})` with `Optimistic(apply)` rollback and route-activity pausing.
- **Cross-Platform `Persist[T]` & `UseStatus`**: `Persist` returns a reactive `*ui.Signal[T]` backed by unified `persist.OpenApp(appName, opts...)` (`UserConfigDir/<appName>/preferences` on desktop/mobile and `localStorage` in browsers, customizable with `persist.WithStoreName(name)`), `persist.OpenFile` (atomic temp-file + fsync + file-watch on desktop/mobile; pre-`App.Run` bindings read and write immediately while deferring external watch startup to `App.OnReady` with a startup reload, or pass `persist.WithoutWatch()` for headless use), `persist.OpenWebStorage` (`localStorage` + `storage` events on `js/wasm`), or `persist.OpenMemory` / `persist.NewMemory`, configured with zero-angle-bracket `Debounce` / `Migrate` options or typed `db.Codec(enc, dec).Equal(eq).Persist(...)` chains; `UseStatus(store, key)` exposes a read-only `ui.Reader[Status]` without starting I/O.

```go
// 1. In-memory reactive collection + UseLive query (also works with db/sqltx + SQLite):
todos := db.NewCollection(func(t Todo) int64 { return t.ID })
todos.Upsert(Todo{ID: 1, Title: "Write docs"})

live := db.UseLive(todos.Hub(), selectedID.Get, todos.Table().Row,
	func(_ context.Context, id int64) (Todo, error) {
		t, _ := todos.Get(id)
		return t, nil
	},
	db.LiveOptions{Active: active},
)
ui.Text(func() string { return live.Get().Value.Title })

// 2. Persistent preference signal + read-only status (unified OpenApp, or OpenMemory for tests):
store, err := persist.OpenApp("myapp", persist.WithStoreName("prefs"))
if err != nil {
	store = persist.OpenMemory()
}
theme := db.Persist(store, "theme", "light", db.Debounce(200*time.Millisecond))
prefs := db.Codec(encodePrefs, decodePrefs).Equal(equalPrefs).
	Persist(store, "prefs", defaultPrefs, db.Migrate(2, migratePrefs))
themeStatus := db.UseStatus(store, "theme")
_ = themeStatus.Get().State
```

```go
// 3. Optional SQL transaction invalidation bridge (db/sqltx validates key types via BindKeys before commit):
err := sqltx.Tx(ctx, sqlDB, &hub, func(tx *sql.Tx, changes *db.Changes) error {
	if _, err := tx.ExecContext(ctx, "UPDATE todos SET title=? WHERE id=?", title, id); err != nil {
		return err
	}
	changes.Touch(todosTable.Row(id))
	return nil
})
```

---

## High-Frequency Headless DX Packages

### `pace` (`github.com/Cyenoch/mygostack/pace`)

Deterministic, zero-reflection flow control for MyGo reactive UIs and background work:

- **Five Primitives + Reactive Hooks**: `Debouncer[T]`, `Throttler[T]` (including `(*Throttler[T]).TriggerNow(v T)` to discard any pending value, call `fn(v)` synchronously regardless of `Edge`, and start a fresh timer-free cooldown), `RateLimiter` (`TokenBucket` / `SlidingWindow`), `AsyncQueuer[In, Out]` (`FIFO`/`LIFO`, `DropNone`/`DropOldest`/`DropNewest`, `KeepAll`/`CancelOlderInFlight`/`DiscardOlderResults`, `Wait` spacing, `QueueStatus` signal), and `Batcher[T]`, plus owner-scoped `UseDebouncer`, `UseDebouncedValue`, `UseDebouncedValueFunc`, `UseThrottler`, `UseThrottledValue`, `UseAsyncQueuer`, and `UseBatcher`.
- **Deterministic Clock Contract**: Every timer primitive uses `Clock`—`RealClock()`, `NewManualClock(start)`, or `ContextClock(ui.Current())` delegating directly to `ui.Context.Now()` and `ui.Context.After()` so `ui.Tester.Advance` drives timers without wall-clock sleeps.

```go
query := ui.NewSignal("")
debounced := pace.UseDebouncedValue(query, 150*time.Millisecond)

results := ui.NewSignalFunc([]string(nil), slices.Equal)
searchQ := pace.UseAsyncQueuer(
	func(ctx context.Context, q string) ([]string, error) {
		return searchAPI(ctx, q)
	},
	pace.AsyncQueueOptions[[]string]{
		Stale:     pace.CancelOlderInFlight,
		OnSuccess: results.Set,
	},
)
ui.Watch(debounced.Get, func(q, _ string) { searchQ.Enqueue(q) })
```

---

### `table` (`github.com/Cyenoch/mygostack/table`)

Zero-reflection headless row pipeline for `ui.Table` and custom data grids:

- **Orthogonal Column Composition & Typed `ColumnRef`**: Compile each `Field` once with independent `ColumnOption` slots (`field.Column(table.Searchable(field), table.GroupKey(field, encode), agg).Header(...)` or `SearchText` for formatted values); pass any `ColumnRef` (`Field`, `Column`, or `table.ID("actions")`) to `Grouping`, `SetPin`, `SetVisible`, and `SetWidth`, and validate persisted column IDs with `LookupColumn`.
- **Memoized Pipeline**: `Ordered` / `By` typed fields, `Display` columns, `Filtering` / multi-term cross-field `GlobalFilter` (all whitespace-separated terms must match across `Searchable` and `SearchText` columns, even in different columns), `Sorting` / `ParseSortSpecs` / `FormatSortSpecs`, `Faceting` (`Facet`, `FacetedValues`, `MinMax`), `Grouping` (`(*Table[T]).Grouped() bool` reports whether grouping is configured even on an empty table) / `GroupThenSort` / `Tree` / `Expanding`, `Avg`/`Count`/`Min`/`Max`/`Sum` aggregates (standalone `Value(row)` or column-bound for group sorting), `Pagination` / `ManualPagination`, `ColumnLayout`, and `RowSelection`.
- **Native `ui.Table` Wiring & Flex Layout**: `grid.UIColumns()` returns a borrowed read-only mount snapshot without subscribing (no manual `ui.Untrack` needed); `grid.ColumnsVersion()` increments only on visibility, pin, or visible column-order changes (never plain width changes) so `ui.DynamicOn(grid.ColumnsVersion().Get, ...)` remounts cleanly; `grid.SetOrder(...)` updates preferred column order; `grid.VisibleColumns()` tracks live widths/offsets reactively; `Width: 0` shares remaining space across unpinned columns (`SetWidth(col, 0)` requests flex; pinned flex columns fall back to declared/min/60 DIPs), and `RestoreLayout` preserves preferred order while resetting omitted widths.

```go
team := table.Ordered("team", func(r Record) string { return r.Team })
region := table.Ordered("region", func(r Record) string { return r.Region })
cost := table.Ordered("cost", func(r Record) int64 { return r.Cents })
count := table.Count(team)
total := table.Sum(cost)

grid := table.New(records.Get, Record.Key,
	[]table.Column[Record]{
		team.Column(table.Searchable(team), table.GroupKey(team, strings.ToUpper), count).
			Header(ui.TableColumn{Title: "Team"}),
		region.Column(table.GroupKey(region, func(v string) string { return v })),
		cost.Column(table.SearchText(cost, formatCents), total),
		table.Display[Record]("actions"),
	},
	table.Filtering(), table.GlobalFilter(), table.Sorting(), table.Faceting(),
	table.Grouping(team, region), table.GroupThenSort(),
	table.Pagination(50), table.ColumnLayout(), table.RowSelection(),
)
grid.SetWidth(cost, 140)
grid.SetPin(table.ID("actions"), table.Right)
grid.SetOrder(team, cost)
teams := table.Facet(grid, team)

ui.DynamicOn(grid.ColumnsVersion().Get, func(_ uint64) {
	ui.Table(grid.Rows, table.Row[Record].ID, grid.UIColumns(), renderCell).
		Header(table.Row[Record].IsGroup).
		SelectMany(grid.Selected()).
		Columns(grid.Layout()).
		SortBy(grid.SortBy())
})
```

---

### `action` (`github.com/Cyenoch/mygostack/action`)

Unified command registry, dynamic chord dispatcher, scope stack, and multi-surface outputs:

- **Single Definition, Multiple Surfaces**: Register `Spec` once to power `command.Palette` (pass borrowed read-only `r.CommandItems()` directly alongside `r.PaletteChoose()`—treat the `*ui.Memo[[]command.Item]` as read-only and never call `Memo.Set`), native menus (`r.FillMenu`, `r.FillMenuGroups`), toolbar button states (`r.Binding(id)`), `r.Category(id)`, `CheatSheet`, dynamic shortcut rebinding (`SetShortcuts`, `ValidateShortcut`), multi-stroke chords (`MustChord("g i")`) with unified `Clock.AfterFunc` timeouts, and inline parameter prompts (`ParamSpec`, `Prompt`, `SubmitPrompt`, `InvokeWithParam`—reusing a pure application `parseID` helper in both `Validate` and `Run` while re-resolving mutable domain data at execution).
- **On-Demand & Push Conflict Inspection**: Inspect active collisions anytime via `for _, c := range r.Conflicts() { report(c) }` (alongside `OnConflict` callbacks). At runtime, `Registry` checks distinct actions sharing a scope using the current platform's shortcuts; `cmd/mygostackgen` additionally treats global (`""`) as overlapping every scope and checks both `Mod` mappings (Cmd on macOS and Ctrl elsewhere).
- **Component Scopes & Explicit IME Input Wiring (`mygo@v1.0.0-beta.13`)**: `UseScope(r, "editor")` and `UseScopeWhen(r, "selection", hasSelection)` bind scope lifetimes automatically to MyGo components. `action.Mount(r)` uses the window root's single `ObserveInput` slot for IME composition tracking and pointer chord cancellation; when the host owns `Root().ObserveInput`, set `RegistryOptions{WithoutRootObserver: true}` and forward `ev` via `r.HandleInputEvent(ev)`, and inside `ui.Overlay` bind each text field via `action.UseComposition(r, field.Composing)` or `action.UseOverlayInput(r, field, action.OverlayInputOptions{Toggle: "palette.toggle"})` (which also guards Enter, Escape, navigation keys, and `Toggle` shortcuts during IME composition, and invokes non-composing `Toggle` single-key shortcuts—call after any custom `field.OnKey`).

```go
r := action.NewRegistry(action.RegistryOptions{WithoutRootObserver: true})
r.RegisterAll(
	action.Spec{ID: "save", Label: "Save", Category: "File", Shortcuts: []action.Chord{action.MustChord("Mod+S")}, Run: saveDoc},
	action.Spec{ID: "goto.inbox", Label: "Go to Inbox", Category: "Navigate", Shortcuts: []action.Chord{action.MustChord("g i")}, Run: openInbox},
	action.Spec{ID: "palette.toggle", Label: "Command Palette", Category: "View", Shortcuts: []action.Chord{action.MustChord("Mod+K")}, Run: togglePalette},
)
for _, c := range r.Conflicts() {
	report(c)
}

// Root input forwarding + overlay IME & toggle binding in mygo@v1.0.0-beta.13:
ui.Current().Root().ObserveInput(func(ev ui.InputEvent) {
	r.HandleInputEvent(ev)
	handleAppInput(ev)
})
action.Mount(r)
action.UseScope(r, "workspace")

ui.Overlay(func() {
	field := ui.TextInput(filterText)
	action.UseOverlayInput(r, field, action.OverlayInputOptions{Toggle: "palette.toggle"})
	command.Palette(paletteState, r.CommandItems(), r.PaletteChoose())
})
```

---

### `history` (`github.com/Cyenoch/mygostack/history`)

Headless undo/redo with monotonic savepoints, merge-window coalescing, and atomic transactions:

- **Two Complementary Models**: `Stack[S]` for immutable value snapshots (`NewStack` or `Snapshots[S]` via `history.WithClone(cloneDoc).WithEqual(equalDoc).NewStack(doc, ...)`, `Jump`, `Update`, rollback `Transaction`) and `Commands` for forward/inverse operations (`FuncCommand`, `Execute`, `Record`, zero-reflection `MergeableCommand`, composite `Transaction`).
- **Exact Savepoints & Read-Only Signals**: Monotonic revisions keep `IsDirty()` / `DirtySignal()` exact across undo/redo, branch truncation, and `WithLimit` eviction; `CanUndoSignal()`, `CanRedoSignal()`, `DirtySignal()`, and `StateSignal()` return read-only `ui.Reader` interfaces (pass `h.DirtySignal().Get` or `h.IsDirty` to `ui.Show` / `ui.Text`; `Peek()`/`State()` return defensive copies under `WithClone`, while `StateSignal()` reads the stored snapshot directly); `*ui.Context` satisfies `history.Clock` directly via `(*ui.Context).Now()` for deterministic `WithMergeWindow` tests.

```go
h := history.WithClone(cloneDoc).WithEqual(equalDoc).NewStack(initialDoc,
	history.WithLimit(100),
	history.WithMergeWindow(500*time.Millisecond),
	history.WithClock(ui.Current()),
)

h.Push(editedDoc, history.WithLabel("Rename"), history.WithMergeKey("title"))
ui.Button("Undo").Disabled(func() bool { return !h.CanUndo() }).OnClick(func() { h.Undo() })
ui.Show(h.DirtySignal().Get, func() { ui.Text("* Unsaved") })
```

---

### `fsm` (`github.com/Cyenoch/mygostack/fsm`)

Zero-reflection, type-safe enum finite state machine with state-scoped `context.Context` cancellation:

- **Fluent State Builder & Pure-Enum Events**: `b := fsm.New[S, E](initial)` builds states with `b.State(s).OnEnter(...).After(d, ev).On(ev, target).Guard(...).Action(...)` and explicit terminal `b.State(done)` declarations, validating undeclared targets and duplicate unguarded edges at `Build()` time and exporting `Mermaid` / `UnreachableStates`. Use pure enum constants as events and hold typed payload data in a per-machine model captured by guards and actions (guards only read; stage synchronous input before `Send` and commit in `Action`).
- **State-Scoped Contexts, `Run` Workers & Generation Guards**: Leaving a state or calling `Stop()` immediately cancels the state's `context.Context` and `After(d, ev)` timer (driven by `ui.Context.After` via `UseMachine`, or `MachineOptions{Clock: ...}`—pass 0 or 1 `MachineOptions`) before `OnExit` runs; `Machine.Run` and `Transition.Run` launch state-entry-scoped async workers whose returned event is dispatched only while that entry remains active; `Transition.PostSend` and `SendIfGen` drop stale async completions; `State()` returns read-only `ui.Reader[S]`, `Is(s)` uses `ui.Selector`, and `Can(ev)` reactively tracks `Guard()` reads.

```go
b := fsm.New[state, event](stIdle)
b.State(stIdle).On(evFetch, stLoading)
b.State(stLoading).
	OnEnter(func(_ context.Context, tr fsm.Transition[state, event]) {
		tr.Run(func(ctx context.Context) event {
			if err := fetch(ctx); err != nil {
				return evFail
			}
			return evDone
		})
	}).
	After(5*time.Second, evTimeout).
	On(evDone, stReady).Guard(hasResult).Action(commitResult).
	On(evFail, stFailed).
	On(evTimeout, stTimedOut)
b.State(stReady)
b.State(stFailed)
b.State(stTimedOut)

m := fsm.UseMachine(b.MustBuild())
ui.Button("Load").Disabled(func() bool { return !m.Can(evFetch) }).OnClick(func() { _ = m.Send(evFetch) })
```

---

### `selection` (`github.com/Cyenoch/mygostack/selection`)

Headless multi-selection, range anchor, 1D/2D keyboard navigation, and list reconciliation:

- **Zero-Copy MyGo Collection Bridge**: `Model[K]` directly exposes `*ui.Set[K]` (`Set()`) and `*ui.Signal[K]` (`FocusSignal()`), plugging into `ui.List`, `ui.GridView`, `ui.Table`, and `ui.Tree` via `.SelectMany(sel.Set()).Select(sel.FocusSignal())` for nonzero row keys.
- **Zero-Value Keys, `BindFocus`, `Key`/`KeyOf` & `ClearFocus`**: `Focused()` distinguishes `(0, false)` (unfocused) from `(0, true)` (focused on `0`), `ClearFocus()` clears focus without modifying selection, and `FocusSignal().Set(0)` explicitly focuses `0`. When row keys include `0` or `""`, pass `sel.BindFocus(unfocused)` (using a non-zero sentinel like `-1`) to native `.Select(...)`, or wrap keys with `selection.Key[K]` / `selection.KeyOf(k)` so valid keys never equal the zero value; for custom rendering without native `Select`, use `sel.IsFocused(k)` and `sel.Set()`.
- **Reconciliation & Input Guards**: Reconciles filtered/sorted lists via `Sync` / `SyncDisabled` / zero-alloc `SyncItems` (`PruneMissing`/`KeepMissing`, `RepairNearest`/`RepairClear`, `DisallowEmpty`), atomically replaces selection without moving focus via `(*Model[K]).Replace(keys ...K)`, resets list/focus/range/selection via `(*Model[K]).Reset(items []K)` (even under `KeepMissing`), computes tri-state `CheckState`, and skips key navigation in `OnKey` whenever `ui.Context.FocusTakesText()` is true.

```go
// For 0-based or arbitrary keys, use BindFocus(-1) (or selection.KeyOf with selection.New[selection.Key[int]]()):
sel := selection.New[int](selection.Options{
	Mode:        selection.Multiple,
	FocusRepair: selection.RepairNearest,
})
selection.SyncItems(sel, items.Get(), func(it Item) int { return it.ID }, func(it Item) bool { return it.Disabled })

ui.Column().OnKey(sel.OnKey(openItem)).Children(func() {
	ui.List(items, func(it Item) int { return it.ID }, func(it Item, _ ui.ListRow) {
		ui.Text(it.Name)
	}).SelectMany(sel.Set()).Select(sel.BindFocus(-1))
})
sel.ClearFocus()
```

---

### `fuzzy` (`github.com/Cyenoch/mygostack/fuzzy`)

Zero-allocation UTF-8 fuzzy subsequence matcher with coalesced byte ranges and MyGo rich-text helpers:

- **Two-Phase Matcher & Unified Value `Pattern`**: Combines an ASCII fast path + `unicode.SimpleFold` Unicode/CJK path with bounded fzf-v2 style dynamic programming (`WithCaseSensitive`, `WithMaxResults`, `WithMinScore(min int)`, `WithMultiTerm`, `WithCrossFieldTerms(true)` for matching query terms across separate positive-weight fields in `MatchFields` / `SearchFieldsInto`, and `WithWeights`); `Compile` returns a value `Pattern` accepted consistently across all `Matcher` methods (`Match`, `MatchFields`, `SearchInto`, `SearchFieldsInto`, `FieldRangesInto`) for **0 allocs/op** in steady state.
- **Native MyGo Highlighting**: Use `HighlightSpans` / `HighlightSpansInto` for one-call term highlighting against a `Pattern`, or convert coalesced UTF-8 byte `Range` slices—including merged per-field term highlights from `(*Matcher).FieldRangesInto(dst, text, pat)`—directly into `[]ui.Span` (`Spans` / `SpansInto`) for `ui.Spans` or rune-indexed `[]ui.TextRange` (`TextRanges` / `TextRangesInto`) for `ui.TextInput.TextRanges`.

```go
matcher := fuzzy.NewMatcher()
hl := style.Of(style.FontWeight(style.Semibold), style.TextColor(style.Palette.Accent))
var spanBuf []ui.Span

ui.Spans(func() []ui.Span {
	pat := fuzzy.Compile(query.Get())
	if _, ranges, ok := matcher.Match(pat, label); ok {
		spanBuf = fuzzy.SpansInto(spanBuf, label, ranges, hl)
		return spanBuf
	}
	spanBuf = fuzzy.HighlightSpansInto(spanBuf, label, pat, hl)
	return spanBuf
})
```

---

## Cross-Package Conventions

- **Unified `Clock` Contract**: `pace.NewManualClock(start)` implements both `Now() time.Time` and `AfterFunc(d time.Duration, fn func()) (stop func() bool)`, satisfying `query.Clock`, `pace.Clock`, `fsm.Clock`, `history.Clock`, `action.Clock`, and `form.TimerClock` structurally with zero cross-imports (`*ui.Context` also satisfies `history.Clock` directly via `Now()`).
- **Consistent `Options` Patterns**: Cohesive settings records use `...XOptions` accepting 0 or 1 value and panicking on extras (`query.NewClient`, `form.New`, `action.NewRegistry`, `fsm.Start`/`UseMachine`, `selection.New`, `db.UseLive`); composable operation modifiers or explicit zero-value options use functional `Option` values (`query.UseKey`, `history.NewStack`, `db.Persist`, `fuzzy.Compile`); typed callbacks and codecs stay on inferred fluent receivers (`history.WithClone(...).WithEqual(...).NewStack(...)`, `db.Codec(...).Equal(...).Persist(...)`, `query.WithPlaceholder(...).UseKey(...)`).

---

## Optional Codegen (`cmd/mygostackgen`)

`cmd/mygostackgen` is **100% optional** and introduces **zero runtime intrusion and zero WASM binary overhead**—runtime packages never import `cmd/mygostackgen`, `go/ast`, or `regexp`.

This repository registers it as a Go `tool` in `go.mod`. External modules can register it with:

```sh
go get -tool github.com/Cyenoch/mygostack/cmd/mygostackgen
```

Add `//go:generate go tool mygostackgen` once per package. Annotate named, non-generic types and run `go generate`. The command reads active non-test files in `-dir`, reuses one output (`-out` selects its initial filename), and removes it when the last directive is gone.

- `//mygostack:form`: Supports built-in `string`, `bool`, integer, float, slices of those types, and same-package type aliases. Tags: `form:"name"` (`form:"-"` skips), `validate:"required,email,url,minlen=N,maxlen=N,range=lo..hi,match=Field"`. Generates `<Name>State` (`Form` + typed `*form.Field[T]`), `New<Name>State`, `Values()`, `Rebase(v)`, `ResetTo(v)`, and `Submit(func(context.Context, <Name>) error) bool`.
- `//mygostack:route /pattern [search=SearchType]`: Supports `:param` (`string`, `int`, `int64`), trailing `*rest` (`string`), `path:"key"` tags, and one embedded parent route struct repeating its full prefix. Generates `<Name>Path`, `<Name>Route` (plus `<Name>Layout` and index leaf when child routes exist), `Handlers`, and `BindRoutes(Handlers) (*router.Tree, error)`.
- `//mygostack:search`: Supports `string`, `int`, `int64`, `bool`, and repeated `[]string` keys with `query:"key"` and scalar `default:"val"` tags. Generates `<Name>Codec` omitting default values during encoding.
- `//mygostack:table` generates `<Name>Fields`, `<Name>Columns()` and `<Name>SortableIDs()` for `table.ParseSortSpecs`. IDs default to lowercase field names. Use `table:"cost,sort"`, `table:"cost,nosort"` or `table:"-"`. Ordered values, booleans (false first) and `time.Time` get typed projections. Other types require an explicit display-only `nosort` column or `-`.
- `//mygostack:fsm` on `type AuthState uint8` or a string enum collects distinct typed constants across the package. It generates `AllAuthStates()`, `AuthState.String` for `def.Mermaid(AuthState.String, nil)`, and `MatchAuthState(s, AuthStateCases[R]{...})`. Matching panics on any missing callback or unknown value.
- `//mygostack:actions` on `Editor` maps each field (e.g. `Save struct{}` with `action:"save" label:"Save" shortcut:"Mod+S;g i" scope:"editor"`) to an `action.ID` constant (`EditorSaveID`) and a required `EditorHandlers` callback. `BindEditor(reg, h)` returns cleanup and error. Generation checks chord syntax, duplicates and prefix conflicts across the package for both Command and Control mappings of `Mod`. Empty scope is global and overlaps every scope.
- `//mygostack:db` wraps same-package sqlc `Queries` in a desktop package. Run `sqlc generate` first. Declare the table name and row key type once, then copy each participating method's signature into the companion struct.

```go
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

Use `repo := NewStoreRepo(pool, New(pool), hub)` with one shared `*db.Hub` per database. Every user of a `Hub` must use the same Go key type for a given table, including callers in other packages; generation enforces this within each package via `types.Identical`, and `Hub` / `sqltx.Tx` enforce it at runtime across packages before commit. Use separate packages for independent databases with conflicting key types.

`repo.UseGetTodo(selectedID.Get, db.LiveOptions{Active: active})` and `repo.UseListTodos()` return typed live queries. Writes such as `repo.RenameTodo(ctx, arg)` call `WithTx` inside `sqltx.Tx` and publish only after commit. Row scope uses the single argument or its `key=Field`. Choose a whole table or `write,all` when the effects are wider. Reads support one dependency and at most one comparable argument. SQL semantics remain the author's responsibility. When the recorded sqlc source digest changes, review the scopes, remove the generated bindings and regenerate.

## Examples

### Notes CRUD (`examples/notes`)

[`examples/notes`](examples/notes) provides side-by-side Notes CRUD applications exercising `router`, `query`, and `form` together (with zero core cross-imports), verified deterministically with `ui.Tester` and `-race`:

- [`examples/notes/manual`](examples/notes/manual): Handwritten `router`, `query`, and `form` APIs (including `StringPath` parent layout).
- [`examples/notes/generated`](examples/notes/generated): Same flows driven by `//go:generate go tool mygostackgen` ([`models.go`](examples/notes/generated/models.go) -> [`models_mygostack_gen.go`](examples/notes/generated/models_mygostack_gen.go)).
- [`examples/notes/notesapi`](examples/notes/notesapi): Shared concurrency-safe in-memory Notes store simulating 422 `FieldErrors` and controllable fetch/update gates.

### Desktop SQLite + `sqltx` (`examples/db-sqlite`)

[`examples/db-sqlite`](examples/db-sqlite) is a standalone Go module (`github.com/Cyenoch/mygostack/examples/db-sqlite`) pairing `modernc.org/sqlite` (WAL mode + `sqlc`-compatible queries in [`queries.go`](examples/db-sqlite/queries.go)) with `db/sqltx.Tx` and `db.UseLive` ([`todos.go`](examples/db-sqlite/todos.go), [`todos_test.go`](examples/db-sqlite/todos_test.go)), keeping SQLite drivers completely out of the root `go.mod` and WASM builds.

## Architecture Guarantees

- **Single Direct Runtime Dependency**: Root `go.mod` directly requires only `github.com/egoist/mygo@v1.0.0-beta.13` (`tool github.com/Cyenoch/mygostack/cmd/mygostackgen` is dev-only; `examples/db-sqlite` is an isolated submodule).
- **Zero `reflect` / `regexp` Direct Imports**: None of the 11 top-level packages import `reflect` or `regexp`.
- **Zero Cross-Imports**: All 11 top-level packages (`router`, `query`, `form`, `db`, `pace`, `table`, `action`, `history`, `fsm`, `selection`, `fuzzy`) have zero dependencies on one another.
- **Strict WASM Isolation**: `GOOS=js GOARCH=wasm CGO_ENABLED=0 go list -deps` across all 11 packages plus `db/persist` contains zero `modernc`, `ncruces`, `sqlc`, `database/sql`, `cmd/mygostackgen`, `go/ast`, or `regexp`.

## Verification & Benchmarks

Verified on `darwin/arm64` (Apple M5 Pro, Go `1.27.5`):

```sh
go test -count=1 -race ./...
go vet ./...
GOOS=js GOARCH=wasm CGO_ENABLED=0 go build ./router ./query ./form ./db ./db/persist ./pace ./table ./action ./history ./fsm ./selection ./fuzzy
GOOS=js GOARCH=wasm CGO_ENABLED=0 go list -deps ./router ./query ./form ./db ./db/persist ./pace ./table ./action ./history ./fsm ./selection ./fuzzy
(cd examples/db-sqlite && CGO_ENABLED=0 go test -count=1 -v ./... && go test -count=1 -race -v ./... && go vet ./...)
go test -run='^$' -bench=. -benchmem ./router ./query ./form ./db ./pace ./table ./action ./history ./fsm ./selection ./fuzzy
```

| Package | Benchmark | Time / op | Bytes / op | Allocs / op |
| --- | --- | ---: | ---: | ---: |
| `router` | `BenchmarkTrieMatch` | 231.3 ns/op | 384 B/op | 8 allocs/op |
| `router` | `BenchmarkTrieMatchSingleParam` | 202.9 ns/op | 304 B/op | 6 allocs/op |
| `router` | `BenchmarkSearchDecode` | 52.85 ns/op | 96 B/op | 2 allocs/op |
| `router` | `BenchmarkTypedLinkSelector` | 116.7 ns/op | 8 B/op | 1 allocs/op |
| `query` | `BenchmarkQueryGetSet` | 131.3 ns/op | 176 B/op | 3 allocs/op |
| `query` | `BenchmarkQueryInvalidateTag` | 288.0 ns/op | 0 B/op | 0 allocs/op |
| `query` | `BenchmarkQueryEnsureHot` | 37.49 ns/op | 0 B/op | 0 allocs/op |
| `form` | `BenchmarkFormFieldSetAndValidate` | 18.20 ns/op | 0 B/op | 0 allocs/op |
| `form` | `BenchmarkFormDirty50Fields` | 162.2 ns/op | 0 B/op | 0 allocs/op |
| `form` | `BenchmarkFormSubmitSync` | 301.5 ns/op | 299 B/op | 10 allocs/op |
| `db` | `BenchmarkCollection/Get10k` | 5.638 ns/op | 0 B/op | 0 allocs/op |
| `db` | `BenchmarkCollection/Rows10k` | 33,331 ns/op | 245,760 B/op | 1 allocs/op |
| `db` | `BenchmarkCollection/Upsert10k` | 165.7 ns/op | 480 B/op | 4 allocs/op |
| `db` | `BenchmarkPublishRow` | 122.5 ns/op | 0 B/op | 0 allocs/op |
| `pace` | `BenchmarkRateLimiterAllowTokenBucket` | 7.563 ns/op | 0 B/op | 0 allocs/op |
| `pace` | `BenchmarkRateLimiterAllowSlidingWindow` | 10.13 ns/op | 0 B/op | 0 allocs/op |
| `pace` | `BenchmarkBatcherAddNonTriggering` | 4.471 ns/op | 0 B/op | 0 allocs/op |
| `pace` | `BenchmarkDebouncerTrigger` | 33.28 ns/op | 72 B/op | 2 allocs/op |
| `pace` | `BenchmarkThrottlerTrigger` | 6.152 ns/op | 0 B/op | 0 allocs/op |
| `pace` | `BenchmarkAsyncQueuerEnqueue` | 419.1 ns/op | 312 B/op | 8 allocs/op |
| `table` | `BenchmarkTable/10000/Filter` | 60,453 ns/op | 82,888 B/op | 4 allocs/op |
| `table` | `BenchmarkTable/10000/MultiSort` | 1,850,594 ns/op | 82,864 B/op | 3 allocs/op |
| `table` | `BenchmarkTable/10000/Page` | 178.5 ns/op | 896 B/op | 1 allocs/op |
| `table` | `BenchmarkTable/10000/Layout` | 260.6 ns/op | 656 B/op | 6 allocs/op |
| `table` | `BenchmarkTable/10000/Select` | 37.07 ns/op | 0 B/op | 0 allocs/op |
| `table` | `BenchmarkTable/100000/Filter` | 598,727 ns/op | 803,786 B/op | 4 allocs/op |
| `table` | `BenchmarkTable/100000/MultiSort` | 24,579,536 ns/op | 803,760 B/op | 3 allocs/op |
| `table` | `BenchmarkTable/100000/Page` | 129.3 ns/op | 896 B/op | 1 allocs/op |
| `table` | `BenchmarkTable/100000/Layout` | 239.3 ns/op | 656 B/op | 6 allocs/op |
| `table` | `BenchmarkTable/100000/Select` | 37.69 ns/op | 0 B/op | 0 allocs/op |
| `action` | `BenchmarkTrieDispatch` | 18.10 ns/op | 0 B/op | 0 allocs/op |
| `history` | `BenchmarkStackPush` | 25.04 ns/op | 0 B/op | 0 allocs/op |
| `history` | `BenchmarkStackPushLimit1000` | 26.39 ns/op | 0 B/op | 0 allocs/op |
| `history` | `BenchmarkStackUndoRedo` | 44.83 ns/op | 0 B/op | 0 allocs/op |
| `history` | `BenchmarkCommandsExecute` | 23.60 ns/op | 0 B/op | 0 allocs/op |
| `history` | `BenchmarkCommandsExecuteLimit1000` | 22.84 ns/op | 0 B/op | 0 allocs/op |
| `history` | `BenchmarkCommandsUndoRedo` | 41.89 ns/op | 0 B/op | 0 allocs/op |
| `fsm` | `BenchmarkCanUnguarded` | 7.459 ns/op | 0 B/op | 0 allocs/op |
| `fsm` | `BenchmarkCanGuarded` | 14.39 ns/op | 0 B/op | 0 allocs/op |
| `fsm` | `BenchmarkSendOnInternal` | 23.84 ns/op | 0 B/op | 0 allocs/op |
| `fsm` | `BenchmarkSendNormalTransition` | 75.35 ns/op | 0 B/op | 0 allocs/op |
| `selection` | `BenchmarkIsSelected` | 2.380 ns/op | 0 B/op | 0 allocs/op |
| `selection` | `BenchmarkIsFocused` | 2.010 ns/op | 0 B/op | 0 allocs/op |
| `selection` | `BenchmarkClick` | 215.3 ns/op | 192 B/op | 2 allocs/op |
| `selection` | `BenchmarkMoveFocus` | 87.99 ns/op | 0 B/op | 0 allocs/op |
| `selection` | `BenchmarkSync10kSteady` | 7,509 ns/op | 0 B/op | 0 allocs/op |
| `selection` | `BenchmarkSync10kUpdated` | 111,063 ns/op | 0 B/op | 0 allocs/op |
| `selection` | `BenchmarkSyncItems10k` | 122,092 ns/op | 0 B/op | 0 allocs/op |
| `selection` | `BenchmarkSelectAllToggle2kWithWatcher` | 56,822 ns/op | 73,939 B/op | 10 allocs/op |
| `selection` | `BenchmarkDeselect10kDisallowEmpty` | 561,622 ns/op | 673,438 B/op | 70 allocs/op |
| `fuzzy` | `BenchmarkSearchInto10k` | 359,486 ns/op | 0 B/op | 0 allocs/op |
| `fuzzy` | `BenchmarkSearchInto10kSK` | 254,239 ns/op | 0 B/op | 0 allocs/op |
| `fuzzy` | `BenchmarkSearchFieldsInto10k` | 631,417 ns/op | 0 B/op | 0 allocs/op |
| `fuzzy` | `BenchmarkSearchInto10kUnicode` | 382,804 ns/op | 0 B/op | 0 allocs/op |
| `fuzzy` | `BenchmarkSpansInto` | 23.88 ns/op | 0 B/op | 0 allocs/op |
| `fuzzy` | `BenchmarkTextRangesInto` | 14.27 ns/op | 0 B/op | 0 allocs/op |
