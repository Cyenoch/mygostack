# MyGo Stack

Headless, zero-reflection application primitives for [MyGo](https://github.com/egoist/mygo) (`v1.0.0-beta.13+`) and Go `1.27+`.

`MyGo Stack` (`github.com/Cyenoch/mygostack`) depends directly on `github.com/egoist/mygo` alone—with zero styling opinions, zero reflection, zero `regexp`, and **zero cross-imports** among its three core packages (`router`, `query`, `form`).

## Packages

### `router` (`github.com/Cyenoch/mygostack/router`)

Type-safe, zero-reflection declarative routing layered directly on `ui.Router` and `ui.Route.View`:

- **Single-Pointer-Projection DSL**: `Path[P]()` and `Search[S]()` project struct fields via zero-reflection pointer lenses; `.WithParent(proj)` connects child params to ancestor layouts.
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
	Tab  string
	Tags []string
}

var (
	noteSearch = router.Search[NoteSearch]().
		Enum("tab", func(s *NoteSearch) *string { return &s.Tab }, "overview", "comments").
		Strings("tag", func(s *NoteSearch) *[]string { return &s.Tags })

	org = router.Layout("org", router.Path[OrgParams]().Str("org", func(p *OrgParams) *string { return &p.Org }))

	note = org.Child("note", router.Path[NoteParams]().Lit("notes").
		Int("id", func(p *NoteParams) *int { return &p.ID })).
		WithParent(func(p *NoteParams) *OrgParams { return &p.OrgParams }).
		WithSearch(noteSearch).
		WithKeepAliveKey(func(p NoteParams, _ NoteSearch) string { return fmt.Sprint(p.ID) }).
		WithTransition(ui.PageSlide)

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
	),
	router.WithNotFound(renderNotFound),
)

nav := router.NewNavigator(tree,
	router.WithTransition(ui.PageFade),
	router.WithSystemStack(true),
	router.WithMaxKeepAlive(5),
)

