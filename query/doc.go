// Package query provides a type-safe, zero-reflection async data and cache layer
// designed for Go 1.27 and MyGo's fine-grained Solid-2 reactive model.
//
// Key architectural guarantees:
//   - Per-Def Typed Buckets (QueryDef[K comparable, V any]) with zero JSON key serialization
//   - Four-level invalidation: Exact (O(1)), Family, Typed Predicate (Where), and Typed Tag
//   - Reference-counted singleflight cancellation plus monotonic writeGen stale-write guard
//   - Explicit 6-state Phase enum mapped via ui.DynamicOn into 3 UI slots in query.View so
//     background SWR refreshes never destroy or rebuild the mounted content subtree
//   - Client-level injectable Clock (never bound to a single closable window's c.After) and
//     multi-window-safe Dispatcher avoiding silent Post drops on window close
//   - Explicit Handle passing (client.WithActive(rc.Active())) to gate Keep-Alive polling and
//     refocus storms, avoiding broken call-stack Context hacks across Show/Dynamic/For/Dialog
//   - Explicit AttachApp() for mygo.Network and mygo.App.OnMemoryWarning so ui.Tester runs
//     without panicking on needsApp
package query
