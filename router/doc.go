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
// # Typed routes
//
// Project fields from parameter and search structs by pointer. A named
// projection can serve every child that embeds the same parent type.
//
//	func orgOf(p *NoteParams) *OrgParams { return &p.OrgParams }
//	var note = org.Child("note", Path[NoteParams]().Lit("notes").
//		Int("id", func(p *NoteParams) *int { return &p.ID })).WithParent(orgOf)
//
// Configure WithSearch before typed hooks. Use To(p, WithSearch(s)) for
// parameters, or Target() and ToSearch(s) for NoParams. Target.Err reports
// invalid segments. UpdateSearch replaces the schema's declared keys and
// preserves other values, including repeated keys. Custom codecs own keys
// emitted by Encode before or after the update. Use a reader's Get method
// value for ui.Text and Checked bindings.
//
// # Navigation and history
//
// View guards the initial location before mounting application content.
// Deny leaves a safe fallback. Redirect replaces the entry. Async guards
// require a mounted View. Use Navigator on the UI thread and return from
// preload hooks promptly, for example by calling query.Client.Prefetch.
//
// Guarded history begins at attachment. Remounting View or observing an
// external change starts a fresh range. Back, Forward and Go report
// ErrUnknownHistory through LastError when they would cross that range.
// MyGo exposes only the URL and whether Back and Forward are possible.
// Changes within one UI batch can be indistinguishable when all three agree.
//
// # Transitions and Keep-Alive
//
// Navigation overrides take priority over route settings and navigator
// defaults. Back reverses the outgoing entry's transition and Forward
// restores the incoming entry's transition. Query-only entries inherit the
// page's incoming transition. Native navigation uses MyGo's
// current settings. Gesture progress and completion are private to MyGo.
// TransitionState and deferred eviction use the UI frame clock and configured
// animation duration, including delay and spring settling. Reduced motion
// and native stacks can finish on a different schedule.
//
// The LRU manages hidden leaf content within MyGo's ten-page ceiling.
// MyGo owns page frames and layouts. A key change rebuilds content within
// the page. OnActivated runs on re-entry and OnDeactivated runs on leaving.
// Use ui.OnCleanup for final disposal.
//
// # Pure-Userland Boundaries (mygo@v1.0.0-beta.13)
//
// Because ui.Router does not yet expose an upstream BeforeNavigate hook, Route.Active,
// or Route.Location, pure-userland code has the following explicit boundaries:
//   - Navigator and router.Link check guards before committing. Direct calls to ui.Router.Push/Back,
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