// Navigation targets & overrides:
_ = home.Target()
_ = searchPage.ToSearch(NoteSearch{Tab: "comments"})
target := note.To(NoteParams{OrgParams: OrgParams{Org: "acme"}, ID: 42}, router.WithSearch(NoteSearch{Tab: "comments"}))
nav.Push(target, router.WithNavTransition(ui.PageMatch), router.WithNavAnimation(customAnim))
```

#### Pure-Userland Boundaries (`mygo@v1.0.0-beta.13`)

Because `ui.Router` does not yet expose an upstream `BeforeNavigate` hook, `Route.Active`, or `Route.Location`, pure-userland routing has three explicit boundaries:

- `Navigator` and `router.Link` evaluate guards and blockers before committing. Direct calls to `ui.Router.Push`/`Back`, native `ui.Link`, `ui.BackButton`, `Cmd+[`/`Alt+Left` shortcuts, browser `popstate`, Android `SystemStack` back, and iOS `SystemStack` edge-swipe bypass `Navigator` guards.
- Per-page search parsing reads a per-page location snapshot updated only while that page is active, preserving multi-value parameters (`?tag=a&tag=b`) and isolating hidden Keep-Alive pages from both global router signals and active pages' search updates.
- Active page tracking distinguishes pages by `(routeID, canonical escaped prefix)`. If the exact same path is pushed multiple times into history concurrently, pure userland cannot distinguish duplicate `routePage` instances until upstream `Route.Active` lands.

---

### `query` (`github.com/Cyenoch/mygostack/query`)

Fine-grained shared async cache, ref-counted singleflight coordinator, and UI-thread mutations:

- **Typed Families & 4-Level Invalidation**: `Define[K comparable, V any]` + `NewTag[T]` inverted index supporting `Invalidate`, `InvalidateFamily`, `InvalidateWhere`, and `InvalidateTag`.
- **Zero-Angle-Bracket Subscription Options & Placeholders**: Fixed-key `UseKey`, reactive `Use`, and gated `UseConditional` accept `Option` values (`KeepPreviousData()`, `WithRefetchInterval`, `WithRefetchOnFocus`, `WithRefetchOnReconnect`, `WithPauseOnMetered`), or chain off `query.WithPlaceholder(fn).UseKey(...)` / `.Use(...)` / `.UseConditional(...)`.
- **`View` 3-Slot `ui.DynamicOn`**: Maps the 6-state `Phase` (`PhaseLoading`, `PhasePlaceholder`, `PhaseReady`, `PhaseRefreshing`, `PhaseError`, `PhaseStaleError`) into `Loading`, `Error`, and `Content: func(data ui.Reader[V]) ui.Element` without unmounting live content during SWR refreshes.
- **`UseMutation` Lifecycle**: Owner-scoped mutations with `OnMutate` (returning an optimistic rollback closure), `OnSuccess`, `OnError`, and `OnSettled` executing on the UI thread, `Mutate` / `MutateAsync`, and reactive `Phase`, `Pending`, `IsPending`, `Data`, `Err`, and `Reset`.
- **Keep-Alive Gating, Multi-Window & OS Hooks**: `client.WithActive(rc.Active())` pauses hidden-page polling and refocus storms; `client.AttachApp()` explicitly binds `mygo.Network` and `OnMemoryWarning` (safe under `ui.Tester` by default); injectable `Clock` (`ManualClock`) drives `GCTime` and `RetryPolicy` deterministically.

```go
var noteTag = query.NewTag[int]("note")

var noteDef = query.Define(query.Spec[int, Note]{
	Name:      "note",
	StaleTime: time.Minute,
	Tags:      func(id int) []query.Tag { return []query.Tag{noteTag.Of(id)} },
	Fetch:     fetchNote,
})

// Inside a route component (rc *router.Context[NoteParams, NoteSearch]):
page := client.WithActive(rc.Active())
noteRes := query.WithPlaceholder(func() Note { return Note{Title: "Loading..."} }).
	UseKey(page, noteDef, rc.Params.ID, query.KeepPreviousData())

noteRes.View(query.Render[Note]{
	Loading: func() { ui.Text("Loading...") },
	Error:   func(err error, retry func()) { ui.Button("Retry").OnClick(retry) },
	Content: func(data ui.Reader[Note]) ui.Element {
		return ui.Text(func() string { return data.Get().Title })
	},
})

saveNote := query.UseMutation(page, updateNote).
	OnMutate(func(next Note) (func(), error) {
		prev, _ := client.GetData(noteDef, next.ID)
		client.SetData(noteDef, next.ID, next)
		return func() { client.SetData(noteDef, next.ID, prev) }, nil
	}).
	OnSuccess(func(_ Note, next Note) { client.InvalidateTag(noteTag.Of(next.ID)) }).
	OnError(func(err error, _ Note) { showError(err) }).
	OnSettled(func(_ Note, _ error, _ Note) { /* cleanup */ })
```

---

### `form` (`github.com/Cyenoch/mygostack/form`)

Pure, windowless, zero-reflection typed form state machine:

- **Windowless Core & Fluent Builder**: `New`, `NewField(f, init).WithName(...).WithValidate(...).WithListenTo(...)`, `NewSliceField`, `NewFieldFunc`, `Scope`, and `ArrayField` (`RowScope`) never call `ui.Current()` or mount `ui.Watch` during construction or event handlers.
- **View Binding & Embedded Host Cleanup**: `BindField` and `FormField` (passing `*ui.Signal[T]` to your control builder) attach `ui.Watch` inside the component or `ui.For` row `reactive.Owner`; call `f.HostClosed(hostCtx)` when closing a non-window embedded host surface.
- **8 Zero-Reflection Built-In Validators & Open Contract**: `Required`, `MinLen`, `MaxLen`, `Range`, `Email`, `URL`, `MatchField`, and `All`, built on the open `SyncValidator[T]` (`func(T) string`) contract, alongside `WithAsyncValidate` and `AddValidator` (`ErrorSink`).
- **Safe Submission & Server Error Mapping**: `Submit` snapshots at entry while `SubmitWith` prepares the payload on the UI thread after active validation passes; `errors.As` recognizes `FieldErrors` (`map[string]string`) to populate field errors while staying in `FormSubmitFailed`, and `FocusFirstError` scrolls/focuses the first invalid control.

```go
f := form.New(form.FormOptions{AutoRebase: true})

email := form.NewField(f, "").
	WithName("email").
	WithValidate(form.All(form.Required("Email required"), form.Email("Invalid email")))

password := form.NewField(f, "").
	WithName("password").
	WithValidate(form.MinLen(8, "At least 8 characters"))

confirm := form.NewField(f, "").
	WithName("confirm").
	WithValidate(form.MatchField(password, "Passwords must match")).
	WithListenTo(password)

tags := form.NewSliceField(f, []string{"go"}).WithName("tags")

// Inside a MyGo view:
ui.Form(func() {
	form.FormField(email, "Email", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
	form.FormField(password, "Password", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
	form.FormField(confirm, "Confirm", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
})

// Submit after active sync + async validation completes:
f.SubmitWith(func() func(context.Context) error {
	payload := SignupPayload{
		Email:    email.Peek(),
		Password: password.Peek(),
		Tags:     slices.Clone(tags.Peek()),
	}
	return func(ctx context.Context) error {
		return api.Signup(ctx, payload) // errors implementing form.FieldErrors auto-map onto fields
	}
})
```

## Architecture Guarantees

- **Single Direct Dependency**: `go.mod` directly requires only `github.com/egoist/mygo@v1.0.0-beta.13`.
- **Zero `reflect` / `regexp`**: Neither `reflect` nor `regexp` is imported by `router`, `query`, or `form`.
- **Zero Cross-Imports**: `router`, `query`, and `form` have zero dependencies on one another.

## Verification & Benchmarks

Verified on `darwin/arm64` (Apple M5 Pro):

```sh
go test -count=1 -race -v ./...
go vet ./...
GOOS=js GOARCH=wasm go build ./...
go test -bench=. -benchmem ./...
```

| Package | Benchmark | Time / op | Bytes / op | Allocs / op |
| --- | --- | ---: | ---: | ---: |
| `form` | `BenchmarkFormFieldSetAndValidate` | 19.24 ns/op | 0 B/op | 0 allocs/op |
| `form` | `BenchmarkFormDirty50Fields` | 176.7 ns/op | 0 B/op | 0 allocs/op |
| `form` | `BenchmarkFormSubmitSync` | 343.6 ns/op | 299 B/op | 10 allocs/op |
| `query` | `BenchmarkQueryGetSet` | 151.3 ns/op | 176 B/op | 3 allocs/op |
| `query` | `BenchmarkQueryInvalidateTag` | 332.2 ns/op | 0 B/op | 0 allocs/op |
| `query` | `BenchmarkQueryEnsureHot` | 40.27 ns/op | 0 B/op | 0 allocs/op |
| `router` | `BenchmarkTrieMatch` | 271.8 ns/op | 384 B/op | 8 allocs/op |
| `router` | `BenchmarkSearchDecode` | 58.48 ns/op | 96 B/op | 2 allocs/op |
| `router` | `BenchmarkTypedLinkSelector` | 119.7 ns/op | 8 B/op | 1 allocs/op |
