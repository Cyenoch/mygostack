// Package router provides a type-safe, zero-reflection declarative routing layer
// built directly on top of github.com/egoist/mygo/ui.Router.
//
// It preserves all native ui.Router capabilities (10-page Keep-Alive, zero-rebuild
// same-path search parameter updates, GPU transitions, focus restoration, and
// SystemStack gestures) while adding:
//   - Chained Path[P] DSL and Layout.Child composition with compile-time field lenses
//   - Static > Param > Rest segment trie with build-time conflict detection
//   - Zero-reflection SearchCodec[S], single-parse per-page memo, and rc.Select
//   - Explicit navigation state machine (NavIdle/NavBlocking/NavCheckingGuards/NavCommitting)
//   - Value-based GuardResult (Allow/Redirect/Deny) and active-page gated UseBlocker
//   - Typed Link with ui.NewSelector O(1) active styling and 50ms hover intent preload
//
// # Pure-Userland Boundaries (mygo@v1.0.0-beta.13)
//
// Because ui.Router does not yet expose an upstream BeforeNavigate hook, Route.Active,
// or Route.Location, pure-userland code has the following explicit boundaries:
//   - Programmatic navigation (Navigator.Push/Replace/Go) and router.Link are 100%
//     intercepted before touching ui.Router. Direct calls to ui.Router.Push/Back,
//     native ui.Link, ui.BackButton, Cmd+[/Alt+Left shortcuts, browser popstate,
//     Android SystemStack back, and iOS SystemStack edge-swipe bypass Navigator guards.
//   - Per-page Search parsing reads a per-page location snapshot updated only when that
//     page is active, so multi-value queries (?tag=a&tag=b) are preserved while keeping
//     hidden Keep-Alive pages isolated from both global router signals and active pages'
//     search updates.
//   - Active page tracking distinguishes pages by (routeID, canonical escaped prefix).
//     If the exact same path is pushed multiple times into history concurrently, pure
//     userland cannot distinguish two identical-path routePage instances until upstream
//     Route.Active lands.
package router
