# MyGo Stack

Headless, zero-reflection application primitives for [MyGo](https://github.com/egoist/mygo) (`v1.0.0-beta.13+`) and Go `1.27+`.

MyGo Stack (`github.com/Cyenoch/mygostack`) depends solely on `github.com/egoist/mygo` (zero styles, zero icons, zero reflection validation dependencies), and its three core packages (`router`, `query`, `form`) have **zero imports between one another**.

## Packages

### `router` (`github.com/Cyenoch/mygostack/router`)

Thin typed orchestration over `ui.Router` and `ui.Route.View` (preserving 10-page Keep-Alive, zero-rebuild same-path query updates, GPU transitions, focus restoration, and `SystemStack`):

- **Chained Segment DSL & Layout Composition**: `router.Path[P]()`, `Layout.Child(...)`, `.WithParent(get, set)`
- **Static > Param > Rest Segment Trie**: build-time conflict detection via `router.NewTree(...)`
- **Typed Search Params**: zero-reflection `SearchCodec[S]` + `QueryReader`/`QueryWriter`, single-parse per-page memo, `rc.Select(...)`, `rc.UpdateSearch(..., router.Replace())`
- **Explicit Navigation FSM**: `NavIdle` / `NavBlocking` / `NavCheckingGuards` / `NavCommitting`, value-based `GuardResult` (`Allow`/`Redirect`/`Deny`), active-page gated `UseBlocker`, `WithPreload`
- **Typed `Link`**: `ui.NewSelector` O(1) active styling + 50ms debounced hover intent preload (`c.After` + `ui.OnCleanup`)

#### Pure-Userland Boundaries (`mygo@v1.0.0-beta.13`)
- `Navigator` intercepts all programmatic calls (`Push`/`Replace`/`Go`) and `router.Link`. Direct `ui.Router` calls, native `ui.Link`, `ui.BackButton`, `Cmd+[/Alt+Left`, browser `popstate`, Android `SystemStack` back, and iOS `SystemStack` edge-swipe bypass pure-userland guards until an upstream `BeforeNavigate` hook lands.
- Per-page search parsing reads a per-page location snapshot updated only when that `(routeID, matchPath)` page is active, preserving multi-value parameters (`?tag=a&tag=b`) and isolating hidden Keep-Alive pages from both global `Router.Location()` and active pages' search updates.
- `rc.Active()` distinguishes pages by `(routeID, matchPath)`. If the identical path is pushed multiple times into history simultaneously, pure userland cannot distinguish duplicate `routePage` instances without upstream `ui.Route.Active()`.

### `query` (`github.com/Cyenoch/mygostack/query`)

Fine-grained async cache and singleflight coordinator:

- **Per-Def Typed Buckets & 4-Level Invalidation**: `Define[K comparable, V any]` + `NewTag[T]` inverted index supporting `Invalidate`, `InvalidateFamily`, `InvalidateWhere`, and `InvalidateTag`
- **Ref-Counted Singleflight & `writeGen` Guard**: shared request survives single-waiter cancel; stale fetches never overwrite `SetData`/`Cancel`
- **`query.View` 3-Slot `ui.DynamicOn`**: maps 6-state `Phase` into `Loading`/`Error`/`Content` so background SWR refreshes and `KeepPreviousData` never destroy or rebuild mounted content subtrees
- **Multi-Window Safe**: injectable thread-safe `Clock` for shared `GCTime`/`Retry` timers, multi-window `Dispatcher` preventing silent `Post` drops on window close
- **Keep-Alive Gating & Explicit OS Hooks**: `client.WithActive(rc.Active())` pauses hidden-page polling and refocus storms; `client.AttachApp()` opts into `mygo.Network` & `OnMemoryWarning` (safe under `ui.Tester` by default)

### `form` (`github.com/Cyenoch/mygostack/form`)

Pure windowless typed form state machine:

- **Windowless Core**: `*Form`, `*Field[T]` (`NewField` / `NewFieldFunc` for `[]string`), `Scope`, and `ArrayField[R]` never call `ui.Current()` or mount `ui.Watch` in constructors or `OnClick`
- **Owner-Scoped View Binding**: `form.BindField` / `form.FormField` attaches `ui.Watch` and lazily captures `ui.Current()` inside component or `ui.For` row `reactive.Owner` for zero `Watch`/timer leaks
- **Single Atomic Status Signal**: `*ui.Signal[FieldStatus]` (`Phase`, `Source`, `Msg`) eliminates tearing; `Dirty()` is computed on the fly against signalized `baseline` (`Reset`/`ResetTo`/`Rebase`)
- **Validation & Submission**: default `ValidateOnBlur` / `ValidateOnChange`, main-thread `c.After` debounce + `ctx`/`gen` race guards, typed `WithListenTo`, `FieldErrors` (`errors.As` auto-fill staying in `FormSubmitFailed`), `FocusFirstError`, and locked `FormSubmitting` by default

## Verification

```sh
go test -race -v ./...
GOOS=js GOARCH=wasm go build ./...
go test -bench=. -benchmem ./...
```
